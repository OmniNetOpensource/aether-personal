// 本文件处理 OpenUI 和独立抽屉共用的交互请求，在消息锁内校验并提交回答或取消事件，再唤醒 Main。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// pendingFormRequest 随首屏和推送下发，只有关联的助手消息才能展示可提交的交互。
type pendingFormRequest struct {
	ID          uuid.UUID     `json:"id"`
	MessageID   *uuid.UUID    `json:"message_id,omitempty"`
	Component   string        `json:"component"`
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
		MessageID:   pending.MessageID,
		Component:   pending.Component,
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
			"component":  resolved.Component,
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
			"user_text": forms.FormatUserSummary(resolved.Component, resolved.Title, resolved.SubmitLabel, fields, cleaned),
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
			"component":  resolved.Component,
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
