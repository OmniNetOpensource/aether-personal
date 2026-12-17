// 本文件为管理看板按页返回 Main 消息全文、截图与附件链接、单步用量和同时间段内的生产发布标记。

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const timelinePageSize = 100

// timelineCursor 指向当前页最早的消息节点。
type timelineCursor struct {
	Sequence int64     `json:"sequence"`
	At       time.Time `json:"at"`
	ID       uuid.UUID `json:"id"`
}

// timelineItem 是时间线上的一个消息节点。
type timelineItem struct {
	Type       string             `json:"type"`
	At         time.Time          `json:"at"`
	ID         *uuid.UUID         `json:"id,omitempty"`
	StepID     *uuid.UUID         `json:"step_id,omitempty"`
	Sequence   int64              `json:"sequence,omitempty"`
	Role       string             `json:"role,omitempty"`
	Sender     *string            `json:"sender,omitempty"`
	IsSummary  bool               `json:"is_summary,omitempty"`
	Name       string             `json:"name,omitempty"`
	Text       string             `json:"text,omitempty"`
	Images     []string           `json:"images,omitempty"`
	Files      []timelineFile     `json:"files,omitempty"`
	Reasoning  *timelineReasoning `json:"reasoning,omitempty"`
	ToolCalls  []timelineToolCall `json:"tool_calls,omitempty"`
	ToolCallID string             `json:"tool_call_id,omitempty"`
	Usage      *timelineStepUsage `json:"usage,omitempty"`
}

// timelineStepUsage 是模型回复或压缩摘要节点关联的单步模型、输入输出 Token、缓存命中数与费用。
type timelineStepUsage struct {
	Model             string           `json:"model"`
	Purpose           string           `json:"purpose"`
	InputTokens       *int32           `json:"input_tokens"`
	CachedInputTokens *int32           `json:"cached_input_tokens"`
	OutputTokens      *int32           `json:"output_tokens"`
	Cost              *decimal.Decimal `json:"cost"`
}

// timelineReasoning 的 state：text 有可读推理，encrypted 只返回了加密推理，none 没有返回推理。
type timelineReasoning struct {
	State string `json:"state"`
	Text  string `json:"text,omitempty"`
}

// timelineFile 描述时间线消息中随 parts 保存的文件或图片附件；storageURL 仅用于服务端现场签名，不返回给前端。
type timelineFile struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	MIMEType    string `json:"mime_type"`
	URL         string `json:"url,omitempty"`
	DownloadURL string `json:"download_url,omitempty"`
	storageURL  string
}

type timelineToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// timelineDeployment 描述同时间窗口内验收通过的一次生产发布记录，供看板在轮次之间渲染重新发布标记。
type timelineDeployment struct {
	ID         uuid.UUID `json:"id"`
	Revision   string    `json:"revision"`
	Summary    string    `json:"summary,omitempty"`
	DeployedAt time.Time `json:"deployed_at"`
}

// buildTimelineStepUsage 将消息关联的步骤用量转为时间线节点字段；没有关联步骤模型时返回 nil。
func buildTimelineStepUsage(model, purpose *string, inputTokens, cachedInputTokens, outputTokens *int32, cost *decimal.Decimal) *timelineStepUsage {
	if model == nil {
		return nil
	}
	stepPurpose := ""
	if purpose != nil {
		stepPurpose = *purpose
	}
	return &timelineStepUsage{
		Model:             *model,
		Purpose:           stepPurpose,
		InputTokens:       inputTokens,
		CachedInputTokens: cachedInputTokens,
		OutputTokens:      outputTokens,
		Cost:              cost,
	}
}

// storedMessage 覆盖消息表 content 中会出现的字段：OpenRouter、Gemini 与 Claude 的消息结构及工具调用。
type storedMessage struct {
	Name             string          `json:"name"`
	Content          json.RawMessage `json:"content"`
	Parts            []messagePart   `json:"parts"`
	Reasoning        string          `json:"reasoning"`
	ReasoningDetails []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Summary string `json:"summary"`
	} `json:"reasoning_details"`
	GeminiContent struct {
		Parts []struct {
			Text    string `json:"text"`
			Thought bool   `json:"thought"`
		} `json:"parts"`
	} `json:"gemini_content"`
	ClaudeContent []struct {
		Type string `json:"type"`
	} `json:"claude_content"`
	OpenAIResponsesOutput []struct {
		Type             string `json:"type"`
		EncryptedContent string `json:"encrypted_content"`
		Summary          []struct {
			Text string `json:"text"`
		} `json:"summary"`
	} `json:"openai_responses_output"`
	ToolCalls []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
	ToolCallID string `json:"tool_call_id"`
}

