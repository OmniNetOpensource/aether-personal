// 本文件实现跨实例流式文本广播与临时草稿快照：请求阶段边收 SSE 边通过 Redis Pub/Sub 合帧推送增量，落库或中断时统一清理草稿。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	// ChatStreamChannel 是跨实例实时流式文本增量与草稿重置的 Redis 广播频道。
	ChatStreamChannel = "chat:stream"
	// StreamEventDelta 表示一条新增的流式可见文本分片。
	StreamEventDelta = "stream_delta"
	// StreamEventReset 表示当前正在生成的流式草稿已被放弃（重试、切备用模型或失败），前端应立即清空草稿。
	StreamEventReset = "stream_reset"

	streamDraftTTL      = 120 * time.Second
	streamFlushInterval = 50 * time.Millisecond
	streamFlushMinBytes = 128

	minThoughtHeadingRunes = 2
	maxThoughtHeadingRunes = 90
)

// StreamEvent 是通过 Redis Pub/Sub 在多实例之间传递的流式广播帧，仅承载对用户可见的正文增量或重置信号。
// Index 标识同一响应中多条助手消息的 0-based 序号，前端据此渲染为各自独立的流式草稿气泡。
type StreamEvent struct {
	UserID  uuid.UUID `json:"user_id"`
	Type    string    `json:"type"`
	ReplyID uuid.UUID `json:"reply_id"`
	Seq     int       `json:"seq,omitempty"`
	Index   int       `json:"index,omitempty"`
	Delta   string    `json:"delta,omitempty"`
}

// StreamDraft 缓存在 Redis 中的当前活跃流式草稿快照，用于浏览器断线重连或刷新页面时立即接续展示。
// Messages 保存当前响应中按序生成的各条气泡正文；Text 保留合并文本供滚动升级期间的旧连接兼容读取。
type StreamDraft struct {
	ReplyID  uuid.UUID `json:"reply_id"`
	Seq      int       `json:"seq"`
	Messages []string  `json:"messages,omitempty"`
	Text     string    `json:"text,omitempty"`
}

// streamDraftKey 生成单个用户当前活跃流式草稿的 Redis 键名。
func streamDraftKey(userID uuid.UUID) string {
	return "chat:stream_draft:" + userID.String()
}

