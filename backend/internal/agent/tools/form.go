// 本文件提供通用表单抽屉业务实现（供 POST /api/agent/v1/forms/request 复用）：校验表单定义、落库 pending 表单并通知前端弹出。

package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ExecuteRequestForm 供后端 Agent HTTP 接口执行通用表单抽屉创建、参数校验与推送通知逻辑。
func ExecuteRequestForm(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	var input forms.Definition
	if err := decodeArguments(json.RawMessage(arguments), &input); err != nil {
		return "Error: " + err.Error(), nil
	}
	params, err := input.Prepare("Form", userID, nil)
	if err != nil {
		return "Error: " + err.Error(), nil
	}

	// 独立抽屉和消息内交互共用账号级待填请求，写入后再通知前端。
	var created database.InsertFormRequestRow
	err = pgx.BeginFunc(ctx, deps.DatabasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := txQueries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		var err error
		created, err = forms.Register(ctx, txQueries, params)
		return err
	})
	if err != nil {
		return "", err
	}
	if deps.NotifyChat != nil {
		deps.NotifyChat(ctx, userID)
	}
	if deps.NotifyPush != nil {
		deps.NotifyPush(userID, push.Payload{
			Title:   "aether",
			Body:    fmt.Sprintf("需要你填写「%s」", created.Title),
			URL:     "/",
			Tag:     "aether-form",
			Urgency: "high",
		})
	}
	encoded, err := json.Marshal(map[string]any{
		"status":      "pending",
		"request_id":  created.ID.String(),
		"title":       created.Title,
		"field_count": len(input.Fields),
		"next_step":   "Briefly tell the user to fill out the form drawer above the input box, then stop calling tools and wait for a form_event message.",
	})
	return string(encoded), err
}