// timelineMessage 保留消息、推理和工具调用的完整文本，收集本页需要签名的图片与附件。
func timelineMessage(role string, content []byte) timelineItem {
	item := timelineItem{Type: "message", Role: role}
	var message storedMessage
	_ = json.Unmarshal(content, &message)
	item.Name, item.ToolCallID = message.Name, message.ToolCallID

	// 提取用户上传和沙箱分享的附件，避免在 content.image_url 中重复展示同一张图。
	var seenPartImages map[string]struct{}
	for _, part := range message.Parts {
		switch {
		case part.Type == "file" && part.File != nil:
			item.Files = append(item.Files, timelineFile{
				Kind:       "file",
				Name:       part.File.Name,
				Size:       part.File.Size,
				MIMEType:   part.File.MIMEType,
				storageURL: part.File.StorageURL,
			})
		case part.Type == "image" && part.Image != nil:
			item.Files = append(item.Files, timelineFile{
				Kind:       "image",
				Name:       part.Image.Name,
				Size:       int64(part.Image.Size),
				MIMEType:   part.Image.MIMEType,
				storageURL: part.Image.StorageURL,
			})
			if part.Image.StorageURL != "" {
				if seenPartImages == nil {
					seenPartImages = map[string]struct{}{}
				}
				seenPartImages[part.Image.StorageURL] = struct{}{}
			}
		}
	}

	// content 可能是字符串，也可能是 text / image_url 片段数组（截图观察）。
	var text string
	if json.Unmarshal(message.Content, &text) != nil {
		var parts []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		_ = json.Unmarshal(message.Content, &parts)
		texts := []string{}
		for _, part := range parts {
			switch part.Type {
			case "text":
				texts = append(texts, part.Text)
			case "image_url":
				if _, duplicated := seenPartImages[part.ImageURL.URL]; duplicated {
					continue
				}
				item.Images = append(item.Images, part.ImageURL.URL)
			}
		}
		text = strings.Join(texts, "\n")
	}
	item.Text = text

	if role == "assistant" {
		// OpenRouter 放在 reasoning / reasoning_details，Gemini 放在 thought parts，Claude 加密块为 redacted_thinking；只有加密内容时无法展示原文。
		reasoning, encrypted := message.Reasoning, false
		if reasoning == "" {
			texts := []string{}
			for _, detail := range message.ReasoningDetails {
				switch detail.Type {
				case "reasoning.text":
					texts = append(texts, detail.Text)
				case "reasoning.summary":
					texts = append(texts, detail.Summary)
				case "reasoning.encrypted":
					encrypted = true
				}
			}
			for _, part := range message.GeminiContent.Parts {
				if part.Thought && part.Text != "" {
					texts = append(texts, part.Text)
				}
			}
			for _, block := range message.ClaudeContent {
				if block.Type == "redacted_thinking" {
					encrypted = true
				}
			}
			for _, outputItem := range message.OpenAIResponsesOutput {
				if outputItem.Type != "reasoning" {
					continue
				}
				for _, summary := range outputItem.Summary {
					if summary.Text != "" {
						texts = append(texts, summary.Text)
					}
				}
				if outputItem.EncryptedContent != "" {
					encrypted = true
				}
			}
			reasoning = strings.Join(texts, "\n")
		}
		item.Reasoning = &timelineReasoning{State: "none"}
		if reasoning != "" {
			item.Reasoning = &timelineReasoning{State: "text", Text: reasoning}
		} else if encrypted {
			item.Reasoning.State = "encrypted"
		}
		for _, call := range message.ToolCalls {
			item.ToolCalls = append(item.ToolCalls, timelineToolCall{ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments})
		}
	}
	return item
}

