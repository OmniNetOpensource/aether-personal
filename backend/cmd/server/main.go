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
	"github.com/OmniNetOpensource/aether-personal/backend/internal/config"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/httpapi"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/images"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/scheduler"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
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

	if appConfig.AppEnv == "prod" {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	} else {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	}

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

	// HTTP 与 Agent 共用无缓存的服务配置入口，数据库保留凭证的唯一运行时副本。
	serviceSettings, err := services.New(databasePool, appConfig.ServiceEncryptionKey, appConfig.AppEnv, appConfig.OpenRouterAPIKey)
	if err != nil {
		slog.Error("initialize service encryption failed")
		os.Exit(1)
	}
	// 聊天图片与工作区文件直接读写私有 Cloudflare R2；凭证与存储桶来自部署环境变量。
	imageStore := images.NewStore(appConfig.R2)
	manager := agent.NewManager(databasePool, redisClient, appConfig, serviceSettings, imageStore)
	managerDone := make(chan error, 1)
	go func() {
		err := manager.Start(stopCtx)
		if err != nil {
			stopSignal()
			cancelHTTPStop()
		}
		managerDone <- err
	}()
	go scheduler.Run(stopCtx, databasePool, manager)

	address := ":" + appConfig.Port
	slog.Info("server listening", "address", address, "app_env", appConfig.AppEnv)
	server := &http.Server{Addr: address, Handler: httpapi.NewHandler(wsCtx, stopCtx, databasePool, redisClient, appConfig, serviceSettings, manager, imageStore), ReadHeaderTimeout: 10 * time.Second}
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
	if err := <-managerDone; err != nil {
		slog.Error("background workers stopped", "error", err)
		os.Exit(1)
	}
}
