// 本文件是 httpapi 包的总入口：创建 server 并注册健康检查、公开消息分享、远程记忆 MCP 与 OAuth 2.1、管理与 WebSocket 等全部 HTTP 路由。

package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/analytics"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/config"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// server 共享请求处理所需的连接池、Redis 客户端、服务配置与对象存储。
type server struct {
	wsCtx            context.Context
	drainCtx         context.Context
	databasePool     *pgxpool.Pool
	redisClient      *redis.Client
	queries          *database.Queries
	appConfig        config.Config
	httpClient       *http.Client
	speechHTTPClient *http.Client
	cfAccess         *cfAccessVerifier
	connections      *chatConnections
	services         *services.Store
	agents           *agent.Manager
	storage          *storage.Store
	sandbox          *sandbox.Store
	push             *push.Service
	analytics        *analytics.Sink
}

// NewHandler 装配聊天与管理接口；聊天输入落库后经 Redis 跨实例唤醒 Agent 与聊天推送，排空时摘流并在关闭 HTTP 时断开 WebSocket。
func NewHandler(wsCtx, drainCtx context.Context, databasePool *pgxpool.Pool, redisClient *redis.Client, appConfig config.Config, serviceSettings *services.Store, agents *agent.Manager, objectStore *storage.Store, pushService *push.Service, analyticsSink *analytics.Sink) http.Handler {
	httpClient := &http.Client{Timeout: 10 * time.Second}
	notifyChat := func(ctx context.Context, userID uuid.UUID) {
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := agent.NotifyChat(notifyCtx, redisClient, userID); err != nil {
			slog.Error("notify chat from desktop failed", "user_id", userID, "error", err)
		}
	}
	s := &server{
		wsCtx:        wsCtx,
		drainCtx:     drainCtx,
		databasePool: databasePool,
		redisClient:  redisClient,
		queries:      database.New(databasePool),
		appConfig:    appConfig,
		httpClient:   httpClient,
		speechHTTPClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		cfAccess:    newCFAccessVerifier(appConfig.CFAccessTeamDomain, appConfig.CFAccessAUD, httpClient),
		connections: newChatConnections(),
		services:    serviceSettings,
		agents:      agents,
		storage:     objectStore,
		sandbox:     sandbox.New(databasePool, redisClient, serviceSettings, objectStore, appConfig.Sandbox, notifyChat),
		push:        pushService,
		analytics:   analyticsSink,
	}
	go s.listenForUserMessages(wsCtx)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("GET /admin/snapshot", s.requireAdmin(http.HandlerFunc(s.adminSnapshot)))
	mux.Handle("GET /admin/analytics", s.requireAdmin(http.HandlerFunc(s.adminAnalytics)))
	mux.Handle("GET /admin/timeline", s.requireAdmin(http.HandlerFunc(s.adminTimeline)))
	mux.Handle("GET /admin/timeline/messages/{id}", s.requireAdmin(http.HandlerFunc(s.adminTimelineMessage)))
	mux.HandleFunc("GET /api/memory-files", s.requireChatUser(s.listMemoryFiles))
	mux.HandleFunc("GET /api/memory-files/content", s.requireChatUser(s.getMemoryFileContent))
	mux.HandleFunc("GET /api/skills", s.requireChatUser(s.listSkills))
	mux.HandleFunc("GET /api/skills/{slug}", s.requireChatUser(s.getSkill))
	mux.HandleFunc("GET /api/schedules", s.requireChatUser(s.listSchedules))
	mux.HandleFunc("GET /api/collector/tokens", s.requireChatUser(s.listCollectorTokens))
	mux.HandleFunc("POST /api/collector/tokens", s.requireChatUser(s.createCollectorToken))
	mux.HandleFunc("DELETE /api/collector/tokens/{id}", s.requireChatUser(s.deleteCollectorToken))
	mux.HandleFunc("POST /api/collector/events", s.ingestCollectorEvents)
	mux.HandleFunc("GET /api/credentials", s.requireChatUser(s.listUserCredentials))
	mux.HandleFunc("PATCH /api/credentials/{id}", s.requireChatUser(s.updateUserCredential))
	mux.HandleFunc("DELETE /api/credentials/{id}", s.requireChatUser(s.deleteUserCredential))
	mux.HandleFunc("POST /api/credential-requests/{id}/submit", s.requireChatUser(s.submitCredentialRequest))
	mux.HandleFunc("POST /api/credential-requests/{id}/cancel", s.requireChatUser(s.cancelCredentialRequest))
	mux.HandleFunc("POST /api/form-requests/{id}/submit", s.requireChatUser(s.submitFormRequest))
	mux.HandleFunc("POST /api/form-requests/{id}/cancel", s.requireChatUser(s.cancelFormRequest))
	mux.HandleFunc("GET /api/push/config", s.requireChatUser(s.getPushConfig))
	mux.HandleFunc("POST /api/push/subscriptions", s.requireChatUser(s.upsertPushSubscription))
	mux.HandleFunc("DELETE /api/push/subscriptions", s.requireChatUser(s.deletePushSubscription))
	mux.HandleFunc("POST /api/push/test", s.requireChatUser(s.sendTestPushNotification))
	// 显式声明方法以与下方 GET / 静态资源兜底共存于 Go ServeMux，避免启动期路由冲突。
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.oauthProtectedResourceMetadata)
	mux.HandleFunc("OPTIONS /.well-known/oauth-protected-resource", s.oauthProtectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp/memory", s.oauthProtectedResourceMetadata)
	mux.HandleFunc("OPTIONS /.well-known/oauth-protected-resource/mcp/memory", s.oauthProtectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.oauthAuthorizationServerMetadata)
	mux.HandleFunc("OPTIONS /.well-known/oauth-authorization-server", s.oauthAuthorizationServerMetadata)
	mux.HandleFunc("POST /oauth/register", s.oauthRegisterClient)
	mux.HandleFunc("POST /oauth/token", s.oauthToken)
	mux.HandleFunc("POST /oauth/revoke", s.oauthRevoke)
	mux.HandleFunc("GET /api/oauth/authorize/context", s.oauthAuthorizeContext)
	mux.HandleFunc("POST /api/oauth/authorize/decision", s.requireChatUser(s.oauthAuthorizeDecision))
	mux.HandleFunc("GET /api/oauth/connections", s.requireChatUser(s.listOAuthConnections))
	mux.HandleFunc("DELETE /api/oauth/connections/{id}", s.requireChatUser(s.deleteOAuthConnection))
	memoryMCP := s.newMemoryMCPHandler()
	mux.Handle("GET /mcp/memory", memoryMCP)
	mux.Handle("POST /mcp/memory", memoryMCP)
	mux.Handle("DELETE /mcp/memory", memoryMCP)
	mux.Handle("GET /admin/chatgpt", s.requireAdmin(http.HandlerFunc(s.adminChatGPT)))
	mux.Handle("POST /admin/chatgpt/start", s.requireAdmin(http.HandlerFunc(s.startAdminChatGPT)))
	mux.Handle("POST /admin/chatgpt/complete", s.requireAdmin(http.HandlerFunc(s.completeAdminChatGPT)))
	mux.Handle("DELETE /admin/chatgpt", s.requireAdmin(http.HandlerFunc(s.deleteAdminChatGPT)))
	mux.HandleFunc("GET /api/auth/config", s.getAuthConfig)
	mux.HandleFunc("POST /api/auth/register", s.registerAuthAccount)
	mux.HandleFunc("POST /api/auth/login", s.loginAuthAccount)
	mux.HandleFunc("PATCH /api/auth/account", s.requireChatSession(s.updateAuthAccount))
	mux.HandleFunc("POST /api/auth/dev-login", s.devLogin)
	mux.HandleFunc("GET /api/auth/session", s.requireChatSession(s.getAuthSession))
	mux.HandleFunc("POST /api/auth/logout", s.requireChatSession(s.logoutAuthSession))
	mux.HandleFunc("GET /api/messages", s.requireChatUser(s.listMessages))
	mux.HandleFunc("POST /api/messages", s.requireChatUser(s.createMessage))
	mux.HandleFunc("GET /api/messages/search", s.requireChatUser(s.searchMessagesHandler))
	mux.HandleFunc("GET /api/messages/files", s.requireChatUser(s.listChatFilesHandler))
	mux.HandleFunc("GET /api/messages/{id}/context", s.requireChatUser(s.messageContextHandler))
	mux.HandleFunc("POST /api/messages/{id}/speech", s.requireChatUser(s.messageSpeechHandler))
	mux.HandleFunc("GET /api/shares", s.requireChatUser(s.listShares))
	mux.HandleFunc("POST /api/shares", s.requireChatUser(s.createShare))
	mux.HandleFunc("DELETE /api/shares/{id}", s.requireChatUser(s.deleteShare))
	mux.HandleFunc("GET /api/shares/{token}", s.getPublicShare)
	mux.HandleFunc("GET /api/ws", s.chatWebSocket)
	mux.HandleFunc("GET /api/sandbox/desktop", s.sandboxDesktop)
	mux.HandleFunc("POST /api/uploads/presign", s.requireChatUser(s.presignUpload))
	mux.HandleFunc("POST /api/analytics/events", s.requireChatUser(s.ingestAnalyticsEvents))
	// 兜底拦截未注册的 /api/* 路径，防止本地启用 FrontendDir 时落入下方静态文件服务器。
	mux.Handle("/api/", http.NotFoundHandler())
	if appConfig.FrontendDir != "" {
		mux.HandleFunc("GET /oauth/authorize", s.serveFrontendShell)
		mux.HandleFunc("GET /s/{token}", s.serveFrontendShell)
		mux.Handle("GET /", http.FileServer(http.Dir(appConfig.FrontendDir)))
	}
	return mux
}

// serveFrontendShell 为公开分享等前端子路由直接返回 SPA 的 index.html 外壳，避免 http.ServeFile 对特定后缀产生重定向。
func (s *server) serveFrontendShell(w http.ResponseWriter, r *http.Request) {
	file, err := os.Open(filepath.Join(s.appConfig.FrontendDir, "index.html"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "index.html", info.ModTime(), file)
}

// healthz 在排空时提前返回 503 让网关摘流，平时同时探测 PostgreSQL 与 Redis 连通性。
func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	if s.drainCtx != nil && s.drainCtx.Err() != nil {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	if err := s.databasePool.Ping(r.Context()); err != nil {
		slog.Error("database health check failed", "error", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := s.redisClient.Ping(r.Context()).Err(); err != nil {
		slog.Error("redis health check failed", "error", err)
		http.Error(w, "redis unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok"))
}
