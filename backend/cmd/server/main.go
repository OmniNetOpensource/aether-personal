// 本文件是后端进程入口：装配数据库、Redis 客户端、R2 附件存储、Agent 与调度器、HTTP 服务，并在停机时立刻打断 Agent 交棒、并行摘流退出。

package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/analytics"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/collector"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/config"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/errorcollector"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/httpapi"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/scheduler"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// caddyDrainDelay 在生产环境收到停机信号后等待 Caddy 主动健康检查（5s 间隔 + 3s 超时）将本实例摘流，再关闭 HTTP 与 WebSocket。
const caddyDrainDelay = 8 * time.Second

func main() {
	stopCtx, stopSignal := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignal()
	httpStopCtx, cancelHTTPStop := context.WithCancel(stopCtx)
	defer cancelHTTPStop()
	wsCtx, cancelWS := context.WithCancel(context.Background())
	defer cancelWS()
	appConfig, err := config.Load()
	if err != nil {
		slog.Error("load config failed", "error", err)
		os.Exit(1)
	}

	var baseLogHandler slog.Handler
	if appConfig.AppEnv == "prod" {
		baseLogHandler = slog.NewJSONHandler(os.Stdout, nil)
	} else {
		baseLogHandler = slog.NewTextHandler(os.Stdout, nil)
	}
	slog.SetDefault(slog.New(baseLogHandler))

	poolConfig, err := pgxpool.ParseConfig(appConfig.DatabaseURL)
	if err != nil {
		slog.Error("parse DATABASE_URL failed", "error", err)
		os.Exit(1)
	}
	poolConfig.MaxConns = appConfig.DatabaseMaxConns
	databasePool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		slog.Error("create database pool failed", "error", err)
		os.Exit(1)
	}

	defer databasePool.Close()
	// 埋点批写器在 databasePool.Close() 之后注册 defer，利用后进先出顺序确保停机排空期间连接池仍可用。
	analyticsSink := analytics.NewSink(databasePool)
	defer analyticsSink.Close()
	if appConfig.ErrorCollectorUserID != nil {
		// 在 databasePool.Close() 之后注册 defer，利用 Go 后进先出顺序保证停机排空期间连接池仍可用。
		handler, errorSink := errorcollector.New(baseLogHandler, databasePool, *appConfig.ErrorCollectorUserID, appConfig.AppEnv)
		slog.SetDefault(slog.New(handler))
		defer errorSink.Close()
	}
	if appConfig.RedisURL == "" {
		slog.Error("REDIS_URL is required")
		os.Exit(1)
	}
	redisOptions, err := redis.ParseURL(appConfig.RedisURL)
	if err != nil {
		slog.Error("parse REDIS_URL failed", "error", err)
		os.Exit(1)
	}
	redisClient := redis.NewClient(redisOptions)
	defer redisClient.Close()

	// HTTP 与 Agent 共用服务凭证入口：静态服务 Key 由启动环境变量注入，ChatGPT 订阅与沙箱令牌走数据库密文。
	serviceSettings, err := services.New(databasePool, appConfig.ServiceEncryptionKey, appConfig.Services)
	if err != nil {
		slog.Error("initialize service encryption failed")
		os.Exit(1)
	}
	// 聊天图片、工作区文件与朗读缓存直接读写私有 Cloudflare R2；凭证与存储桶来自部署环境变量。
	objectStore := storage.NewStore(appConfig.R2)
	// Web Push 服务管理跨实例前台在线态与多设备异步推送；未配置 VAPID 时自动处于关闭态。
	pushService, err := push.New(databasePool, redisClient, appConfig.Push)
	if err != nil {
		slog.Error("initialize web push service failed", "error", err)
		os.Exit(1)
	}
	defer pushService.Wait()
	agentService := agent.NewService(stopCtx, databasePool, redisClient, appConfig, serviceSettings, objectStore, pushService)
	agentDone := make(chan error, 1)
	go func() {
		err := agentService.Start(stopCtx)
		if err != nil {
			stopSignal()
			cancelHTTPStop()
		}
		agentDone <- err
	}()
	go scheduler.Run(stopCtx, databasePool, agentService)
	go collector.Run(stopCtx, databasePool, redisClient, serviceSettings, agentService)

	address := ":" + appConfig.Port
	slog.Info("server listening", "address", address, "app_env", appConfig.AppEnv)
	server := &http.Server{Addr: address, Handler: httpapi.NewHandler(wsCtx, stopCtx, databasePool, redisClient, appConfig, serviceSettings, agentService, objectStore, pushService, analyticsSink), ReadHeaderTimeout: 10 * time.Second}
	httpDone := make(chan struct{})
	go func() {
		defer close(httpDone)
		<-httpStopCtx.Done()
		// 收到首次停机信号后恢复默认信号处理，便于紧急情况下发第二次信号立即退出。
		stopSignal()
		if appConfig.AppEnv == "prod" && stopCtx.Err() != nil {
			slog.Info("draining traffic before shutdown", "wait", caddyDrainDelay)
			time.Sleep(caddyDrainDelay)
		}
		cancelWS()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
	stopSignal()
	<-httpDone
	if err := <-agentDone; err != nil {
		slog.Error("background workers stopped", "error", err)
		os.Exit(1)
	}
}