// LoadStreamDraft 读取指定用户正在生成中的流式草稿快照；无活跃草稿时返回 nil。
func LoadStreamDraft(ctx context.Context, redisClient *redis.Client, userID uuid.UUID) (*StreamDraft, error) {
	if redisClient == nil {
		return nil, nil
	}
	raw, err := redisClient.Get(ctx, streamDraftKey(userID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var draft StreamDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return nil, err
	}
	if draft.ReplyID == uuid.Nil {
		return nil, nil
	}
	if len(draft.Messages) == 0 && draft.Text != "" {
		draft.Messages = []string{draft.Text}
	}
	hasContent := false
	for _, message := range draft.Messages {
		if message != "" {
			hasContent = true
			break
		}
	}
	if !hasContent {
		return nil, nil
	}
	if draft.Text == "" {
		draft.Text = strings.Join(draft.Messages, "\n\n")
	}
	return &draft, nil
}

// streamBroadcaster 在单次模型流式请求期间合帧节流并推送可见正文增量，仅由读流协程串行调用。
type streamBroadcaster struct {
	redisClient *redis.Client
	userID      uuid.UUID
	replyID     uuid.UUID
	pending     strings.Builder
	messages    []string
	activeIndex int
	hasActive   bool
	seq         int
	lastFlush   time.Time
}

// newStreamBroadcaster 为单次可见主回复创建流式广播器；缺少 Redis 或占位 ID 时退化为静默空操作。
func newStreamBroadcaster(redisClient *redis.Client, userID, replyID uuid.UUID) *streamBroadcaster {
	return &streamBroadcaster{
		redisClient: redisClient,
		userID:      userID,
		replyID:     replyID,
	}
}

// push 接收单个 SSE 分片提取出的文本增量；切换消息序号时先刷出旧段，首帧、换行、积满阈值或到达节流窗口时立即合并刷出。
func (b *streamBroadcaster) push(index int, delta string) {
	if b == nil || b.redisClient == nil || b.replyID == uuid.Nil || delta == "" || index < 0 {
		return
	}
	if b.hasActive && b.activeIndex != index {
		b.flush()
	}
	isFirstInMessage := index >= len(b.messages) || b.messages[index] == ""
	b.activeIndex = index
	b.hasActive = true
	b.pending.WriteString(delta)
	if b.seq == 0 ||
		isFirstInMessage ||
		strings.ContainsRune(delta, '\n') ||
		b.pending.Len() >= streamFlushMinBytes ||
		time.Since(b.lastFlush) >= streamFlushInterval {
		b.flush()
	}
}

// flush 把缓冲区中的累计增量与最新多气泡草稿快照通过单次 Redis Pipeline 原子往返发出。
func (b *streamBroadcaster) flush() {
	if b == nil || b.redisClient == nil || b.replyID == uuid.Nil || b.pending.Len() == 0 {
		return
	}
	delta := b.pending.String()
	b.pending.Reset()
	for len(b.messages) <= b.activeIndex {
		b.messages = append(b.messages, "")
	}
	b.messages[b.activeIndex] += delta
	b.seq++
	b.lastFlush = time.Now()

	eventBytes, err := json.Marshal(StreamEvent{
		UserID:  b.userID,
		Type:    StreamEventDelta,
		ReplyID: b.replyID,
		Seq:     b.seq,
		Index:   b.activeIndex,
		Delta:   delta,
	})
	if err != nil {
		return
	}
	draftBytes, err := json.Marshal(StreamDraft{
		ReplyID:  b.replyID,
		Seq:      b.seq,
		Messages: b.messages,
		Text:     strings.Join(b.messages, "\n\n"),
	})
	if err != nil {
		return
	}
	publishCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pipe := b.redisClient.Pipeline()
	pipe.Set(publishCtx, streamDraftKey(b.userID), draftBytes, streamDraftTTL)
	pipe.Publish(publishCtx, ChatStreamChannel, eventBytes)
	if _, err := pipe.Exec(publishCtx); err != nil {
		slog.Warn("publish chat stream delta failed", "user_id", b.userID, "reply_id", b.replyID, "error", err)
	}
}

// clearStreamDraft 在回复正式落库后删除 Redis 临时草稿键，避免后续重连读到已提交消息的旧草稿。
func (r *Runner) clearStreamDraft() {
	if r.redisClient == nil {
		return
	}
	clearCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.redisClient.Del(clearCtx, streamDraftKey(r.userID)).Err(); err != nil {
		slog.Warn("clear chat stream draft failed", "user_id", r.userID, "error", err)
	}
}

// resetStream 在请求中断、重试、切备用模型或失败收尾时删除草稿并广播重置事件，通知前端清掉残缺草稿。
func (r *Runner) resetStream(replyID uuid.UUID) {
	if r.redisClient == nil {
		return
	}
	eventBytes, err := json.Marshal(StreamEvent{
		UserID:  r.userID,
		Type:    StreamEventReset,
		ReplyID: replyID,
	})
	if err != nil {
		return
	}
	resetCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pipe := r.redisClient.Pipeline()
	pipe.Del(resetCtx, streamDraftKey(r.userID))
	pipe.Publish(resetCtx, ChatStreamChannel, eventBytes)
	if _, err := pipe.Exec(resetCtx); err != nil {
		slog.Warn("reset chat stream failed", "user_id", r.userID, "reply_id", replyID, "error", err)
	}
}

// thoughtHeadingExtractor 逐行扫描流式思考文本，仅提取独占一行的 Markdown 加粗短标题（**...**）并回调更新前端状态条。
type thoughtHeadingExtractor struct {
	line      strings.Builder
	lastTitle string
	onTitle   func(string)
}

// newThoughtHeadingExtractor 创建单次请求期使用的思考标题提取器。
func newThoughtHeadingExtractor(onTitle func(string)) *thoughtHeadingExtractor {
	return &thoughtHeadingExtractor{onTitle: onTitle}
}

// push 接收单个思考分片，每遇到换行即检查刚结束的一行是否为合法阶段标题。
func (e *thoughtHeadingExtractor) push(delta string) {
	if e == nil || e.onTitle == nil || delta == "" {
		return
	}
	for len(delta) > 0 {
		newline := strings.IndexByte(delta, '\n')
		if newline < 0 {
			e.line.WriteString(delta)
			return
		}
		e.line.WriteString(delta[:newline])
		e.inspectLine()
		e.line.Reset()
		delta = delta[newline+1:]
	}
}

// flush 在思考流结束时检查尾部未带换行的残余行，并清空上次标题记录以便多消息间隙再次思考时可重新展示同名标题。
func (e *thoughtHeadingExtractor) flush() {
	if e == nil || e.onTitle == nil {
		return
	}
	if e.line.Len() > 0 {
		e.inspectLine()
		e.line.Reset()
	}
	e.lastTitle = ""
}

// inspectLine 判断缓冲行是否严格形如独占一行的 **短标题**，命中新标题时去重回调。
func (e *thoughtHeadingExtractor) inspectLine() {
	title, ok := parseThoughtHeading(e.line.String())
	if !ok || title == e.lastTitle {
		return
	}
	e.lastTitle = title
	e.onTitle(title)
}

// parseThoughtHeading 严格匹配整行被单组 ** 包裹的短标题，拒绝行内多处加粗的普通散文与过长段落。
func parseThoughtHeading(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) <= 4 || !strings.HasPrefix(trimmed, "**") || !strings.HasSuffix(trimmed, "**") {
		return "", false
	}
	inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	if inner == "" || strings.Contains(inner, "**") {
		return "", false
	}
	runes := utf8.RuneCountInString(inner)
	if runes < minThoughtHeadingRunes || runes > maxThoughtHeadingRunes {
		return "", false
	}
	return inner, true
}
