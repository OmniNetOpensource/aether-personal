// 本文件实现 read_message 工具：按 ID 读回当前用户一条已归档可见对话的原文，并支持一次展开前后相邻对话上下文。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// readMessageTotalRuneBudget 限制单次 read_message 返回的总字符数，避免展开长对话时占满上下文。
	readMessageTotalRuneBudget = 32000
	// readMessageNeighborRuneCap 限制单条邻近消息的字符上限，防止一条超长回复挤光其余邻近上下文。
	readMessageNeighborRuneCap = 4000
	// readMessageMaxContextCount 限制单侧最多展开的邻近消息条数。
	readMessageMaxContextCount = 10
)

// readMessageTool 登记 read_message：纯只读查库走连接池在事务外执行，支持同轮并发读取。
var readMessageTool = Tool{
	Name:       "read_message",
	StatusText: "正在翻看历史消息",
	Definition: functionDefinition(
		"read_message",
		"Read the full text of one archived message returned by search_message, with its speaker and timestamp. Optionally pass before and/or after (0-10) to include immediately surrounding archived messages in chronological order.",
		toolParams{
			Properties: map[string]toolParam{
				"message_id": {
					Type:        "string",
					Description: "A message UUID returned by search_message.",
				},
				"before": {
					Type:        "integer",
					Minimum:     0,
					Maximum:     10,
					Default:     0,
					Description: "Optional number of immediately preceding archived messages to include.",
				},
				"after": {
					Type:        "integer",
					Minimum:     0,
					Maximum:     10,
					Default:     0,
					Description: "Optional number of immediately following archived messages to include.",
				},
			},
			Required: []string{"message_id"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return executeReadMessage(ctx, deps, userID, arguments)
	},
}

// readMessageInput 保存校验后的 read_message 参数。
type readMessageInput struct {
	MessageID uuid.UUID
	Before    int
	After     int
}

// archivedMessageItem 是 read_message 返回的单条消息记录（锚点与邻近消息共用）。
type archivedMessageItem struct {
	MessageID uuid.UUID `json:"message_id"`
	Speaker   string    `json:"speaker"`
	CreatedAt time.Time `json:"created_at"`
	Text      string    `json:"text"`
	Truncated bool      `json:"truncated,omitempty"`
}

// readMessageResult 是 read_message 对外输出的 JSON 结构；未展开邻近消息时只返回 message 字段。
type readMessageResult struct {
	Before  []archivedMessageItem `json:"before,omitempty"`
	Message archivedMessageItem   `json:"message"`
	After   []archivedMessageItem `json:"after,omitempty"`
}

// rawArchivedMessage 是工具组装预算前的中间表示，统一承载锚点与邻近查询行。
type rawArchivedMessage struct {
	ID        uuid.UUID
	Role      string
	CreatedAt time.Time
	Body      string
}

// parseReadMessageInput 解析并校验 read_message 入参；返回非空 errText 时直接作为工具错误交还模型修正。
func parseReadMessageInput(arguments string) (readMessageInput, string) {
	var raw struct {
		MessageID string `json:"message_id"`
		Before    int    `json:"before"`
		After     int    `json:"after"`
	}
	if err := json.Unmarshal([]byte(arguments), &raw); err != nil {
		return readMessageInput{}, "Error: arguments are not valid JSON"
	}
	messageID, err := uuid.Parse(raw.MessageID)
	if err != nil {
		return readMessageInput{}, "Error: message_id must be a message UUID returned by search_message"
	}
	if raw.Before < 0 || raw.Before > readMessageMaxContextCount {
		return readMessageInput{}, "Error: before must be between 0 and 10"
	}
	if raw.After < 0 || raw.After > readMessageMaxContextCount {
		return readMessageInput{}, "Error: after must be between 0 and 10"
	}
	return readMessageInput{MessageID: messageID, Before: raw.Before, After: raw.After}, ""
}

// truncateRunes 按字符预算截断文本并返回剩余可用预算；发生截断时返回 true。
func truncateRunes(text string, limit int) (string, int, bool) {
	runes := []rune(text)
	if len(runes) <= limit {
		return text, len(runes), false
	}
	return string(runes[:limit]), limit, true
}

// buildReadMessageResult 优先保障锚点原文完整，再按剩余总预算与单条上限拼装前后邻近消息。
func buildReadMessageResult(anchor rawArchivedMessage, beforeRows, afterRows []rawArchivedMessage) readMessageResult {
	remaining := readMessageTotalRuneBudget
	anchorText, used, anchorTruncated := truncateRunes(anchor.Body, remaining)
	remaining -= used
	result := readMessageResult{
		Message: archivedMessageItem{
			MessageID: anchor.ID,
			Speaker:   speakerFromRole(anchor.Role),
			CreatedAt: anchor.CreatedAt,
			Text:      anchorText,
			Truncated: anchorTruncated,
		},
	}
	appendNeighbors := func(rows []rawArchivedMessage) []archivedMessageItem {
		if len(rows) == 0 {
			return nil
		}
		items := make([]archivedMessageItem, 0, len(rows))
		for _, row := range rows {
			capRunes := min(readMessageNeighborRuneCap, remaining)
			text, used, truncated := truncateRunes(row.Body, capRunes)
			remaining -= used
			items = append(items, archivedMessageItem{
				MessageID: row.ID,
				Speaker:   speakerFromRole(row.Role),
				CreatedAt: row.CreatedAt,
				Text:      text,
				Truncated: truncated,
			})
		}
		return items
	}
	result.Before = appendNeighbors(beforeRows)
	result.After = appendNeighbors(afterRows)
	return result
}

// executeReadMessage 读回归档锚点原文及可选邻近对话；不属于当前用户或不在归档区的 ID 统一报不存在，不泄露归属。
func executeReadMessage(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	input, errText := parseReadMessageInput(arguments)
	if errText != "" {
		return errText, nil
	}
	queries := database.New(deps.DatabasePool)
	anchor, err := queries.GetArchivedMessage(ctx, database.GetArchivedMessageParams{
		UserID:    userID,
		MessageID: input.MessageID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "Error: message not found in your archived history", nil
	}
	if err != nil {
		return "", err
	}
	var beforeRows []rawArchivedMessage
	if input.Before > 0 {
		rows, err := queries.ListArchivedContextBefore(ctx, database.ListArchivedContextBeforeParams{
			UserID:         userID,
			AnchorSequence: anchor.Sequence,
			LimitCount:     int32(input.Before),
		})
		if err != nil {
			return "", err
		}
		slices.Reverse(rows)
		beforeRows = make([]rawArchivedMessage, 0, len(rows))
		for _, row := range rows {
			beforeRows = append(beforeRows, rawArchivedMessage{ID: row.ID, Role: row.Role, CreatedAt: row.CreatedAt, Body: row.Body})
		}
	}
	var afterRows []rawArchivedMessage
	if input.After > 0 {
		rows, err := queries.ListArchivedContextAfter(ctx, database.ListArchivedContextAfterParams{
			UserID:         userID,
			AnchorSequence: anchor.Sequence,
			LimitCount:     int32(input.After),
		})
		if err != nil {
			return "", err
		}
		afterRows = make([]rawArchivedMessage, 0, len(rows))
		for _, row := range rows {
			afterRows = append(afterRows, rawArchivedMessage{ID: row.ID, Role: row.Role, CreatedAt: row.CreatedAt, Body: row.Body})
		}
	}
	result := buildReadMessageResult(
		rawArchivedMessage{ID: anchor.ID, Role: anchor.Role, CreatedAt: anchor.CreatedAt, Body: anchor.Body},
		beforeRows,
		afterRows,
	)
	encoded, err := json.Marshal(result)
	return string(encoded), err
}
