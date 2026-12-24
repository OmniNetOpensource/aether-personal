// 本文件处理消息和抽屉里的表单。暂存只更新待填记录，提交或取消才生成消息并唤醒 Main。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// pendingFormRequest 随首屏和推送下发，只有关联的助手消息才能展示可提交的交互。
type pendingFormRequest struct {
	ID          uuid.UUID       `json:"id"`
	MessageID   *uuid.UUID      `json:"message_id,omitempty"`
	Component   string          `json:"component"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	SubmitLabel string          `json:"submit_label,omitempty"`
	Fields      []forms.Field   `json:"fields"`
	Draft       json.RawMessage `json:"draft,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// formInput 用字段名关联普通答案与附件。请求标识只取自路由，当前分组只用于暂存。
type formInput struct {
	RequestID    uuid.UUID              `json:"-"`
	Values       map[string]any         `json:"values"`
	Attachments  map[string]messagePart `json:"attachments,omitempty"`
	CurrentGroup string                 `json:"current_group,omitempty"`
	Timezone     string                 `json:"timezone,omitempty"`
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

// loadPendingFormRequest 点查当前账号唯一的待填请求。只有首屏读取需要附带最后一次手动暂存的内容。
func (s *server) loadPendingFormRequest(ctx context.Context, userID uuid.UUID, includeDraft bool) (*pendingFormRequest, error) {
	pending, err := s.queries.GetPendingFormRequest(ctx, database.GetPendingFormRequestParams{
		UserID: userID, IncludeDraft: includeDraft,
	})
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
		Draft:       pending.Draft,
		CreatedAt:   pending.CreatedAt,
	}, nil
}

// readFormInput 暂存与提交共用请求解析和附件核验。只让已确认归属的持久引用进入字段校验。
func (s *server) readFormInput(w http.ResponseWriter, r *http.Request, userID uuid.UUID) *formInput {
	requestID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "表单请求标识无效", http.StatusBadRequest)
		return nil
	}
	input := formInput{RequestID: requestID}
	// 上限覆盖百项长表单的多行文本，附件仍只传对象引用。
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return nil
	}
	if input.Values == nil {
		input.Values = map[string]any{}
	}

	// 附件按字段名归位。复用聊天的归属、大小、文件类型与工作区检查，读对象时不持有消息锁。
	if len(input.Attachments) > 0 {
		names := make([]string, 0, len(input.Attachments))
		parts := make([]messagePart, 0, len(input.Attachments))
		for name, part := range input.Attachments {
			if part.Type != "file" && part.Type != "image" {
				http.Error(w, "表单附件类型无效", http.StatusBadRequest)
				return nil
			}
			names = append(names, name)
			parts = append(parts, part)
		}
		files, valid := normalizeMessageInput(sendMessageRequest{Parts: parts})
		if !valid || !validMessageInput(files, userID) || !s.checkMessageAttachments(r.Context(), userID, &files, false) {
			http.Error(w, "附件无效或已不可用，请重新选择。", http.StatusBadRequest)
			return nil
		}
		for i, part := range files.Parts {
			if part.Type == "image" {
				input.Values[names[i]] = forms.Attachment{Name: part.Image.Name, Source: part.Image.StorageURL}
			} else {
				input.Values[names[i]] = forms.Attachment{Name: part.File.Name, Source: part.File.StorageURL}
			}
			input.Attachments[names[i]] = part
		}
	}

	return &input
}

// saveFormDraft 只保存当前 Form 的可见普通字段。请求保持待填，不写聊天记录，也不触发推送。
func (s *server) saveFormDraft(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	input := s.readFormInput(w, r, userID)
	if input == nil {
		return
	}
	ctx := r.Context()
	pending, err := s.loadPendingFormRequest(ctx, userID, false)
	if err != nil {
		internalError(w, r, "load form for draft", err)
		return
	}
	if pending == nil || pending.ID != input.RequestID || pending.Component != "Form" {
		http.Error(w, "该表单已不可暂存", http.StatusConflict)
		return
	}
	values, _, err := forms.ValidateAnswers(pending.Fields, input.Values, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// 组标识取该组首字段名。文件保留核验后的展示元数据，以便重新打开时可直接提交。
	var group string
	for _, field := range pending.Fields {
		if field.Name == input.CurrentGroup {
			group = field.Name
		}
		if _, ok := values[field.Name].(forms.Attachment); ok {
			values[field.Name] = input.Attachments[field.Name]
		}
	}
	draft, err := json.Marshal(map[string]any{"values": values, "current_group": group})
	if err != nil {
		internalError(w, r, "encode form draft", err)
		return
	}
	updated, err := s.queries.SaveFormDraft(ctx, database.SaveFormDraftParams{
		ID: input.RequestID, UserID: userID, Draft: draft,
	})
	if err != nil {
		internalError(w, r, "save form draft", err)
		return
	}
	if updated == 0 {
		http.Error(w, "该表单请求已处理", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// submitFormRequest 校验本次提交的完整答案，在同一事务内清除草稿并写入回答。
func (s *server) submitFormRequest(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	input := s.readFormInput(w, r, userID)
	if input == nil {
		return
	}
	ctx := r.Context()
	timezone := normalizeTimezone(input.Timezone)
	var saved database.InsertVisibleFormMessageRow
	err := pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		resolved, err := queries.ResolveFormRequest(ctx, database.ResolveFormRequestParams{
			ID:     input.RequestID,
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
		cleaned, secretFields, err := forms.ValidateAnswers(fields, input.Values, false)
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
		summary := forms.FormatUserSummary(resolved.Component, resolved.Title, resolved.SubmitLabel, fields, cleaned)
		if resolved.Component == "Form" {
			if err := queries.SaveFormSummary(ctx, database.SaveFormSummaryParams{
				ID:      resolved.ID,
				UserID:  userID,
				Summary: summary,
			}); err != nil {
				return err
			}
		}
		messageMap := map[string]any{
			"role":      "user",
			"name":      agent.FormEventMessageName,
			"content":   agent.FormSubmittedPrompt + "\n" + string(eventPayload),
			"user_text": summary,
		}
		if timezone != "" {
			messageMap["timezone"] = timezone
		}
		// 聊天气泡只保留当前可见的文件，按表单顺序排列，正文始终使用脱敏摘要。
		var parts []messagePart
		for _, field := range fields {
			if _, ok := cleaned[field.Name].(forms.Attachment); ok {
				parts = append(parts, input.Attachments[field.Name])
			}
		}
		if len(parts) > 0 {
			messageMap["parts"] = append(parts, messagePart{Type: "text", Text: summary})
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

// executeAgentFormRequest 执行 POST /api/agent/v1/forms/request 的通用表单抽屉创建、参数校验与推送通知逻辑。
func (s *server) executeAgentFormRequest(ctx context.Context, userID uuid.UUID, rawBody []byte) (string, error) {
	var input forms.Definition
	if err := decodeAgentObject(rawBody, &input); err != nil {
		return "Error: " + err.Error(), nil
	}
	params, err := input.Prepare("Form", userID, nil)
	if err != nil {
		return "Error: " + err.Error(), nil
	}

	// 独立抽屉和消息内交互共用账号级待填请求，写入后再通知前端。
	var created database.InsertFormRequestRow
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := txQueries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		if err := txQueries.SupersedePendingInteractions(ctx, userID); err != nil {
			return err
		}
		var err error
		created, err = txQueries.InsertFormRequest(ctx, params)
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
		"field_count": len(input.Fields),
		"next_step":   "Briefly tell the user to fill out the form drawer above the input box, then stop calling tools and wait for a form_event message.",
	})
	return string(encoded), err
}
