// 本文件实现管理看板的运行时间线：读取选中用户的 Main 消息时间线、单步用量与同时间段内的生产发布标记，并支持按条展开截断全文与签名截图、文件附件。

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/skills"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const (
	timelinePageSize  = 100
	timelineTextLimit = 4000
)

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
	ImageCount int                `json:"image_count,omitempty"`
	Images     []string           `json:"images,omitempty"`
	Files      []timelineFile     `json:"files,omitempty"`
	Reasoning  *timelineReasoning `json:"reasoning,omitempty"`
	ToolCalls  []timelineToolCall `json:"tool_calls,omitempty"`
	ToolCallID string             `json:"tool_call_id,omitempty"`
	Truncated  bool               `json:"truncated,omitempty"`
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

// timelineMessage 把一条消息整理成节点；limit 为 0 表示返回全文和图片，否则长文本截断、图片只计数。
func timelineMessage(role string, content []byte, limit int) timelineItem {
	item := timelineItem{Type: "message", Role: role}
	var message storedMessage
	_ = json.Unmarshal(content, &message)
	item.Name, item.ToolCallID = message.Name, message.ToolCallID
	clip := func(text string) string {
		characters := []rune(text)
		if limit == 0 || len(characters) <= limit {
			return text
		}
		item.Truncated = true
		return string(characters[:limit])
	}

	// 提取消息 parts 中保存的用户上传与沙箱分享附件，并记录已收录图片引用避免与 content.image_url 重复计数。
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
				item.ImageCount++
				if limit == 0 {
					item.Images = append(item.Images, part.ImageURL.URL)
				} else {
					item.Truncated = true
				}
			}
		}
		text = strings.Join(texts, "\n")
	}
	item.Text = clip(text)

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
			item.Reasoning = &timelineReasoning{State: "text", Text: clip(reasoning)}
		} else if encrypted {
			item.Reasoning.State = "encrypted"
		}
		for _, call := range message.ToolCalls {
			item.ToolCalls = append(item.ToolCalls, timelineToolCall{ID: call.ID, Name: call.Function.Name, Arguments: clip(call.Function.Arguments)})
		}
	}
	return item
}

// adminTimeline 读取选中用户的 Main 时间线，按游标翻页并附带首页系统提示词原文。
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
		item := timelineMessage(row.Role, row.Content, timelineTextLimit)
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
	// 固定指令由代码注入，首页展示该用户当前实际生效的系统指令原文。
	var systemPrompt any
	if r.URL.Query().Get("before") == "" {
		hasCollector, err := queries.HasCollectorAccess(ctx, *filter.UserID)
		if err != nil {
			internalError(w, r, "check user collector access failed", err)
			return
		}
		hasArchivedHistory, err := queries.HasArchivedHistory(ctx, *filter.UserID)
		if err != nil {
			internalError(w, r, "check user archived history failed", err)
			return
		}
		skillIndex, err := skills.ListEffectiveIndex(ctx, queries, *filter.UserID)
		if err != nil {
			internalError(w, r, "list user skills for admin timeline failed", err)
			return
		}
		systemPrompt = map[string]any{"text": agent.MainInstructionsFor(hasCollector, hasArchivedHistory, skillIndex)}
	}
	if err := tx.Commit(ctx); err != nil {
		internalError(w, r, "commit admin timeline failed", err)
		return
	}
	// 事务提交释放连接后再本地签发 24 小时 R2 预览和下载链接，不产生外部网络往返。
	for index := range items {
		s.signTimelineFiles(ctx, items[index].Files)
	}
	writeAdminJSON(w, map[string]any{
		"items":         items,
		"deployments":   deployments,
		"next_cursor":   nextCursor,
		"system_prompt": systemPrompt,
	})
}

// signTimelineFiles 为时间线消息里的文件与图片附件现场签发 24 小时 R2 预览和原文件名下载链接。
func (s *server) signTimelineFiles(ctx context.Context, files []timelineFile) {
	for index := range files {
		files[index].URL, files[index].DownloadURL = s.signSharedFileURLs(ctx, files[index].Kind, files[index].storageURL, files[index].Name)
	}
}

// adminTimelineMessage 返回单条消息的全文与图片，供时间线展开被截断的节点。
func (s *server) adminTimelineMessage(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid message ID", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	message, err := s.queries.GetAdminTimelineMessage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, r, "read admin timeline message failed", err)
		return
	}
	item := timelineMessage(message.Role, message.Content, 0)
	s.signTimelineFiles(ctx, item.Files)
	// 库内图片是私有 OSS 引用；展开时重新签名，避免把过期链接持久化。
	for index, reference := range item.Images {
		if !strings.HasPrefix(reference, "oss://") {
			continue
		}
		preview, err := s.storage.Preview(ctx, reference)
		if err != nil {
			internalError(w, r, "sign timeline image failed", err)
			return
		}
		item.Images[index] = preview
	}
	writeAdminJSON(w, item)
}