// adminTimeline 读取选中用户的 Main 时间线并按游标翻页。
func (s *server) adminTimeline(w http.ResponseWriter, r *http.Request) {
	filter, err := parseAdminFilters(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if filter.UserID == nil {
		http.Error(w, "user_id is required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	params := database.ListAdminTimelineParams{
		UserID: *filter.UserID, FromAt: filter.From, ToAt: filter.To,
		PageLimit: timelinePageSize + 1,
	}
	// 游标只携带排序位置；时间窗口与筛选值由客户端在每一页原样传回。
	if value := r.URL.Query().Get("before"); value != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(value)
		var cursor timelineCursor
		if len(value) > 256 || err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.At.IsZero() || cursor.ID == uuid.Nil {
			http.Error(w, "invalid before cursor", http.StatusBadRequest)
			return
		}
		params.CursorAt, params.CursorID, params.CursorSequence = &cursor.At, &cursor.ID, cursor.Sequence
	}

	tx, err := s.beginAdminRead(ctx)
	if err != nil {
		internalError(w, r, "begin admin timeline failed", err)
		return
	}
	defer tx.Rollback(ctx)
	queries := s.queries.WithTx(tx)

	rows, err := queries.ListAdminTimeline(ctx, params)
	if err != nil {
		internalError(w, r, "read admin timeline failed", err)
		return
	}
	var nextCursor *string
	if len(rows) > timelinePageSize {
		rows = rows[:timelinePageSize]
		oldest := rows[len(rows)-1]
		data, _ := json.Marshal(timelineCursor{Sequence: oldest.Sequence, At: oldest.OrderAt, ID: oldest.ID})
		value := base64.RawURLEncoding.EncodeToString(data)
		nextCursor = &value
	}
	// API 沿用从旧到新的返回顺序；前端统一倒序显示，加载更早记录时直接追加。
	slices.Reverse(rows)
	items := make([]timelineItem, 0, len(rows))
	for _, row := range rows {
		item := timelineMessage(row.Role, row.Content)
		item.ID, item.StepID, item.Sequence, item.At = &row.ID, row.StepID, row.Sequence, row.At
		item.Sender, item.IsSummary = row.Sender, row.IsSummary
		item.Usage = buildTimelineStepUsage(row.StepModel, row.StepPurpose, row.StepInputTokens, row.StepCachedInputTokens, row.StepOutputTokens, row.StepCost)
		items = append(items, item)
	}
	// 仅在当前页存在消息时按半开区间 [最旧消息 order_at, 游标或窗口上界) 拉取发布标记，保证跨页无间隙无重叠且不在空态铺线。
	deployments := []timelineDeployment{}
	if len(rows) > 0 {
		deployTo := filter.To
		if params.CursorAt != nil {
			deployTo = *params.CursorAt
		}
		if rows[0].OrderAt.Before(deployTo) {
			deployRows, err := queries.ListAdminDeployments(ctx, database.ListAdminDeploymentsParams{
				FromAt: rows[0].OrderAt,
				ToAt:   deployTo,
			})
			if err != nil {
				internalError(w, r, "read admin timeline deployments failed", err)
				return
			}
			deployments = make([]timelineDeployment, 0, len(deployRows))
			for _, row := range deployRows {
				deployments = append(deployments, timelineDeployment{
					ID:         row.ID,
					Revision:   row.Revision,
					Summary:    row.Summary,
					DeployedAt: row.DeployedAt,
				})
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		internalError(w, r, "commit admin timeline failed", err)
		return
	}
	// 释放数据库连接后再为整页签发 24 小时有效的 R2 链接，不下载文件或逐条查库。
	for i := range items {
		item := &items[i]
		for j := range item.Files {
			file := &item.Files[j]
			file.URL, file.DownloadURL = s.signTimelineFileURLs(ctx, file.Kind, file.storageURL, file.Name)
		}
		for j, reference := range item.Images {
			if !strings.HasPrefix(reference, "oss://") {
				continue
			}
			// 单张截图签名失败时保留该位置的不可用提示，整页文字和其他图片仍可读。
			preview, err := s.storage.Preview(ctx, reference)
			if err != nil {
				slog.WarnContext(ctx, "sign timeline image failed", "message_id", item.ID, "error", err)
			}
			item.Images[j] = preview
		}
	}
	writeAdminJSON(w, map[string]any{
		"items":       items,
		"deployments": deployments,
		"next_cursor": nextCursor,
	})
}

// signTimelineFileURLs 为独立鉴权的管理看板时间线附件签发 R2 预览和下载链接；单条签名失败时置空链接而不阻断整页展示。
func (s *server) signTimelineFileURLs(ctx context.Context, kind, storageURL, name string) (previewURL string, downloadURL string) {
	if s.storage == nil || storageURL == "" {
		return "", ""
	}
	switch kind {
	case "image":
		if preview, err := s.storage.Preview(ctx, storageURL); err == nil {
			previewURL = preview
		}
		if download, err := s.storage.DownloadImageURL(ctx, storageURL, name); err == nil {
			downloadURL = download
		}
	case "file":
		if download, err := s.storage.DownloadURL(ctx, storageURL, name); err == nil {
			downloadURL = download
		}
	}
	return previewURL, downloadURL
}
