// 本文件包装标准库 slog.Handler，在保留原有标准输出日志的前提下，异步将系统级与其他用户的 Error 日志
// （以及显式标记 include_self 的工具报错）去重写入指定接收人的 collector_events。

package errorcollector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	errorEventSource    = "server_error"
	errorEventApp       = "aether-backend"
	systemSenderName    = "system"
	includeSelfAttrKey  = "error_collector_include_self"
	eventBufferSize     = 128
	dedupWindow         = 5 * time.Minute
	writeTimeout        = 3 * time.Second
	drainTimeout        = 3 * time.Second
	maxChannelRunes     = 240
	maxBodyRunes        = 8000
	maxAttrValueRunes   = 400
	maxMetadataAttrKeys = 16
)

// detailField 保存从日志属性提取出的单条键值上下文。
type detailField struct {
	key   string
	value string
}

// pendingError 是从 slog.Record 脱离后投入后台队列的轻量事件快照。
type pendingError struct {
	occurredAt  time.Time
	message     string
	actorUserID *uuid.UUID
	errorText   string
	details     []detailField
}

// Sink 持有单消费者后台协程与有界队列，负责按 5 分钟窗口去重并异步落库，停机时通过 stopCh 无竞态排空。
type Sink struct {
	databasePool *pgxpool.Pool
	base         slog.Handler
	targetUserID uuid.UUID
	appEnv       string
	events       chan pendingError
	stopCh       chan struct{}
	done         chan struct{}
	closeOnce    sync.Once
}

// Handler 实现 slog.Handler 接口，所有日志照常透传给 base，遇到非接收人自身的 Error 时顺手投递到共享 Sink。
type Handler struct {
	base        slog.Handler
	sink        *Sink
	preAttrs    []slog.Attr
	groupPrefix string
}

// IncludeSelf 返回显式放行属性，供工具执行失败等对用户不可见的报错携带，使接收人本人触发的该类错误也写入 collector_events。
func IncludeSelf() slog.Attr {
	return slog.Bool(includeSelfAttrKey, true)
}

// New 创建并启动服务端错误采集管道，返回可交给 slog.SetDefault 的 Handler 与供停机排空调用的 Sink。
func New(base slog.Handler, pool *pgxpool.Pool, targetUserID uuid.UUID, appEnv string) (*Handler, *Sink) {
	sink := &Sink{
		databasePool: pool,
		base:         base,
		targetUserID: targetUserID,
		appEnv:       appEnv,
		events:       make(chan pendingError, eventBufferSize),
		stopCh:       make(chan struct{}),
		done:         make(chan struct{}),
	}
	go sink.run()
	return &Handler{base: base, sink: sink}, sink
}

// Enabled 透传底层日志级别判断。
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.base.Enabled(ctx, level)
}

// Handle 先确保日志写入标准输出，再将 Error 级别事件非阻塞投入异步采集队列。
func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	err := h.base.Handle(ctx, record)
	if record.Level >= slog.LevelError {
		h.sink.enqueue(record, h.preAttrs, h.groupPrefix)
	}
	return err
}

// WithAttrs 返回附带固定属性的派生 Handler，与原 Handler 共享同一个后台 Sink。
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	combined := make([]slog.Attr, 0, len(h.preAttrs)+len(attrs))
	combined = append(combined, h.preAttrs...)
	for _, attr := range attrs {
		combined = append(combined, prefixAttr(h.groupPrefix, attr))
	}
	return &Handler{
		base:        h.base.WithAttrs(attrs),
		sink:        h.sink,
		preAttrs:    combined,
		groupPrefix: h.groupPrefix,
	}
}

// WithGroup 返回带分组前缀的派生 Handler，保持与底层 slog 分组语义一致。
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &Handler{
		base:        h.base.WithGroup(name),
		sink:        h.sink,
		preAttrs:    h.preAttrs,
		groupPrefix: joinGroup(h.groupPrefix, name),
	}
}

// Close 通知后台协程在有限时间内刷完缓冲事件并退出；可安全重复调用，且不会关闭 events 通道导致并发写 panic。
func (s *Sink) Close() {
	s.closeOnce.Do(func() {
		close(s.stopCh)
		<-s.done
	})
}

