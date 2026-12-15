// 本文件提供输入框上方通用表单抽屉的 HTTP 接口：提交时在用户消息锁内校验并原子落库，生成聊天可见脱敏气泡与模型可读载荷并唤醒 Main；取消时写入不可见事件通知 Main 停止等待。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// pendingFormRequest 描述当前用户唯一的待填通用表单请求，随首屏消息与 WebSocket 推送同步到前端抽屉。
type pendingFormRequest struct {
	ID          uuid.UUID     `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	SubmitLabel string        `json:"submit_label,omitempty"`
	Fields      []forms.Field `json:"fields"`
	CreatedAt   time.Time     `json:"created_at"`
}

// errFormRequestConflict 表示表单请求已被提交、取消或取代，向前端返回 409 以便静默收起抽屉。
var errFormRequestConflict = errors.New("form request is no longer pending")

// formValidationError 携带字段校验失败的面向用户错误文案，触发事务回滚并保持表单为 pending 以允许重试。
type formValidationError struct {
	message string
}

func (e formValidationError) Error() string {
	return e.message
}

// loadPendingFormRequest 点查当前用户唯一的 pending 通用表单请求；无待处理请求时返回 nil。
func (s *server) loadPendingFormRequest(ctx context.Context, userID uuid.UUID) (*pendingFormRequest, error) {
	pending, err := s.queries.GetPendingFormRequest(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fields []forms.Field
	if err := json.Unmarshal(pending.Fields, &fields); err != nil {
		return nil, err
	}
	return &pendingFormRequest{
		ID:          pending.ID,
		Title:       pending.Title,
		Description: pending.Description,
		SubmitLabel: pending.SubmitLabel,
		Fields:      fields,
		CreatedAt:   pending.CreatedAt,
	}, nil
}

// submitFormRequest 处理 POST /api/form-requests/{id}/submit：校验字段值并原子推进终态，写入脱敏可见消息并唤醒 Main，同时立即返回新气泡供前端展示。
func (s *server) submitFormRequest(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	requestID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "表单请求标识无效", http.StatusBadRequest)
		return
	}
	var input struct {
		Values   map[string]any `json:"values"`
		Timezone string         `json:"timezone,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	if input.Values == nil {
		input.Values = map[string]any{}
	}
	timezone := normalizeTimezone(input.Timezone)

	ctx := r.Context()
	var saved database.InsertVisibleFormMessageRow
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		resolved, err := queries.ResolveFormRequest(ctx, database.ResolveFormRequestParams{
			ID:     requestID,
			UserID: userID,
			Status: "submitted",
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errFormRequestConflict
		}
		if err != nil {
			return err
		}

		var fields []forms.Field
		if err := json.Unmarshal(resolved.Fields, &fields); err != nil {
			return err
		}
		cleaned, secretFields, err := forms.ValidateSubmission(fields, input.Values)
		if err != nil {
			return formValidationError{message: err.Error()}
		}

		eventMap := map[string]any{
			"status":     "submitted",
			"request_id": resolved.ID.String(),
			"title":      resolved.Title,
			"values":     cleaned,
		}
		if len(secretFields) > 0 {
			eventMap["secret_fields"] = secretFields
		}
		eventPayload, err := json.Marshal(eventMap)
		if err != nil {
			return err
		}

		// content 携带真实表单值供模型使用，user_text 仅存保密字段脱敏后的精简摘要供聊天流、搜索与公开分享使用。
		messageMap := map[string]any{
			"role":      "user",
			"name":      agent.FormEventMessageName,
			"content":   agent.FormSubmittedPrompt + "\n" + string(eventPayload),
			"user_text": forms.FormatUserSummary(resolved.Title, fields, cleaned),
		}
		if timezone != "" {
			messageMap["timezone"] = timezone
		}
		messageContent, err := json.Marshal(messageMap)
		if err != nil {
			return err
		}

		saved, err = queries.InsertVisibleFormMessage(ctx, database.InsertVisibleFormMessageParams{
			UserID:  userID,
			Content: messageContent,
		})
		return err
	})
	if errors.Is(err, errFormRequestConflict) {
		http.Error(w, "该表单请求已处理", http.StatusConflict)
		return
	}
	var validationErr formValidationError
	if errors.As(err, &validationErr) {
		http.Error(w, validationErr.message, http.StatusBadRequest)
		return
	}
	if err != nil {
		internalError(w, r, "submit form request", err)
		return
	}

	s.wakeAndNotifyAfterFormChange(ctx, userID)
	rendered := chatMessagesWithPreviews([]database.ListChatRowsAfterRow{database.ListChatRowsAfterRow(saved)})
	writeAdminJSON(w, createMessageResponse{
		Message:      rendered[0],
		ChangeCursor: saved.ChangeCursor,
	})
}

