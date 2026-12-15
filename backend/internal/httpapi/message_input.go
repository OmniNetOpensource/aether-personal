// 本文件定义用户引用、图片与工作区文件的输入边界：校验大小与对象归属，并把界面数据转换为模型可读的多模态内容。

package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
)

// messageQuote 保存引用文本快照、可选用户批注与原消息位置，重新加载历史后仍可回到来源。
type messageQuote struct {
	Text      string    `json:"text"`
	Comment   string    `json:"comment,omitempty"`
	MessageID uuid.UUID `json:"message_id"`
	Start     int       `json:"start"`
	End       int       `json:"end"`
}

// messageImage 共用 OSS 存储引用与展示结构，站内 URL 只在发往前端时填入。
type messageImage = storage.Image

// messageFile 共用工作区文件的 OSS 持久引用与展示结构，站内下载 URL 只在发往前端时填入。
type messageFile = storage.File

// maxMessageCharacters 是单条用户消息的字符上限，发送接口的校验以此为准。
const maxMessageCharacters = 64000

// sendMessageRequest 描述 POST /api/messages 提交的消息载荷；Quotes/Images/Files 由 normalizeMessageInput 从 Parts 推导，InlineTexts 由附件核验阶段填充。
type sendMessageRequest struct {
	ClientMessageID uuid.UUID      `json:"client_message_id"`
	Text            string         `json:"text"`
	Parts           []messagePart  `json:"parts"`
	Timezone        string         `json:"timezone,omitempty"`
	Quotes          []messageQuote `json:"-"`
	Images          []messageImage `json:"-"`
	Files           []messageFile  `json:"-"`
	InlineTexts     map[int]string `json:"-"`
}

// messagePart 保留用户与助手消息的多模态顺序，外部输入在 validMessageInput 校验后才落库。
type messagePart struct {
	Type  string        `json:"type"`
	Text  string        `json:"text,omitempty"`
	Quote *messageQuote `json:"quote,omitempty"`
	Image *messageImage `json:"image,omitempty"`
	File  *messageFile  `json:"file,omitempty"`
}

// validMessageInput 校验外部输入；纯图片、纯文件或纯引用也可以发送，图片与文件合计不超过 50 MiB。
func validMessageInput(input sendMessageRequest, userID uuid.UUID) bool {
	if len(input.Parts) > 200 || len(input.Images) > 8 || len(input.Files) > 10 || len(input.Quotes) > 20 ||
		(strings.TrimSpace(input.Text) == "" && len(input.Images) == 0 && len(input.Files) == 0 && len(input.Quotes) == 0) {
		return false
	}
	characters := utf8.RuneCountInString(input.Text)
	for _, quote := range input.Quotes {
		if strings.TrimSpace(quote.Text) == "" || quote.MessageID == uuid.Nil || quote.Start < 0 || quote.End <= quote.Start {
			return false
		}
		characters += utf8.RuneCountInString(quote.Text) + utf8.RuneCountInString(quote.Comment)
	}
	if characters > maxMessageCharacters {
		return false
	}
	var attachmentTotal int64
	for _, image := range input.Images {
		if len(image.Name) > 1024 || !storage.OwnedReference(image.StorageURL, userID) || image.Size <= 0 || image.Size > storage.MaxImageBytes {
			return false
		}
		switch image.MIMEType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return false
		}
		attachmentTotal += int64(image.Size)
	}
	for _, file := range input.Files {
		if len(file.Name) == 0 || len(file.Name) > 1024 || !storage.OwnedFileReference(file.StorageURL, userID) ||
			file.Size <= 0 || file.Size > storage.MaxFileBytes || len(file.MIMEType) > 128 {
			return false
		}
		attachmentTotal += file.Size
	}
	return attachmentTotal <= storage.MaxFileBytes
}

// normalizeTimezone 校验客户端上报的 IANA 时区名；空值、Local 或无法识别的值忽略，避免因客户端环境异常阻断发消息。
func normalizeTimezone(raw string) string {
	timezone := strings.TrimSpace(raw)
	if timezone == "" || timezone == "Local" {
		return ""
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return ""
	}
	return timezone
}