// enqueue 从日志记录提取错误详情并默认过滤接收人自己的错误（显式携带 IncludeSelf 的工具报错除外）；
// 通道满或已停机时直接丢弃，绝不阻塞调用方。
func (s *Sink) enqueue(record slog.Record, preAttrs []slog.Attr, groupPrefix string) {
	select {
	case <-s.stopCh:
		return
	default:
	}

	occurredAt := record.Time.UTC()
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}

	event := pendingError{
		occurredAt: occurredAt,
		message:    strings.TrimSpace(record.Message),
	}
	isSelf := false
	includeSelf := false
	consume := func(key string, value slog.Value) {
		value = value.Resolve()
		if key == includeSelfAttrKey {
			if value.Kind() == slog.KindBool && value.Bool() {
				includeSelf = true
			}
			return
		}
		if key == "user_id" {
			if parsed, ok := parseUserID(value); ok {
				if parsed == s.targetUserID {
					isSelf = true
				}
				idCopy := parsed
				event.actorUserID = &idCopy
				return
			}
		}
		if key == "error" {
			text := strings.TrimSpace(value.String())
			if text != "" {
				event.errorText = text
			}
			return
		}
		text := strings.TrimSpace(value.String())
		if key != "" && text != "" {
			event.details = append(event.details, detailField{
				key:   key,
				value: truncateRunes(text, maxAttrValueRunes),
			})
		}
	}

	for _, attr := range preAttrs {
		walkAttr("", attr, consume)
	}
	record.Attrs(func(attr slog.Attr) bool {
		walkAttr(groupPrefix, attr, consume)
		return true
	})
	if isSelf && !includeSelf {
		return
	}

	select {
	case <-s.stopCh:
	case s.events <- event:
	default:
	}
}

// run 作为单消费者协程串行消费缓冲事件，持有无需加锁的 5 分钟内存去重表，收到停机信号后排空退出。
func (s *Sink) run() {
	defer close(s.done)
	seen := map[string]int64{}
	var lastPruneBucket int64
	for {
		select {
		case event := <-s.events:
			writeCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
			s.persist(writeCtx, event, seen, &lastPruneBucket)
			cancel()
		case <-s.stopCh:
			s.drain(seen, &lastPruneBucket)
			return
		}
	}
}

// drain 在停机截止时间内尽量写完缓冲队列里的残余错误事件。
func (s *Sink) drain(seen map[string]int64, lastPruneBucket *int64) {
	drainCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	for {
		select {
		case event := <-s.events:
			if drainCtx.Err() != nil {
				return
			}
			s.persist(drainCtx, event, seen, lastPruneBucket)
		default:
			return
		}
	}
}

// persist 对单条错误执行 5 分钟时间桶去重并写入 collector_events；写库失败时只直写 base 日志避免递归死循环。
func (s *Sink) persist(ctx context.Context, event pendingError, seen map[string]int64, lastPruneBucket *int64) {
	channel := event.message
	if channel == "" {
		channel = errorEventSource
	}
	channel = truncateRunes(channel, maxChannelRunes)

	bucket := event.occurredAt.UTC().Truncate(dedupWindow).Unix()
	externalID := buildExternalID(bucket, event.actorUserID, channel)
	if prevBucket, exists := seen[externalID]; exists && prevBucket == bucket {
		return
	}

	fallbackSender := systemSenderName
	if event.actorUserID != nil {
		fallbackSender = event.actorUserID.String()
	}

	_, err := database.New(s.databasePool).InsertServerErrorCollectorEvent(ctx, database.InsertServerErrorCollectorEventParams{
		UserID:         s.targetUserID,
		Source:         errorEventSource,
		App:            errorEventApp,
		Channel:        channel,
		ActorUserID:    event.actorUserID,
		FallbackSender: fallbackSender,
		Body:           buildEventBody(channel, event),
		Metadata:       buildEventMetadata(s.appEnv, event),
		ExternalID:     externalID,
		OccurredAt:     event.occurredAt.UTC(),
	})
	if err != nil {
		// 直接写入底层 handler，绝不再触发外层 Error 拦截，彻底杜绝数据库故障时的递归风暴。
		s.logInternalWarning("write server error collector event failed", err)
		return
	}

	if bucket > *lastPruneBucket {
		for key, recordedBucket := range seen {
			if recordedBucket < bucket {
				delete(seen, key)
			}
		}
		*lastPruneBucket = bucket
	}
	seen[externalID] = bucket
}

