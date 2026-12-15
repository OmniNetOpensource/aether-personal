// 本文件把六种 OpenUI 交互归为同一份可信提交约束，和独立抽屉共用待填请求的创建事务。

package forms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// Definition 是 Form 和独立抽屉共用的表单定义，标题和按钮文案只从发起方读取。
type Definition struct {
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	SubmitLabel string  `json:"submit_label,omitempty"`
	Fields      []Field `json:"fields"`
}

// Interaction 接收交互组件唯一的 JSON 实参。视觉细节保留在助手正文中，无需再存一份。
type Interaction struct {
	Definition
	Badge        string   `json:"badge,omitempty"`
	CancelLabel  string   `json:"cancel_label,omitempty"`
	Value        string   `json:"value,omitempty"`
	Detail       string   `json:"detail,omitempty"`
	Choices      []Choice `json:"choices,omitempty"`
	Options      []string `json:"options,omitempty"`
	MaxSelected  int      `json:"max_selected,omitempty"`
	DefaultValue any      `json:"default_value,omitempty"`
}

// Choice 的 label 是真正提交的答案，其他字段只用于帮助用户比较。
type Choice struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// PrepareInteraction 只把各组件允许用户修改的内容映射成字段；确认操作必须显式提交 true。
func (in Interaction) PrepareInteraction(component string, userID, messageID uuid.UUID) (database.InsertFormRequestParams, error) {
	var empty database.InsertFormRequestParams
	if utf8.RuneCountInString(in.CancelLabel) > MaxSubmitLabelRunes || utf8.RuneCountInString(in.Badge) > MaxFieldLabelRunes ||
		utf8.RuneCountInString(in.Value) > MaxOptionRunes || utf8.RuneCountInString(in.Detail) > MaxFieldDescRunes {
		return empty, errors.New("interaction label is too long")
	}
	if component != "Form" && len(in.Fields) != 0 {
		return empty, errors.New("only Form accepts fields")
	}
	if component != "Choice" && component != "Question" && len(in.Choices) != 0 {
		return empty, errors.New("choices are only allowed for Choice and Question")
	}
	if component != "MultiChoice" && in.MaxSelected != 0 {
		return empty, errors.New("max_selected is only allowed for MultiChoice")
	}

	answer := Field{Name: "answer", Label: "回答", Required: true}
	switch component {
	case "Form":
		for _, field := range in.Fields {
			if strings.TrimSpace(field.Type) == "password" {
				return empty, errors.New("use the credential drawer for site passwords")
			}
		}
	case "Choice", "Question":
		// 两者都展示带说明的候选项，只有提问允许自由输入候选项以外的答案。
		if len(in.Choices) < 2 || len(in.Choices) > MaxOptions {
			return empty, errors.New("choices must contain 2 to 30 items")
		}
		labels := make(map[string]bool, len(in.Choices))
		for _, choice := range in.Choices {
			label := strings.TrimSpace(choice.Label)
			if label == "" || labels[label] || utf8.RuneCountInString(label) > MaxOptionRunes ||
				utf8.RuneCountInString(choice.Description) > MaxFieldDescRunes || utf8.RuneCountInString(choice.Detail) > MaxOptionRunes ||
				utf8.RuneCountInString(choice.Summary) > MaxFieldDescRunes {
				return empty, errors.New("invalid or duplicate choice")
			}
			labels[label] = true
			answer.Options = append(answer.Options, label)
		}
		answer.Type, answer.DefaultValue = "select", in.DefaultValue
		if component == "Question" {
			answer.Type, answer.Options, answer.DefaultValue = "text", nil, nil
		}
	case "MultiChoice":
		answer.Type, answer.Options = "multiselect", in.Options
		answer.MaxSelected, answer.DefaultValue = in.MaxSelected, in.DefaultValue
	case "QuickReply":
		answer.Type, answer.Options = "select", in.Options
	case "Confirm":
		answer.Type, answer.Label = "checkbox", "确认"
		if strings.TrimSpace(in.SubmitLabel) == "" {
			in.SubmitLabel = "确认"
		}
	default:
		return empty, errors.New("unknown interaction component")
	}
	if component != "Form" {
		in.Fields = []Field{answer}
	}
	return in.Definition.Prepare(component, userID, &messageID)
}

// Prepare 在持有用户消息锁之前完成字段校验和序列化，提交时只读取这份服务端定义。
func (d Definition) Prepare(component string, userID uuid.UUID, messageID *uuid.UUID) (database.InsertFormRequestParams, error) {
	params := database.InsertFormRequestParams{
		UserID: userID, MessageID: messageID, Component: component,
		Title: strings.TrimSpace(d.Title), Description: strings.TrimSpace(d.Description), SubmitLabel: strings.TrimSpace(d.SubmitLabel),
	}
	if params.Title == "" || utf8.RuneCountInString(params.Title) > MaxTitleRunes {
		return params, fmt.Errorf("title is required and must be at most %d characters", MaxTitleRunes)
	}
	if utf8.RuneCountInString(params.Description) > MaxDescriptionRunes {
		return params, fmt.Errorf("description must be at most %d characters", MaxDescriptionRunes)
	}
	if utf8.RuneCountInString(params.SubmitLabel) > MaxSubmitLabelRunes {
		return params, fmt.Errorf("submit_label must be at most %d characters", MaxSubmitLabelRunes)
	}
	fields, err := NormalizeAndValidate(d.Fields)
	if err != nil {
		return params, err
	}
	params.Fields, err = json.Marshal(fields)
	return params, err
}

// Register 在调用方持有用户消息锁的事务中取代旧请求，任何一步失败都由同一事务回滚。
func Register(ctx context.Context, q *database.Queries, params database.InsertFormRequestParams) (database.InsertFormRequestRow, error) {
	if err := q.SupersedePendingFormRequests(ctx, params.UserID); err != nil {
		return database.InsertFormRequestRow{}, err
	}
	return q.InsertFormRequest(ctx, params)
}
