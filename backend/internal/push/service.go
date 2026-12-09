// 本文件提供跨实例前台在线态追踪与 Web Push 异步/同步投递服务，负责前台免打扰、并发发送、失效订阅清理与回复纯文本摘要。

package push

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	// activePresenceTTL 略大于 WebSocket 30s 心跳周期的两倍，容器意外崩溃后过期的在线条目会自动失效。
	activePresenceTTL = 70 * time.Second
	// activePresenceKeyTTL 给整个用户在线 ZSET 设置兜底过期时间，避免 Redis 残留空键。
	activePresenceKeyTTL = 75 * time.Second
	// asyncSendTimeout 是单次异步推送任务（含查库与多设备并发投递）的总超时。
	asyncSendTimeout = 15 * time.Second
	// maxAsyncTasks 限制同时在飞的异步推送任务数，避免突发流量下无界派生 goroutine。
	maxAsyncTasks = 32
	// maxDeviceConcurrency 限制单个用户向多个订阅设备并发发送时的并发度。
	maxDeviceConcurrency = 8
	// DefaultReplyPreviewRunes 是最终回复通知正文的默认纯文本截断长度。
	DefaultReplyPreviewRunes = 100
)

var (
	// markdownLinkPattern 匹配普通与引用芯片形式的 Markdown 链接 [文本](url) 或 ![alt](url)。
	markdownLinkPattern = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	// markdownCodeFencePattern 匹配围栏代码块起止行 ```lang。
	markdownCodeFencePattern = regexp.MustCompile("(?m)^[ \t]*```[^\\n]*$")
	// markdownLinePrefixPattern 匹配行首标题 #、引用 >、无序或有序列表前缀。
	markdownLinePrefixPattern = regexp.MustCompile(`(?m)^[ \t]*(?:#{1,6}[ \t]+|>[ \t]*|[-*+][ \t]+|\d+\.[ \t]+)`)
	// markdownInlineSyntaxPattern 清理行内强调与代码反引号标记。
	markdownInlineSyntaxPattern = regexp.MustCompile("[`*_~]+")
)

// Service 管理 Web Push 的配置、前台在线态与多设备投递；当未配置 VAPID 时仍可安全调用，推送操作静默跳过。
type Service struct {
	pool        *pgxpool.Pool
	redisClient *redis.Client
	httpClient  *http.Client
	vapid       *parsedVAPID
	sem         chan struct{}
	wg          sync.WaitGroup
}

// New 创建推送服务；VAPID 全留空时返回未启用状态的 Service，不阻止后端启动。
func New(pool *pgxpool.Pool, redisClient *redis.Client, cfg Config) (*Service, error) {
	vapid, err := parseVAPID(cfg)
	if err != nil {
		return nil, err
	}
	return &Service{
		pool:        pool,
		redisClient: redisClient,
		httpClient:  newPushHTTPClient(),
		vapid:       vapid,
		sem:         make(chan struct{}, maxAsyncTasks),
	}, nil
}

// Enabled 返回服务端是否已完整配置 VAPID 并允许设备订阅通知。
func (s *Service) Enabled() bool {
	return s != nil && s.vapid != nil
}

// PublicKey 返回下发给浏览器 pushManager.subscribe 的规范化 Base64URL VAPID 公钥。
func (s *Service) PublicKey() string {
	if !s.Enabled() {
		return ""
	}
	return s.vapid.publicKey
}

// activePresenceKey 生成单个用户前台活跃 WebSocket 连接集合的 Redis 键名。
func activePresenceKey(userID uuid.UUID) string {
	return "chat:active:" + userID.String()
}

// MarkActive 登记或续期一条处于前台可见态的聊天 WebSocket 连接；在建连、切回前台与前台心跳成功后调用。
func (s *Service) MarkActive(ctx context.Context, userID uuid.UUID, connID string) {
	if s == nil || s.redisClient == nil || connID == "" {
		return
	}
	now := time.Now()
	key := activePresenceKey(userID)
	pipe := s.redisClient.Pipeline()
	pipe.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(now.Unix(), 10))
	pipe.ZAdd(ctx, key, redis.Z{Score: float64(now.Add(activePresenceTTL).Unix()), Member: connID})
	pipe.Expire(ctx, key, activePresenceKeyTTL)
	if _, err := pipe.Exec(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("mark active chat presence failed", "user_id", userID, "error", err)
	}
}

// MarkInactive 在聊天连接切入后台或断开时立即移除该连接的在线条目，使后续通知可立刻送达设备。
func (s *Service) MarkInactive(userID uuid.UUID, connID string) {
	if s == nil || s.redisClient == nil || connID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.redisClient.ZRem(ctx, activePresenceKey(userID), connID).Err(); err != nil {
		slog.Warn("remove active chat presence failed", "user_id", userID, "error", err)
	}
}