// logInternalWarning 绕过当前 Handler 直接向底层输出告警，用于记录采集管道自身的写库异常。
func (s *Sink) logInternalWarning(message string, err error) {
	record := slog.NewRecord(time.Now(), slog.LevelWarn, message, 0)
	record.AddAttrs(slog.Any("error", err))
	_ = s.base.Handle(context.Background(), record)
}

// buildExternalID 生成跨实例一致的 5 分钟幂等键，使同类高频报错在单个窗口内只落库一条。
func buildExternalID(bucket int64, actorUserID *uuid.UUID, channel string) string {
	actorKey := systemSenderName
	if actorUserID != nil {
		actorKey = actorUserID.String()
	}
	digest := sha256.Sum256([]byte(channel))
	return fmt.Sprintf("%d:%s:%s", bucket, actorKey, hex.EncodeToString(digest[:8]))
}

// buildEventBody 将错误正文置顶并附带关键上下文字段，确保摘要截断时优先保留核心报错原因。
func buildEventBody(channel string, event pendingError) string {
	parts := make([]string, 0, len(event.details)+1)
	if event.errorText != "" {
		parts = append(parts, event.errorText)
	}
	if len(event.details) > 0 {
		detailPairs := make([]string, 0, len(event.details))
		for _, field := range event.details {
			detailPairs = append(detailPairs, field.key+"="+field.value)
		}
		parts = append(parts, strings.Join(detailPairs, " "))
	}
	body := strings.Join(parts, "\n")
	if body == "" {
		body = channel
	}
	return truncateRunes(body, maxBodyRunes)
}

// buildEventMetadata 将运行环境、触发用户 UUID 与有限条结构化属性编码为合法 JSON 对象。
func buildEventMetadata(appEnv string, event pendingError) []byte {
	payload := map[string]any{
		"app_env": appEnv,
	}
	if event.actorUserID != nil {
		payload["user_id"] = event.actorUserID.String()
	}
	if len(event.details) > 0 {
		attrs := make(map[string]string, min(len(event.details), maxMetadataAttrKeys))
		for _, field := range event.details {
			if len(attrs) >= maxMetadataAttrKeys {
				break
			}
			attrs[field.key] = field.value
		}
		payload["attrs"] = attrs
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return []byte("{}")
	}
	return encoded
}

// parseUserID 从 slog.Value 中兼容解析 uuid.UUID、*uuid.UUID 或标准 UUID 字符串。
func parseUserID(value slog.Value) (uuid.UUID, bool) {
	switch typed := value.Any().(type) {
	case uuid.UUID:
		return typed, typed != uuid.Nil
	case *uuid.UUID:
		if typed == nil || *typed == uuid.Nil {
			return uuid.Nil, false
		}
		return *typed, true
	case string:
		parsed, err := uuid.Parse(strings.TrimSpace(typed))
		return parsed, err == nil && parsed != uuid.Nil
	case fmt.Stringer:
		parsed, err := uuid.Parse(strings.TrimSpace(typed.String()))
		return parsed, err == nil && parsed != uuid.Nil
	default:
		return uuid.Nil, false
	}
}

// walkAttr 递归展开 slog.KindGroup 并拼接完整属性名。
func walkAttr(prefix string, attr slog.Attr, visit func(key string, value slog.Value)) {
	attr.Value = attr.Value.Resolve()
	if attr.Equal(slog.Attr{}) {
		return
	}
	if attr.Value.Kind() == slog.KindGroup {
		nextPrefix := joinGroup(prefix, attr.Key)
		for _, child := range attr.Value.Group() {
			walkAttr(nextPrefix, child, visit)
		}
		return
	}
	visit(joinGroup(prefix, attr.Key), attr.Value)
}

// prefixAttr 在 WithAttrs 调用时固定当前的分组前缀。
func prefixAttr(prefix string, attr slog.Attr) slog.Attr {
	if prefix == "" || attr.Key == "" {
		return attr
	}
	return slog.Attr{Key: joinGroup(prefix, attr.Key), Value: attr.Value}
}

// joinGroup 用点号拼接非空分组前缀与属性名。
func joinGroup(prefix, name string) string {
	if prefix == "" {
		return name
	}
	if name == "" {
		return prefix
	}
	return prefix + "." + name
}

// truncateRunes 按 Unicode 字符数截断过长文本，避免把多字节 UTF-8 字符切碎。
func truncateRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
