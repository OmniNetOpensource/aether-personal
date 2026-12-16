// 本文件实现流式思考标题提取与 WebSocket 兼容的流式协议类型；当前方案在决策审稿通过后才一次性落库展示正文，不向前端推送正文草稿增量。

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	// ChatStreamChannel 是跨实例流式文本增量与草稿重置的 Redis 广播频道（保留供 WebSocket 订阅兼容）。
	ChatStreamChannel = "chat:stream"
	// StreamEventDelta 表示一条新增的流式可见文本分片。
	StreamEventDelta = "stream_delta"
	// StreamEventReset 表示当前正在生成的流式草稿已被放弃，前端应立即清空草稿。
	StreamEventReset = "stream_reset"

	minThoughtHeadingRunes = 2
	maxThoughtHeadingRunes = 90
)

// StreamEvent 是通过 Redis Pub/Sub 在多实例之间传递的流式广播帧，仅承载对用户可见的正文增量或重置信号。
type StreamEvent struct {
	UserID  uuid.UUID `json:"user_id"`
	Type    string    `json:"type"`
	ReplyID uuid.UUID `json:"reply_id"`
	Seq     int       `json:"seq,omitempty"`
	Delta   string    `json:"delta,omitempty"`
}

// StreamDraft 缓存在 Redis 中的当前活跃流式草稿快照，用于浏览器断线重连或刷新页面时立即接续展示。
type StreamDraft struct {
	ReplyID uuid.UUID `json:"reply_id"`
	Seq     int       `json:"seq"`
	Text    string    `json:"text"`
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
	if draft.ReplyID == uuid.Nil || draft.Text == "" {
		return nil, nil
	}
	return &draft, nil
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

// flush 在思考流结束时检查尾部未带换行的残余行，避免单行标题被漏掉。
func (e *thoughtHeadingExtractor) flush() {
	if e == nil || e.onTitle == nil || e.line.Len() == 0 {
		return
	}
	e.inspectLine()
	e.line.Reset()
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