// cancelFormRequest 处理 POST /api/form-requests/{id}/cancel：取消待填表单并写入不可见事件通知 Main 停止等待。
func (s *server) cancelFormRequest(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	requestID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "表单请求标识无效", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		resolved, err := queries.ResolveFormRequest(ctx, database.ResolveFormRequestParams{
			ID:     requestID,
			UserID: userID,
			Status: "cancelled",
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errFormRequestConflict
		}
		if err != nil {
			return err
		}
		eventPayload, err := json.Marshal(map[string]string{
			"status":     "cancelled",
			"request_id": resolved.ID.String(),
			"title":      resolved.Title,
		})
		if err != nil {
			return err
		}
		messageContent, err := json.Marshal(map[string]string{
			"role":    "user",
			"name":    agent.FormEventMessageName,
			"content": agent.FormCancelledPrompt + "\n" + string(eventPayload),
		})
		if err != nil {
			return err
		}
		_, err = queries.InsertTriggerMessage(ctx, database.InsertTriggerMessageParams{
			UserID:  userID,
			Content: messageContent,
		})
		return err
	})
	if errors.Is(err, errFormRequestConflict) {
		http.Error(w, "该表单请求已处理", http.StatusConflict)
		return
	}
	if err != nil {
		internalError(w, r, "cancel form request", err)
		return
	}

	s.wakeAndNotifyAfterFormChange(ctx, userID)
	w.WriteHeader(http.StatusNoContent)
}

// wakeAndNotifyAfterFormChange 在表单状态变更提交后唤醒 Main 并向该用户所有在线端广播关闭抽屉与同步气泡。
func (s *server) wakeAndNotifyAfterFormChange(ctx context.Context, userID uuid.UUID) {
	s.agents.Wake(ctx, userID)
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := agent.NotifyChat(notifyCtx, s.redisClient, userID); err != nil {
		slog.Error("publish form change chat notify failed", "user_id", userID, "error", err)
	}
}

// executeAgentFormRequest 执行 POST /api/agent/v1/forms/request 的通用表单抽屉创建、参数校验与推送通知逻辑。
func (s *server) executeAgentFormRequest(ctx context.Context, userID uuid.UUID, rawBody []byte) (string, error) {
	var input struct {
		Title       string        `json:"title"`
		Description string        `json:"description"`
		SubmitLabel string        `json:"submit_label"`
		Fields      []forms.Field `json:"fields"`
	}
	if err := decodeAgentObject(rawBody, &input); err != nil {
		return "Error: " + err.Error(), nil
	}

	title := strings.TrimSpace(input.Title)
	if title == "" || utf8.RuneCountInString(title) > forms.MaxTitleRunes {
		return fmt.Sprintf("Error: title is required and must be at most %d characters", forms.MaxTitleRunes), nil
	}
	description := strings.TrimSpace(input.Description)
	if utf8.RuneCountInString(description) > forms.MaxDescriptionRunes {
		return fmt.Sprintf("Error: description must be at most %d characters", forms.MaxDescriptionRunes), nil
	}
	submitLabel := strings.TrimSpace(input.SubmitLabel)
	if utf8.RuneCountInString(submitLabel) > forms.MaxSubmitLabelRunes {
		return fmt.Sprintf("Error: submit_label must be at most %d characters", forms.MaxSubmitLabelRunes), nil
	}

	fields, err := forms.NormalizeAndValidate(input.Fields)
	if err != nil {
		return "Error: " + err.Error(), nil
	}
	encodedFields, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}

	var created database.InsertFormRequestRow
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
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
	if err := agent.NotifyChat(ctx, s.redisClient, userID); err != nil {
		slog.Warn("notify chat after agent form request failed", "user_id", userID, "error", err)
	}
	if s.push != nil {
		s.push.SendAsync(userID, push.Payload{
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
