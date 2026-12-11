// 本文件实现 search_message 工具：在当前用户已压缩归档的可见对话中按关键词或时间范围搜索，范围与水位线在服务端固定，模型参数不能越界。

package tools

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchMessageTool 登记 search_message：只读搜索走连接池在事务外执行，回执单独提交。
var searchMessageTool = Tool{
	Name:       "search_message",
	StatusText: "正在翻看历史消息",
	Definition: functionDefinition(
		"search_message",
		"Search or browse this user's archived visible conversation history (messages older than the latest context compaction; excludes internal tool logs and messages already in the current context). Pass keyword for a case-insensitive literal match, or omit keyword to browse archived messages by time (most recent first). Supports optional speaker (who) and RFC3339 time bounds (since/until). Returns message IDs, speakers, timestamps and excerpts; use read_message (with optional before/after) before relying on details. If a keyword finds nothing, retry with a shorter or more specific keyword, or browse by time range.",
		toolParams{
			Properties: map[string]toolParam{
				"keyword": {
					Type:        "string",
					Description: "Optional exact word or phrase to match literally (case-insensitive). Omit to browse archived messages chronologically.",
				},
				"who": {
					Type:        "string",
					Enum:        []string{"any", "user", "main"},
					Default:     "any",
					Description: "Filter by speaker.",
				},
				"since": {
					Type:        "string",
					Description: "Optional inclusive RFC3339 start timestamp, e.g. 2026-12-01T00:00:00+08:00.",
				},
				"until": {
					Type:        "string",
					Description: "Optional inclusive RFC3339 end timestamp.",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     20,
					Default:     10,
					Description: "Maximum results to return (default 10, capped at 20).",
				},
			},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return executeSearchMessage(ctx, deps, userID, arguments)
	},
}

// historyHit 是一条归档搜索命中对外返回的形状：以 speaker 标明用户或助手发言，附带时间与摘要片段。
type historyHit struct {
	MessageID uuid.UUID `json:"message_id"`
	Speaker   string    `json:"speaker"`
	CreatedAt time.Time `json:"created_at"`
	Excerpt   string    `json:"excerpt"`
}

// searchMessageInput 保存校验后的归档搜索参数。
type searchMessageInput struct {
	Keyword string
	Who     string
	Since   *time.Time
	Until   *time.Time
	Limit   int
}

// speakerFromRole 把可见消息的数据库角色收口为 user 或 main，统一用于历史搜索与原文读取输出。
func speakerFromRole(role string) string {
	if role == "user" {
		return "user"
	}
	return "main"
}

// escapeLikePattern 转义 LIKE 元字符并包裹通配符，使 %、_、\ 都按字面匹配且可命中 pg_trgm 索引。
func escapeLikePattern(keyword string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(keyword) + "%"
}

// parseSearchMessageInput 解析并校验 search_message 入参；返回非空 errText 时直接作为工具错误交还模型修正。
func parseSearchMessageInput(arguments string) (searchMessageInput, string) {
	var raw struct {
		Keyword string `json:"keyword"`
		Who     string `json:"who"`
		Since   string `json:"since"`
		Until   string `json:"until"`
		Limit   int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(arguments), &raw); err != nil {
		return searchMessageInput{}, "Error: arguments are not valid JSON"
	}
	input := searchMessageInput{
		Keyword: strings.TrimSpace(raw.Keyword),
		Who:     strings.TrimSpace(raw.Who),
		Limit:   raw.Limit,
	}
	if input.Who == "" {
		input.Who = "any"
	}
	if input.Who != "any" && input.Who != "user" && input.Who != "main" {
		return searchMessageInput{}, "Error: who must be one of any, user, main"
	}
	if sinceText := strings.TrimSpace(raw.Since); sinceText != "" {
		parsedTime, err := time.Parse(time.RFC3339Nano, sinceText)
		if err != nil {
			return searchMessageInput{}, "Error: since must be an RFC3339 timestamp"
		}
		input.Since = &parsedTime
	}
	if untilText := strings.TrimSpace(raw.Until); untilText != "" {
		parsedTime, err := time.Parse(time.RFC3339Nano, untilText)
		if err != nil {
			return searchMessageInput{}, "Error: until must be an RFC3339 timestamp"
		}
		input.Until = &parsedTime
	}
	if input.Since != nil && input.Until != nil && input.Since.After(*input.Until) {
		return searchMessageInput{}, "Error: since must not be later than until"
	}
	if input.Limit == 0 {
		input.Limit = 10
	}
	if input.Limit < 1 {
		return searchMessageInput{}, "Error: limit must be at least 1"
	}
	if input.Limit > 20 {
		input.Limit = 20
	}
	return input, ""
}

// executeSearchMessage 按有无关键词分别走 pg_trgm 关键词路或序号倒序浏览路，保证两路都能命中各自索引。
func executeSearchMessage(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	input, errText := parseSearchMessageInput(arguments)
	if errText != "" {
		return errText, nil
	}
	queries := database.New(deps.DatabasePool)
	hits := make([]*historyHit, 0, input.Limit)
	if input.Keyword != "" {
		rows, err := queries.SearchArchivedMessages(ctx, database.SearchArchivedMessagesParams{
			Keyword:    input.Keyword,
			UserID:     userID,
			Pattern:    escapeLikePattern(input.Keyword),
			Who:        input.Who,
			Since:      input.Since,
			Until:      input.Until,
			LimitCount: int32(input.Limit),
		})
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			hits = append(hits, &historyHit{
				MessageID: row.ID,
				Speaker:   speakerFromRole(row.Role),
				CreatedAt: row.CreatedAt,
				Excerpt:   row.Excerpt,
			})
		}
	} else {
		rows, err := queries.ListArchivedMessages(ctx, database.ListArchivedMessagesParams{
			UserID:     userID,
			Who:        input.Who,
			Since:      input.Since,
			Until:      input.Until,
			LimitCount: int32(input.Limit),
		})
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			hits = append(hits, &historyHit{
				MessageID: row.ID,
				Speaker:   speakerFromRole(row.Role),
				CreatedAt: row.CreatedAt,
				Excerpt:   row.Excerpt,
			})
		}
	}
	result := struct {
		Results []*historyHit `json:"results"`
		Note    string        `json:"note,omitempty"`
	}{Results: hits}
	if len(hits) == 0 {
		result.Note = "no matching messages in the archived history"
	}
	encoded, err := json.Marshal(result)
	return string(encoded), err
}