// normalizeMessageInput 只从 parts 推导文字与附件，避免客户端发送两份互相矛盾的数据；纯文本请求仍可只带 text。
func normalizeMessageInput(input sendMessageRequest) (sendMessageRequest, bool) {
	input.Timezone = normalizeTimezone(input.Timezone)
	if input.Parts == nil {
		input.Parts = []messagePart{{Type: "text", Text: input.Text}}
	}
	input.Text, input.Quotes, input.Images, input.Files = "", nil, nil, nil
	for index, part := range input.Parts {
		switch part.Type {
		case "text":
			if part.Quote != nil || part.Image != nil || part.File != nil {
				return input, false
			}
			input.Text += part.Text
		case "quote":
			if part.Quote == nil || part.Image != nil || part.File != nil || part.Text != "" {
				return input, false
			}
			quote := *part.Quote
			quote.Comment = strings.TrimSpace(quote.Comment)
			input.Parts[index].Quote = &quote
			input.Quotes = append(input.Quotes, quote)
		case "image":
			if part.Image == nil || part.Quote != nil || part.File != nil || part.Text != "" {
				return input, false
			}
			input.Images = append(input.Images, *part.Image)
		case "file":
			if part.File == nil || part.Quote != nil || part.Image != nil || part.Text != "" {
				return input, false
			}
			input.Files = append(input.Files, *part.File)
		default:
			return input, false
		}
	}
	return input, true
}

// userMessageContent 将引用与工作区附件的持久 oss:// 引用写入模型可读文本块、视觉图片同时保留为 image_url 段；界面元信息单独保存在 parts 中。
func userMessageContent(input sendMessageRequest) json.RawMessage {
	blocks := []any{}
	persisted := make([]messagePart, len(input.Parts))
	for index, part := range input.Parts {
		persisted[index] = part
		switch part.Type {
		case "text":
			blocks = append(blocks, map[string]string{"type": "text", "text": part.Text})
		case "quote":
			quoted := "引用（参考原文）：\n> " + strings.ReplaceAll(part.Quote.Text, "\n", "\n> ")
			if part.Quote.Comment != "" {
				quoted += "\n批注：" + part.Quote.Comment
			}
			blocks = append(blocks, map[string]string{"type": "text", "text": quoted})
		case "image":
			image := *part.Image
			image.URL = ""
			image.Name = storage.CleanFileName(image.Name)
			persisted[index].Image = &image
			blocks = append(blocks,
				map[string]any{"type": "image_url", "image_url": map[string]string{"url": image.StorageURL}},
				map[string]string{"type": "text", "text": fmt.Sprintf("[Attached image: %s (%d bytes, %s, source: %s)]", image.Name, image.Size, image.MIMEType, image.StorageURL)},
			)
		case "file":
			file := *part.File
			file.URL = ""
			file.Name = storage.CleanFileName(file.Name)
			persisted[index].File = &file
			if inlineText, ok := input.InlineTexts[index]; ok {
				blocks = append(blocks, map[string]string{
					"type": "text",
					"text": fmt.Sprintf("[Attached file: %s (%d bytes, %s, source: %s) — UTF-8 text content inlined below; only download into /mnt/workspace via `curl -fsS --create-dirs -G \"$AETHER_API_URL/api/agent/v1/files\" -H \"Authorization: Bearer $AETHER_EXEC_TOKEN\" --data-urlencode \"source=%s\" -o <path>` if you need to run code or modify it]\n%s", file.Name, file.Size, file.MIMEType, file.StorageURL, file.StorageURL, inlineText),
				})
				continue
			}
			blocks = append(blocks, map[string]string{
				"type": "text",
				"text": fmt.Sprintf("[Attached file: %s (%d bytes, %s, source: %s) — download into /mnt/workspace via `curl -fsS --create-dirs -G \"$AETHER_API_URL/api/agent/v1/files\" -H \"Authorization: Bearer $AETHER_EXEC_TOKEN\" --data-urlencode \"source=%s\" -o <path>` to inspect or process this file]", file.Name, file.Size, file.MIMEType, file.StorageURL, file.StorageURL),
			})
		}
	}
	var content any = blocks
	if len(input.Parts) == 1 && input.Parts[0].Type == "text" {
		content = input.Text
	}
	payload := map[string]any{"role": "user", "content": content, "user_text": input.Text, "parts": persisted}
	if input.Timezone != "" {
		payload["timezone"] = input.Timezone
	}
	raw, _ := json.Marshal(payload)
	return raw
}
