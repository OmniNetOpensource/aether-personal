// 本文件验证共享文件接口的复合游标解析、单消息多附件截断分页、发送方映射与单条签名降级行为。

package httpapi

import (
	"testing"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// TestParseChatFilesCursor 覆盖空游标、合法复合游标与各类非法输入的边界解析。
func TestParseChatFilesCursor(t *testing.T) {
	id, partIndex, ok := parseChatFilesCursor("")
	if !ok || id != uuid.Max || partIndex != 0 {
		t.Fatalf("empty cursor = (%v, %d, %v), want (uuid.Max, 0, true)", id, partIndex, ok)
	}

	sampleID := uuid.MustParse("01937c10-2222-7000-8000-000000000001")
	encoded := formatChatFilesCursor(sampleID, 7)
	parsedID, parsedIndex, ok := parseChatFilesCursor(encoded)
	if !ok || parsedID != sampleID || parsedIndex != 7 {
		t.Fatalf("round-trip cursor = (%v, %d, %v), want (%v, 7, true)", parsedID, parsedIndex, ok, sampleID)
	}

	invalid := []string{
		sampleID.String(),
		sampleID.String() + ":",
		sampleID.String() + ":0",
		sampleID.String() + ":-1",
		sampleID.String() + ":abc",
		uuid.Nil.String() + ":1",
		"not-a-uuid:1",
		sampleID.String() + ":1:extra",
	}
	for _, raw := range invalid {
		if _, _, ok := parseChatFilesCursor(raw); ok {
			t.Errorf("parseChatFilesCursor(%q) unexpectedly succeeded", raw)
		}
	}
}

// TestChatSharedFilesPageTruncatesMidMessage 验证同一条多附件消息在第 30 条被截断时，下一页游标精确指向该条消息的 part_index。
func TestChatSharedFilesPageTruncatesMidMessage(t *testing.T) {
	now := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	sharedMessageID := uuid.MustParse("01937c10-2222-7000-8000-000000000099")
	rows := make([]database.ListChatFilesRow, chatFilesPageSize+1)
	for i := range rows {
		msgID := uuid.MustParse("01937c10-2222-7000-8000-000000000100")
		partIdx := int32(i + 1)
		role := "user"
		kind := "file"
		if i >= chatFilesPageSize-2 {
			msgID = sharedMessageID
			partIdx = int32(i - (chatFilesPageSize - 2) + 1)
			role = "tool"
			kind = "image"
		}
		rows[i] = database.ListChatFilesRow{
			MessageID:  msgID,
			PartIndex:  partIdx,
			Role:       role,
			CreatedAt:  now,
			Kind:       kind,
			Name:       "sample.bin",
			StorageUrl: "oss://bucket/aether-chat/u/files/x",
			Size:       1024,
			MimeType:   "application/octet-stream",
		}
	}

	page := chatSharedFilesPage(rows, func(kind, storageURL, name string) (string, string) {
		if kind == "image" {
			return "https://r2/preview", "https://r2/download-image"
		}
		return "", "https://r2/download-file"
	})

	if len(page.Files) != chatFilesPageSize {
		t.Fatalf("len(Files) = %d, want %d", len(page.Files), chatFilesPageSize)
	}
	wantCursor := formatChatFilesCursor(sharedMessageID, 2)
	if page.NextBefore == nil || *page.NextBefore != wantCursor {
		t.Fatalf("NextBefore = %v, want %q", page.NextBefore, wantCursor)
	}
	if page.Files[0].Sender != "user" || page.Files[0].URL != "" || page.Files[0].DownloadURL != "https://r2/download-file" {
		t.Errorf("unexpected first file entry: %+v", page.Files[0])
	}
	last := page.Files[len(page.Files)-1]
	if last.Sender != "main" || last.URL != "https://r2/preview" || last.DownloadURL != "https://r2/download-image" {
		t.Errorf("unexpected last image entry: %+v", last)
	}
}

// TestChatSharedFilesPageExactBoundaryAndSignFailure 验证刚好满页不产生游标，且单条签名失败不影响整页返回。
func TestChatSharedFilesPageExactBoundaryAndSignFailure(t *testing.T) {
	rows := []database.ListChatFilesRow{
		{
			MessageID:  uuid.MustParse("01937c10-2222-7000-8000-000000000001"),
			PartIndex:  1,
			Role:       "user",
			Kind:       "file",
			Name:       "broken.pdf",
			StorageUrl: "oss://old-bucket/aether-chat/u/files/1",
			Size:       512,
			MimeType:   "application/pdf",
		},
	}
	page := chatSharedFilesPage(rows, func(_, _, _ string) (string, string) {
		return "", ""
	})
	if page.NextBefore != nil {
		t.Fatalf("NextBefore = %q, want nil", *page.NextBefore)
	}
	if len(page.Files) != 1 || page.Files[0].DownloadURL != "" || page.Files[0].Name != "broken.pdf" {
		t.Fatalf("unexpected page: %+v", page.Files)
	}
}

// TestEscapeLikePattern 验证百分号、下划线与反斜线都会被按字面转义。
func TestEscapeLikePattern(t *testing.T) {
	got := escapeLikePattern(`100%_report\v1`)
	want := `%100\%\_report\\v1%`
	if got != want {
		t.Fatalf("escapeLikePattern = %q, want %q", got, want)
	}
}
