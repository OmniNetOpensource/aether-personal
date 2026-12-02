// 本文件验证用户消息输入边界：确保单图 20 MiB 上限、图+文件合计 50 MiB 上限与带批注引用的校验和模型格式化行为一致。

package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/images"
	"github.com/google/uuid"
)

// TestValidMessageInputAttachmentBounds 覆盖单图上限、多图组合、图文混发以及超限拒绝边界。
func TestValidMessageInputAttachmentBounds(t *testing.T) {
	userID := uuid.New()
	makeImage := func(index, size int) messageImage {
		return messageImage{
			Name:       fmt.Sprintf("img-%d.png", index),
			StorageURL: fmt.Sprintf("oss://bucket/aether-chat/%s/img-%d.png", userID, index),
			Size:       size,
			MIMEType:   "image/png",
		}
	}
	makeFile := func(index int, size int64) messageFile {
		return messageFile{
			Name:       fmt.Sprintf("doc-%d.pdf", index),
			StorageURL: fmt.Sprintf("oss://bucket/aether-chat/%s/files/doc-%d", userID, index),
			Size:       size,
			MIMEType:   "application/pdf",
		}
	}

	const mb = 1 << 20
	tests := []struct {
		name   string
		images []messageImage
		files  []messageFile
		want   bool
	}{
		{
			name:   "single 20 MiB image allowed",
			images: []messageImage{makeImage(1, 20*mb)},
			want:   true,
		},
		{
			name:   "single image over 20 MiB rejected",
			images: []messageImage{makeImage(1, 20*mb+1)},
			want:   false,
		},
		{
			name:   "two 20 MiB images plus 10 MiB file equals 50 MiB allowed",
			images: []messageImage{makeImage(1, 20*mb), makeImage(2, 20*mb)},
			files:  []messageFile{makeFile(1, 10*mb)},
			want:   true,
		},
		{
			name:   "two 20 MiB images plus over 10 MiB file exceeds 50 MiB rejected",
			images: []messageImage{makeImage(1, 20*mb), makeImage(2, 20*mb)},
			files:  []messageFile{makeFile(1, 10*mb+1)},
			want:   false,
		},
		{
			name:   "three 20 MiB images exceeds 50 MiB total rejected",
			images: []messageImage{makeImage(1, 20*mb), makeImage(2, 20*mb), makeImage(3, 20*mb)},
			want:   false,
		},
		{
			name: "eight images within 50 MiB allowed",
			images: []messageImage{
				makeImage(1, 6*mb), makeImage(2, 6*mb), makeImage(3, 6*mb), makeImage(4, 6*mb),
				makeImage(5, 6*mb), makeImage(6, 6*mb), makeImage(7, 6*mb), makeImage(8, 6*mb),
			},
			want: true,
		},
		{
			name: "nine images rejected by count limit",
			images: []messageImage{
				makeImage(1, mb), makeImage(2, mb), makeImage(3, mb), makeImage(4, mb),
				makeImage(5, mb), makeImage(6, mb), makeImage(7, mb), makeImage(8, mb),
				makeImage(9, mb),
			},
			want: false,
		},
		{
			name:  "single 50 MiB file allowed",
			files: []messageFile{makeFile(1, images.MaxFileBytes)},
			want:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var parts []messagePart
			for index := range tc.images {
				img := tc.images[index]
				parts = append(parts, messagePart{Type: "image", Image: &img})
			}
			for index := range tc.files {
				file := tc.files[index]
				parts = append(parts, messagePart{Type: "file", File: &file})
			}
			input, ok := normalizeMessageInput(sendMessageRequest{Parts: parts})
			if !ok {
				t.Fatalf("normalizeMessageInput failed unexpectedly")
			}
			if got := validMessageInput(input, userID); got != tc.want {
				t.Fatalf("validMessageInput() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestMessageQuoteCommentNormalizationAndFormatting 验证引用批注的空白规整、总字符上限与模型文本块拼接。
func TestMessageQuoteCommentNormalizationAndFormatting(t *testing.T) {
	userID := uuid.New()
	sourceID := uuid.New()

	t.Run("trims comment and formats model blocks", func(t *testing.T) {
		raw := sendMessageRequest{
			Parts: []messagePart{
				{
					Type: "quote",
					Quote: &messageQuote{
						Text:      "第一行\n第二行",
						Comment:   "  这里改成单排托盘  ",
						MessageID: sourceID,
						Start:     0,
						End:       7,
					},
				},
				{
					Type: "quote",
					Quote: &messageQuote{
						Text:      "纯引用原文",
						Comment:   "   \t\n ",
						MessageID: sourceID,
						Start:     8,
						End:       13,
					},
				},
				{Type: "text", Text: "补充说明"},
			},
		}

		input, ok := normalizeMessageInput(raw)
		if !ok {
			t.Fatalf("normalizeMessageInput() = false, want true")
		}
		if !validMessageInput(input, userID) {
			t.Fatalf("validMessageInput() = false, want true")
		}
		if got := input.Quotes[0].Comment; got != "这里改成单排托盘" {
			t.Fatalf("first quote comment = %q, want %q", got, "这里改成单排托盘")
		}
		if got := input.Quotes[1].Comment; got != "" {
			t.Fatalf("whitespace-only quote comment = %q, want empty", got)
		}

		var persisted struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Parts []messagePart `json:"parts"`
		}
		if err := json.Unmarshal(userMessageContent(input), &persisted); err != nil {
			t.Fatalf("json.Unmarshal(userMessageContent) error = %v", err)
		}
		if len(persisted.Content) != 3 {
			t.Fatalf("len(content) = %d, want 3", len(persisted.Content))
		}
		wantAnnotated := "引用（参考原文）：\n> 第一行\n> 第二行\n批注：这里改成单排托盘"
		if persisted.Content[0].Text != wantAnnotated {
			t.Fatalf("content[0].text = %q, want %q", persisted.Content[0].Text, wantAnnotated)
		}
		wantBare := "引用（参考原文）：\n> 纯引用原文"
		if persisted.Content[1].Text != wantBare {
			t.Fatalf("content[1].text = %q, want %q", persisted.Content[1].Text, wantBare)
		}
		if persisted.Parts[0].Quote == nil || persisted.Parts[0].Quote.Comment != "这里改成单排托盘" {
			t.Fatalf("persisted parts[0].quote.comment = %+v, want trimmed comment", persisted.Parts[0].Quote)
		}
		if persisted.Parts[1].Quote == nil || persisted.Parts[1].Quote.Comment != "" {
			t.Fatalf("persisted parts[1].quote.comment = %+v, want empty", persisted.Parts[1].Quote)
		}
	})

	t.Run("counts quote comment toward character limit", func(t *testing.T) {
		overLimit := sendMessageRequest{
			Parts: []messagePart{
				{
					Type: "quote",
					Quote: &messageQuote{
						Text:      "原文",
						Comment:   strings.Repeat("字", maxMessageCharacters-1),
						MessageID: sourceID,
						Start:     0,
						End:       2,
					},
				},
			},
		}
		input, ok := normalizeMessageInput(overLimit)
		if !ok {
			t.Fatalf("normalizeMessageInput() = false, want true")
		}
		if validMessageInput(input, userID) {
			t.Fatalf("validMessageInput() = true, want false when quote text + comment exceeds %d", maxMessageCharacters)
		}
	})
}
