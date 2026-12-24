// 本文件是 httpapi 包的总入口：创建 server 并注册健康检查、聊天业务接口、管理与 WebSocket 等全部 HTTP 路由。

package httpapi

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/aliyun"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/analytics"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/config"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// server 共享请求处理所需的连接池、Redis 客户端、服务配置与对象存储。
type server struct {
	wsCtx              context.Context
	drainCtx           context.Context
	databasePool       *pgxpool.Pool
	redisClient        *redis.Client
	queries            *database.Queries
	appConfig          config.Config
	httpClient         *http.Client
	speechHTTPClient   *http.Client
	amapHTTPClient     *http.Client
	smsClient          *aliyun.Client
	previewClient      *http.Client
	previewSlots       chan struct{}
	cfAccess           *cfAccessVerifier
	connections        *chatConnections
	services           *services.Store
	agents             *agent.Executor
	storage            *storage.Store
	sandbox            *sandbox.Store
	execTokens         *sandbox.ExecTokenStore
	agentHistorySem    chan struct{}
	agentFileUploadSem chan struct{}
	push               *push.Service
	analytics          *analytics.Sink
}

// NewHandler 装配聊天与管理接口；聊天输入落库后直接唤醒本机 Agent 执行器并经 Redis 广播聊天推送，排空时摘流并在关闭 HTTP 时断开 WebSocket。
func NewHandler(wsCtx, drainCtx context.Context, databasePool *pgxpool.Pool, redisClient *redis.Client, appConfig config.Config, serviceSettings *services.Store, agents *agent.Executor, objectStore *storage.Store, pushService *push.Service, analyticsSink *analytics.Sink) http.Handler {
	httpClient := &http.Client{Timeout: 10 * time.Second}
	var smsClient *aliyun.Client
	if appConfig.SMS.Enabled() {
		smsClient = aliyun.NewClient(appConfig.SMS.AccessKeyID, appConfig.SMS.AccessKeySecret, aliyunSMSTimeout)
	}
	s := &server{
		wsCtx:        wsCtx,
		drainCtx:     drainCtx,
		databasePool: databasePool,
		redisClient:  redisClient,
		queries:      database.New(databasePool),
		appConfig:    appConfig,
		httpClient:   httpClient,
		smsClient:    smsClient,
		speechHTTPClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		amapHTTPClient: &http.Client{
			Timeout:       amapRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		// 网页与配图共用独立的直连连接池，逐次检查实际拨号地址，不沿用服务端代理。
		previewSlots: make(chan struct{}, 8),
		previewClient: &http.Client{
			Transport: &http.Transport{
				// 连接池可能在原请求取消后继续建连，TCP 和 TLS 各自都要有超时。
				DialContext:            (&net.Dialer{Timeout: 2 * time.Second, Control: checkPreviewAddress}).DialContext,
				TLSHandshakeTimeout:    2 * time.Second,
				MaxResponseHeaderBytes: 64 << 10,
				MaxConnsPerHost:        4,
				MaxIdleConns:           16,
				IdleConnTimeout:        30 * time.Second,
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				req.Header.Del("Referer")
				if len(via) > 3 || !allowedPreviewURL(req.URL) {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
		cfAccess:           newCFAccessVerifier(appConfig.CFAccessTeamDomain, appConfig.CFAccessAUD, httpClient),
		connections:        newChatConnections(),
		services:           serviceSettings,
		agents:             agents,
		storage:            objectStore,
		sandbox:            sandbox.New(databasePool, redisClient, serviceSettings, objectStore, appConfig.Sandbox),
		execTokens:         sandbox.NewExecTokenStore(redisClient),
		agentHistorySem:    make(chan struct{}, agentHistoryMaxConcurrent),
		agentFileUploadSem: make(chan struct{}, agentFileUploadMaxConcurrent),
		push:               pushService,
		analytics:          analyticsSink,
	}
	go s.listenForUserMessages(wsCtx)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("GET /admin/snapshot", s.requireAdmin(http.HandlerFunc(s.adminSnapshot)))
	mux.Handle("GET /admin/analytics", s.requireAdmin(http.HandlerFunc(s.adminAnalytics)))
	mux.Handle("GET /admin/timeline", s.requireAdmin(http.HandlerFunc(s.adminTimeline)))
	mux.Handle("GET /admin/wiki", s.requireAdmin(http.HandlerFunc(s.adminWiki)))
	mux.Handle("GET /admin/wiki/page", s.requireAdmin(http.HandlerFunc(s.adminWikiPage)))
	mux.Handle("GET /admin/schedules", s.requireAdmin(http.HandlerFunc(s.adminSchedules)))
	mux.Handle("GET /admin/system-prompt", s.requireAdmin(http.HandlerFunc(s.adminSystemPrompt)))
	mux.Handle("GET /admin/collector", s.requireAdmin(http.HandlerFunc(s.adminCollector)))
	mux.HandleFunc("POST /api/collector/events", s.ingestCollectorEvents)
	mux.HandleFunc("GET /api/credentials", s.requireChatUser(s.listUserCredentials))
	mux.HandleFunc("PATCH /api/credentials/{id}", s.requireChatUser(s.updateUserCredential))
	mux.HandleFunc("DELETE /api/credentials/{id}", s.requireChatUser(s.deleteUserCredential))
	mux.HandleFunc("POST /api/credential-requests/{id}/submit", s.requireChatUser(s.submitCredentialRequest))
	mux.HandleFunc("POST /api/credential-requests/{id}/cancel", s.requireChatUser(s.cancelCredentialRequest))
	mux.HandleFunc("PUT /api/form-requests/{id}/draft", s.requireChatUser(s.saveFormDraft))
	mux.HandleFunc("POST /api/form-requests/{id}/submit", s.requireChatUser(s.submitFormRequest))
	mux.HandleFunc("POST /api/form-requests/{id}/cancel", s.requireChatUser(s.cancelFormRequest))
	mux.HandleFunc("POST /api/questions/{id}/answer", s.requireChatUser(s.answerQuestion))
	mux.HandleFunc("POST /api/questions/{id}/skip", s.requireChatUser(s.skipQuestion))
	mux.HandleFunc("GET /api/push/config", s.requireChatUser(s.getPushConfig))
	mux.HandleFunc("POST /api/push/subscriptions", s.requireChatUser(s.upsertPushSubscription))
	mux.HandleFunc("DELETE /api/push/subscriptions", s.requireChatUser(s.deletePushSubscription))
	mux.Handle("GET /admin/chatgpt", s.requireAdmin(http.HandlerFunc(s.adminChatGPT)))
	mux.Handle("POST /admin/chatgpt/start", s.requireAdmin(http.HandlerFunc(s.startAdminChatGPT)))
	mux.Handle("POST /admin/chatgpt/complete", s.requireAdmin(http.HandlerFunc(s.completeAdminChatGPT)))
	mux.Handle("DELETE /admin/chatgpt", s.requireAdmin(http.HandlerFunc(s.deleteAdminChatGPT)))
	mux.HandleFunc("GET /api/auth/config", s.getAuthConfig)
	mux.HandleFunc("POST /api/auth/register", s.registerAuthAccount)
	mux.HandleFunc("POST /api/auth/login", s.loginAuthAccount)
	mux.HandleFunc("POST /api/auth/sms/send", s.sendLoginSMSCode)
	mux.HandleFunc("POST /api/auth/sms/verify", s.verifyLoginSMSCode)
	mux.HandleFunc("PATCH /api/auth/account", s.requireChatSession(s.updateAuthAccount))
	mux.HandleFunc("POST /api/auth/account/phone/send", s.requireChatSession(s.sendBindPhoneSMSCode))
	mux.HandleFunc("POST /api/auth/account/phone/bind", s.requireChatSession(s.bindAccountPhone))
	mux.HandleFunc("POST /api/auth/dev-login", s.devLogin)
	mux.HandleFunc("GET /api/auth/session", s.requireChatSession(s.getAuthSession))
	mux.HandleFunc("POST /api/auth/logout", s.requireChatSession(s.logoutAuthSession))
	mux.HandleFunc("GET /api/messages", s.requireChatUser(s.listMessages))
	mux.HandleFunc("POST /api/messages", s.requireChatUser(s.createMessage))
	mux.HandleFunc("GET /api/messages/search", s.requireChatUser(s.searchMessagesHandler))
	mux.HandleFunc("GET /api/messages/files", s.requireChatUser(s.listChatFilesHandler))
	mux.HandleFunc("GET /api/messages/{id}/context", s.requireChatUser(s.messageContextHandler))
	mux.HandleFunc("PUT /api/messages/{id}/bookmark", s.requireChatUser(s.bookmarkMessageHandler))
	mux.HandleFunc("DELETE /api/messages/{id}/bookmark", s.requireChatUser(s.unbookmarkMessageHandler))
	mux.HandleFunc("GET /api/bookmarks", s.requireChatUser(s.listBookmarksHandler))
	mux.HandleFunc("POST /api/messages/{id}/speech", s.requireChatUser(s.messageSpeechHandler))
	mux.HandleFunc("POST /api/audio/transcribe", s.requireChatUser(s.transcribeAudioHandler))
	mux.HandleFunc("GET /api/ws", s.chatWebSocket)
	mux.HandleFunc("POST /api/files/resolve", s.requireChatUser(s.resolveFiles))
	mux.HandleFunc("POST /api/links/preview", s.requireChatUser(s.linkPreview))
	mux.HandleFunc("GET /api/media/{action}", s.readMedia)
	mux.HandleFunc("POST /api/uploads/presign", s.requireChatUser(s.presignUpload))
	mux.HandleFunc("POST /api/analytics/events", s.requireChatUser(s.ingestAnalyticsEvents))
	mux.HandleFunc("GET /api/agent/v1/amap/{path...}", s.proxyAmapRequest)
	mux.HandleFunc("GET /api/agent/v1/files", s.requireAgentToken(s.handleAgentFileDownload))
	mux.HandleFunc("POST /api/agent/v1/files", s.requireAgentToken(s.handleAgentFileUpload))
	mux.HandleFunc("POST /api/agent/v1/schedules", s.requireAgentToken(s.handleAgentSchedules))
	mux.HandleFunc("POST /api/agent/v1/forms/request", s.requireAgentToken(s.handleAgentFormRequest))
	mux.HandleFunc("POST /api/agent/v1/credentials", s.requireAgentToken(s.handleAgentCredentials))
	mux.HandleFunc("POST /api/agent/v1/browser/fill", s.requireAgentToken(s.handleAgentBrowserFill))
	mux.HandleFunc("GET /api/agent/v1/wiki", s.requireAgentToken(s.handleAgentWiki))
	mux.HandleFunc("POST /api/agent/v1/wiki", s.requireAgentToken(s.handleAgentWikiWrite))
	mux.HandleFunc("GET /api/agent/v1/bookmarks", s.requireAgentToken(s.handleAgentBookmarks))
	mux.HandleFunc("GET /api/agent/v1/bookmarks/read", s.requireAgentToken(s.handleAgentBookmarkRead))
	mux.HandleFunc("GET /api/agent/v1/history", s.requireAgentToken(s.handleAgentHistorySearch))
	mux.HandleFunc("GET /api/agent/v1/history/read", s.requireAgentToken(s.handleAgentHistoryRead))
	mux.HandleFunc("GET /api/agent/v1/collector/events", s.requireAgentToken(s.handleAgentCollectorEvents))
	// 兜底拦截未注册的 /api/* 路径，防止本地启用 FrontendDir 时落入下方静态文件服务器。
	mux.Handle("/api/", http.NotFoundHandler())
	if appConfig.FrontendDir != "" {
		mux.Handle("GET /", http.FileServer(http.Dir(appConfig.FrontendDir)))
	}
	return mux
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
