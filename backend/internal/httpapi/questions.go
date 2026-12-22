// 本文件处理消息内独立问答卡片（Question/Choice/MultiChoice/QuickReply）的批量装配、校验提交与跳过：每道题独立推进状态并写回聊天流。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// messageQuestion 描述助手消息内单个独立问答卡片的持久状态、选项定义与最终回答。
type messageQuestion struct {
	ID          string        `json:"id"`
	MessageID   string        `json:"message_id,omitempty"`
	Position    int           `json:"position"`
	Component   string        `json:"component"`
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	SubmitLabel string        `json:"submit_label,omitempty"`
	Fields      []forms.Field `json:"fields,omitempty"`
	Status      string        `json:"status"`
	Answer      string        `json:"answer,omitempty"`
}

// answerQuestionRequest 是 POST /api/questions/{id}/answer 的请求体；answer 对单选/文本为 string，对多选为 []string。
type answerQuestionRequest struct {
	Answer   any    `json:"answer"`
	Timezone string `json:"timezone,omitempty"`
}

// answerQuestionResponse 返回提交后生成的新用户气泡、变更游标与更新后的问题终态。
type answerQuestionResponse struct {
	Message      chatMessage     `json:"message"`
	ChangeCursor int64           `json:"change_cursor,string"`
	Question     messageQuestion `json:"question"`
}

// skipQuestionResponse 返回跳过后的问题终态。
type skipQuestionResponse struct {
	Question messageQuestion `json:"question"`
}

var errQuestionConflict = errors.New("question is no longer active")

// chatMessagesWithQuestions 批量装配当前页助手消息的全部独立问答卡片，避免逐条查询造成 N+1。
func (s *server) chatMessagesWithQuestions(ctx context.Context, userID uuid.UUID, rows []database.ListChatRowsAfterRow) ([]chatMessage, error) {
	messages := chatMessagesWithPreviews(rows)
	assistantIDs := make([]uuid.UUID, 0, len(messages))
	for _, msg := range messages {
		if msg.Sender == "main" {
			assistantIDs = append(assistantIDs, msg.Position)
		}
	}
	if len(assistantIDs) == 0 {
		return messages, nil
	}
	questionRows, err := s.queries.ListMessageQuestionsByMessageIDs(ctx, database.ListMessageQuestionsByMessageIDsParams{
		UserID:     userID,
		MessageIds: assistantIDs,
	})
	if err != nil {
		return nil, err
	}
	if len(questionRows) == 0 {
		return messages, nil
	}
	byMessage := make(map[uuid.UUID][]messageQuestion)
	for _, row := range questionRows {
		item := messageQuestion{
			ID:          row.ID.String(),
			Position:    int(row.Position),
			Component:   row.Component,
			Title:       row.Title,
			Description: row.Description,
			SubmitLabel: row.SubmitLabel,
			Status:      row.Status,
			Answer:      row.Answer,
		}
		// 仅 active 态需要把服务端权威选项与默认值下发给前端渲染控件，终态折叠条只读标题与摘要。
		if row.Status == "active" && len(row.Fields) > 0 {
			var fields []forms.Field
			if err := json.Unmarshal(row.Fields, &fields); err != nil {
				return nil, err
			}
			item.Fields = fields
		}
		byMessage[row.MessageID] = append(byMessage[row.MessageID], item)
	}
	for i := range messages {
		if questions := byMessage[messages[i].Position]; len(questions) > 0 {
			messages[i].Questions = questions
		}
	}
	return messages, nil
}

