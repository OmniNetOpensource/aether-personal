// 本文件提供通用表单抽屉业务实现（供 POST /api/agent/v1/forms/request 复用）：校验表单定义、落库 pending 表单并通知前端弹出。

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ExecuteRequestForm 供后端 Agent HTTP 接口执行通用表单抽屉创建、参数校验与推送通知逻辑。
func ExecuteRequestForm(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	var input struct {
		Title       string        `json:"title"`
		Description string        `json:"description"`
		SubmitLabel string        `json:"submit_label"`
		Fields      []forms.Field `json:"fields"`
	}
	if err := decodeArguments(json.RawMessage(arguments), &input); err != nil {
		return "Error: " + err.Error(), nil
	}
	return createFormRequestForAgent(ctx, deps, userID, input.Title, input.Description, input.SubmitLabel, input.Fields)
}

// createFormRequestForAgent 在用户消息锁内写入新的 pending 表单取代旧表单，提交后再推送聊天刷新与高优先级系统通知。
func createFormRequestForAgent(ctx context.Context, deps Dependencies, userID uuid.UUID, rawTitle, rawDescription, rawSubmitLabel string, rawFields []forms.Field) (string, error) {
	title := strings.TrimSpace(rawTitle)
	if title == "" || utf8.RuneCountInString(title) > forms.MaxTitleRunes {
		return fmt.Sprintf("Error: title is required and must be at most %d characters", forms.MaxTitleRunes), nil
	}
	description := strings.TrimSpace(rawDescription)
	if utf8.RuneCountInString(description) > forms.MaxDescriptionRunes {
		return fmt.Sprintf("Error: description must be at most %d characters", forms.MaxDescriptionRunes), nil
	}
	submitLabel := strings.TrimSpace(rawSubmitLabel)
	if utf8.RuneCountInString(submitLabel) > forms.MaxSubmitLabelRunes {
		return fmt.Sprintf("Error: submit_label must be at most %d characters", forms.MaxSubmitLabelRunes), nil
	}

	fields, err := forms.NormalizeAndValidate(rawFields)
	if err != nil {
		return "Error: " + err.Error(), nil
	}
	encodedFields, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}

	var created database.InsertFormRequestRow
	err = pgx.BeginFunc(ctx, deps.DatabasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := txQueries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		if err := txQueries.SupersedePendingFormRequests(ctx, userID); err != nil {
			return err
		}
		var err error
		created, err = txQueries.InsertFormRequest(ctx, database.InsertFormRequestParams{
			UserID:      userID,
			Title:       title,
			Description: description,
			SubmitLabel: submitLabel,
			Fields:      encodedFields,
		})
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
		"field_count": len(fields),
		"next_step":   "Briefly tell the user to fill out the form drawer above the input box, then stop calling tools and wait for a form_event message.",
	})
	return string(encoded), err
}
