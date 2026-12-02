// 本文件验证用户消息输入边界：确保单图 20 MiB 上限与图+文件合计 50 MiB 上限在各类组合下行为一致。

package httpapi

import (
	"fmt"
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