// isUserActive 检查该用户在任一后端实例上是否仍有未过期的前台聊天连接。
func (s *Service) isUserActive(ctx context.Context, userID uuid.UUID) bool {
	if s == nil || s.redisClient == nil {
		return false
	}
	count, err := s.redisClient.ZCount(ctx, activePresenceKey(userID), strconv.FormatInt(time.Now().Unix(), 10), "+inf").Result()
	if err != nil {
		slog.Warn("check active chat presence failed", "user_id", userID, "error", err)
		return false
	}
	return count > 0
}

// SendAsync 异步向指定用户的所有订阅设备投递通知；若用户此刻正停留在前台页面则静默跳过，不阻塞调用方事务或 Agent loop。
func (s *Service) SendAsync(userID uuid.UUID, payload Payload) {
	if !s.Enabled() {
		return
	}
	select {
	case s.sem <- struct{}{}:
	default:
		slog.Warn("push delivery queue full, dropping notification", "user_id", userID, "tag", payload.Tag)
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { <-s.sem }()
		ctx, cancel := context.WithTimeout(context.Background(), asyncSendTimeout)
		defer cancel()
		if s.isUserActive(ctx, userID) {
			return
		}
		s.deliverToUser(ctx, userID, payload)
	}()
}

// Wait 等待已在途的异步推送请求完成（或随超时结束），用于进程优雅停机阶段。
func (s *Service) Wait() {
	if s == nil {
		return
	}
	s.wg.Wait()
}

// SendTestToEndpoint 同步向当前用户指定的单个设备发送测试通知，绕过前台免打扰检查以便实时验证设备通道。
func (s *Service) SendTestToEndpoint(ctx context.Context, userID uuid.UUID, endpoint string) error {
	if !s.Enabled() {
		return fmt.Errorf("设备通知服务未配置")
	}
	queries := database.New(s.pool)
	row, err := queries.GetUserPushSubscriptionByEndpoint(ctx, database.GetUserPushSubscriptionByEndpointParams{
		UserID:   userID,
		Endpoint: endpoint,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSubscriptionNotFound
	}
	if err != nil {
		return err
	}
	err = sendWebPush(ctx, s.httpClient, s.vapid, Subscription{
		Endpoint: row.Endpoint,
		P256dh:   row.P256dh,
		Auth:     row.Auth,
	}, Payload{
		Title:   "aether",
		Body:    "这是一条测试通知，当前设备已可正常接收提醒。",
		URL:     "/",
		Tag:     "aether-test",
		Urgency: "high",
	})
	if errors.Is(err, errSubscriptionGone) {
		if delErr := queries.DeletePushSubscriptionByEndpoint(ctx, row.Endpoint); delErr != nil {
			slog.Warn("delete expired push subscription failed", "user_id", userID, "error", delErr)
		}
		return ErrSubscriptionExpired
	}
	return err
}

var (
	// ErrSubscriptionNotFound 表示数据库里没有找到属于当前用户的该设备订阅。
	ErrSubscriptionNotFound = errors.New("push subscription not found")
	// ErrSubscriptionExpired 表示推送服务告知该订阅已失效并已自动清理。
	ErrSubscriptionExpired = errors.New("push subscription expired")
)

// deliverToUser 查询该用户的全部设备并受限并发投递；遇到 404/410 自动清理僵尸订阅。
func (s *Service) deliverToUser(ctx context.Context, userID uuid.UUID, payload Payload) {
	queries := database.New(s.pool)
	rows, err := queries.ListUserPushSubscriptions(ctx, userID)
	if err != nil {
		slog.Warn("list push subscriptions failed", "user_id", userID, "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	deviceSem := make(chan struct{}, maxDeviceConcurrency)
	var wg sync.WaitGroup
	for _, row := range rows {
		deviceSem <- struct{}{}
		wg.Add(1)
		go func(row database.ListUserPushSubscriptionsRow) {
			defer wg.Done()
			defer func() { <-deviceSem }()
			err := sendWebPush(ctx, s.httpClient, s.vapid, Subscription{
				Endpoint: row.Endpoint,
				P256dh:   row.P256dh,
				Auth:     row.Auth,
			}, payload)
			if err == nil {
				return
			}
			if errors.Is(err, errSubscriptionGone) {
				if delErr := queries.DeletePushSubscriptionByEndpoint(ctx, row.Endpoint); delErr != nil {
					slog.Warn("delete expired push subscription failed", "user_id", userID, "error", delErr)
				}
				return
			}
			slog.Warn("send web push failed", "user_id", userID, "subscription_id", row.ID, "error", err)
		}(row)
	}
	wg.Wait()
}

// ReplyPreview 去除常见 Markdown 格式标记、折叠空白并按字符数截断，生成适合锁屏通知展示的纯文本预览。
func ReplyPreview(markdown string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = DefaultReplyPreviewRunes
	}
	text := markdownCodeFencePattern.ReplaceAllString(markdown, " ")
	text = markdownLinkPattern.ReplaceAllString(text, "$1")
	text = markdownLinePrefixPattern.ReplaceAllString(text, "")
	text = markdownInlineSyntaxPattern.ReplaceAllString(text, "")
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return "aether 回复了你"
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}
