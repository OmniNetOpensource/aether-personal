// 本文件提供通用表单抽屉延迟工具（request_form）：让 Main 按需在用户输入框上方弹出任意结构的表单（含手机验证码与保密字段），提交后由前端回传结果并唤醒继续执行。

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

// requestFormTool 让 Main 在聊天输入框上方弹出任意通用表单抽屉（如手机验证码、多字段补充或选项确认）。
// OutsideTransaction 确保 pending 表单事务提交后再广播聊天推送，避免前端读到未提交状态。
var requestFormTool = Tool{
	Name:       "request_form",
	StatusText: "正在等待填写表单",
	Definition: functionDefinition(
		"request_form",
		"Open a structured form drawer right above the user's chat input so the user can fill in an SMS/email verification code (OTP), confirmation options, or any multi-field form. After calling this tool, briefly tell the user what to fill in and stop calling tools until a form_event arrives (either submitted values or cancellation). For permanent website login passwords that must never enter model context, use the credentials tool instead. For sensitive one-time or confidential fields in this form (e.g. OTP, PIN, passcode, token), set secret=true (or type='password'): the input is masked with a reveal toggle and the chat history bubble displays '••••••' while still delivering the value to you so you can complete the task—never repeat secret values in chat replies or memory.",
		toolParams{
			Properties: map[string]toolParam{
				"title": {
					Type:        "string",
					MaxLength:   80,
					Description: "Short drawer header shown to the user (e.g. '填写手机验证码', '确认出行信息').",
				},
				"description": {
					Type:        "string",
					MaxLength:   300,
					Description: "Optional brief context shown above the fields (e.g. phone tail number, expiry, or why the info is needed).",
				},
				"submit_label": {
					Type:        "string",
					MaxLength:   24,
					Description: "Optional submit button label (defaults to '提交', e.g. '验证并继续').",
				},
				"fields": {
					Type:        "array",
					MinItems:    1,
					MaxItems:    20,
					Description: "Ordered list of form fields to render.",
					Items: &toolParam{
						Type:                 "object",
						AdditionalProperties: false,
						Properties: map[string]toolParam{
							"name": {
								Type:        "string",
								MaxLength:   64,
								Description: "Unique field key (ASCII letters, digits, '_' or '-').",
							},
							"label": {
								Type:        "string",
								MaxLength:   60,
								Description: "Human-readable label shown to the user.",
							},
							"type": {
								Type:        "string",
								Enum:        []string{"text", "otp", "password", "textarea", "number", "select", "multiselect", "checkbox", "date"},
								Description: "Input control type. Use 'otp' for SMS/email verification codes (enables mobile one-time-code autofill and numeric keypad). Use 'password' for masked confidential inputs.",
							},
							"required": {
								Type:        "boolean",
								Description: "Whether the user must fill/check this field before submitting (default false).",
							},
							"secret": {
								Type:        "boolean",
								Description: "Mark this field confidential: masks the input (with reveal toggle) and replaces its value with '••••••' in the user chat bubble and search history. Always true for type='password'. Supported on text, otp, password, textarea, and number.",
							},
							"placeholder": {
								Type:        "string",
								MaxLength:   120,
								Description: "Optional input placeholder.",
							},
							"description": {
								Type:        "string",
								MaxLength:   160,
								Description: "Optional helper text shown below the field.",
							},
							"options": {
								Type:        "array",
								MinItems:    2,
								MaxItems:    30,
								Items:       &toolParam{Type: "string", MaxLength: 80},
								Description: "Required for type='select' and type='multiselect'.",
							},
							"default_value": {
								Description: "Optional initial value (forbidden when secret=true). Boolean for checkbox, string array for multiselect, string or number otherwise.",
							},
						},
						Required: []string{"name", "label", "type"},
					},
				},
			},
			Required: []string{"title", "fields"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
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
	},
}

// ExecuteRequestForm 供后端 Agent HTTP 接口复用通用表单抽屉创建、参数校验与推送通知逻辑。
func ExecuteRequestForm(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	return requestFormTool.Execute(ctx, deps, nil, userID, arguments)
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
