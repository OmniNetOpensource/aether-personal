// 本文件让 Agent 在工具回执事务中维护用户的持久清单，历史卡片按 ID 引用。

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 限制单卡长度，使运行时注入的快照和移动端卡片保持可读。
const maxChecklistItems = 30
const maxChecklistText = 160

// checklistTool 通过 tool_search 按需加载，写操作与工具回执一起提交。
var checklistTool = Tool{
	Name:       "checklist",
	StatusText: "正在整理清单",
	Definition: functionDefinition("checklist",
		"Manage persistent interactive checklists. create requires title and items (strings). list returns 20 recent summaries, pass the last version as before_version for older lists. get requires id. add appends items to id. update requires id, item_id and content and/or checked. remove deletes one item by id and item_id. Use get for current state before editing. Mark done only on explicit user confirmation or work you actually completed. Undo only when requested. Reuse the returned id in OpenUI Checklist.",
		toolParams{
			Properties: map[string]toolParam{
				"action":         {Type: "string", Enum: []string{"create", "list", "get", "add", "update", "remove"}},
				"id":             {Type: "string"},
				"item_id":        {Type: "string"},
				"title":          {Type: "string", MaxLength: maxChecklistText},
				"items":          {Type: "array", MinItems: 1, MaxItems: maxChecklistItems, Items: &toolParam{Type: "string", MaxLength: maxChecklistText}},
				"content":        {Type: "string", MaxLength: maxChecklistText},
				"checked":        {Type: "boolean"},
				"before_version": {Type: "integer", Minimum: 1},
			},
			Required: []string{"action"},
		},
	),
	Execute: executeChecklist,
}

// 可选字段使用指针，区分未提供与明确取消完成。
type checklistInput struct {
	Action        string    `json:"action"`
	ID            uuid.UUID `json:"id"`
	ItemID        uuid.UUID `json:"item_id"`
	Title         string    `json:"title"`
	Items         []string  `json:"items"`
	Content       *string   `json:"content"`
	Checked       *bool     `json:"checked"`
	BeforeVersion int64     `json:"before_version"`
}

// validChecklistText 对标题、追加项与修改后的条目应用相同限制。
func validChecklistText(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= maxChecklistText
}

// executeChecklist 在任何写入前完成参数检查，业务错误作为工具回执返回。
func executeChecklist(ctx context.Context, _ Dependencies, q *database.Queries, userID uuid.UUID, arguments string) (string, error) {
	var in checklistInput
	if json.Unmarshal([]byte(arguments), &in) != nil {
		return "Error: invalid checklist arguments or UUID", nil
	}
	const missing = "Error: checklist or item not found"
	key := database.GetChecklistParams{UserID: userID, ID: in.ID}
	switch in.Action {
	case "list":
		if in.BeforeVersion == 0 {
			in.BeforeVersion = math.MaxInt64
		}
		rows, err := q.ListChecklists(ctx, database.ListChecklistsParams{UserID: userID, BeforeVersion: in.BeforeVersion})
		if err != nil {
			return "", err
		}
		return "[" + string(bytes.Join(rows, []byte(","))) + "]", nil
	case "create", "add":
		if len(in.Items) == 0 || len(in.Items) > maxChecklistItems {
			return "Error: supply 1–30 items", nil
		}
		for _, item := range in.Items {
			if !validChecklistText(item) {
				return "Error: each item needs 1–160 characters", nil
			}
		}
		if in.Action == "create" {
			if !validChecklistText(in.Title) {
				return "Error: title needs 1–160 characters", nil
			}
			id, err := q.CreateChecklist(ctx, database.CreateChecklistParams{UserID: userID, Title: in.Title})
			if err != nil {
				return "", err
			}
			key.ID = id
		} else {
			size, err := q.ChecklistSize(ctx, database.ChecklistSizeParams{UserID: userID, ID: in.ID})
			if errors.Is(err, pgx.ErrNoRows) {
				return missing, nil
			}
			if err != nil {
				return "", err
			}
			if size+int64(len(in.Items)) > maxChecklistItems {
				return "Error: at most 30 items per checklist", nil
			}
		}
		if err := q.AddChecklistItems(ctx, database.AddChecklistItemsParams{ChecklistID: key.ID, Contents: in.Items}); err != nil {
			return "", err
		}
	case "update", "remove":
		var count int64
		var err error
		if in.Action == "update" {
			if (in.Content == nil && in.Checked == nil) || (in.Content != nil && !validChecklistText(*in.Content)) {
				return "Error: supply checked or content (1–160 characters)", nil
			}
			count, err = q.UpdateChecklistItem(ctx, database.UpdateChecklistItemParams{UserID: userID, ChecklistID: in.ID, ID: in.ItemID, Content: in.Content, Checked: in.Checked})
		} else {
			count, err = q.RemoveChecklistItem(ctx, database.RemoveChecklistItemParams{UserID: userID, ChecklistID: in.ID, ID: in.ItemID})
		}
		if err != nil {
			return "", err
		}
		if count == 0 {
			return missing, nil
		}
	case "get":
	// 读取与写入共用下方的快照查询。
	default:
		return "Error: unknown checklist action", nil
	}
	// 创建时已有初始版本，后续编辑才推进版本。
	if in.Action != "get" && in.Action != "create" {
		if err := q.AdvanceChecklist(ctx, database.AdvanceChecklistParams{ID: in.ID}); err != nil {
			return "", err
		}
	}
	snapshot, err := q.GetChecklist(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing, nil
	}
	return string(snapshot), err
}