// answerQuestion 处理 POST /api/questions/{id}/answer：按组件字段校验回答，原子推进到 answered，写入用户气泡并唤醒 Main。
func (s *server) answerQuestion(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	questionID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "问题标识无效", http.StatusBadRequest)
		return
	}
	var input answerQuestionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	timezone := normalizeTimezone(input.Timezone)
	var resolved database.AnswerMessageQuestionRow
	var saved database.InsertVisibleFormMessageRow
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		active, err := queries.GetActiveMessageQuestion(ctx, database.GetActiveMessageQuestionParams{
			ID:     questionID,
			UserID: userID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errQuestionConflict
		}
		if err != nil {
			return err
		}

		var fields []forms.Field
		if len(active.Fields) > 0 {
			if err := json.Unmarshal(active.Fields, &fields); err != nil {
				return err
			}
		}

		var cleaned map[string]any
		var summary string
		if len(fields) > 0 {
			cleaned, _, err = forms.ValidateAnswers(fields, map[string]any{"answer": input.Answer}, false)
			if err != nil {
				return formValidationError{message: err.Error()}
			}
			summary = forms.FormatUserSummary(active.Component, active.Title, active.SubmitLabel, fields, cleaned)
		} else {
			// 兼容迁移 00118 之前落库的旧 Question 记录（fields 为空数组）。
			raw, ok := input.Answer.(string)
			if !ok {
				return formValidationError{message: "请填写回答"}
			}
			answer := strings.TrimSpace(raw)
			if answer == "" {
				return formValidationError{message: "请填写回答"}
			}
			if utf8.RuneCountInString(answer) > forms.MaxShortValueRunes {
				return formValidationError{message: "回答内容过长"}
			}
			cleaned = map[string]any{"answer": answer}
			summary = answer
		}

		resolved, err = queries.AnswerMessageQuestion(ctx, database.AnswerMessageQuestionParams{
			ID:     questionID,
			UserID: userID,
			Answer: summary,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errQuestionConflict
		}
		if err != nil {
			return err
		}

		eventPayload, err := json.Marshal(map[string]any{
			"status":     "submitted",
			"component":  resolved.Component,
			"request_id": resolved.ID.String(),
			"title":      resolved.Title,
			"values":     cleaned,
		})
		if err != nil {
			return err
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
	if errors.Is(err, errQuestionConflict) {
		http.Error(w, "该问题已处理", http.StatusConflict)
		return
	}
	var validationErr formValidationError
	if errors.As(err, &validationErr) {
		http.Error(w, validationErr.message, http.StatusBadRequest)
		return
	}
	if err != nil {
		internalError(w, r, "answer message question", err)
		return
	}

	s.wakeAndNotifyAfterFormChange(ctx, userID)
	rendered := chatMessagesWithPreviews([]database.ListChatRowsAfterRow{database.ListChatRowsAfterRow(saved)})
	writeAdminJSON(w, answerQuestionResponse{
		Message:      rendered[0],
		ChangeCursor: saved.ChangeCursor,
		Question: messageQuestion{
			ID:        resolved.ID.String(),
			MessageID: resolved.MessageID.String(),
			Position:  int(resolved.Position),
			Component: resolved.Component,
			Title:     resolved.Title,
			Status:    resolved.Status,
			Answer:    resolved.Answer,
		},
	})
}

// skipQuestion 处理 POST /api/questions/{id}/skip：原子将 active 问题推进到 skipped 并通知 Main。
func (s *server) skipQuestion(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	questionID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "问题标识无效", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	var resolved database.SkipMessageQuestionRow
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		var err error
		resolved, err = queries.SkipMessageQuestion(ctx, database.SkipMessageQuestionParams{
			ID:     questionID,
			UserID: userID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errQuestionConflict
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
	if errors.Is(err, errQuestionConflict) {
		http.Error(w, "该问题已处理", http.StatusConflict)
		return
	}
	if err != nil {
		internalError(w, r, "skip message question", err)
		return
	}

	s.wakeAndNotifyAfterFormChange(ctx, userID)
	writeAdminJSON(w, skipQuestionResponse{
		Question: messageQuestion{
			ID:        resolved.ID.String(),
			MessageID: resolved.MessageID.String(),
			Position:  int(resolved.Position),
			Component: resolved.Component,
			Title:     resolved.Title,
			Status:    resolved.Status,
		},
	})
}
