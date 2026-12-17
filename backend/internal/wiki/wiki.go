// 本文件实现用户私有 /wiki 个人知识库的路径校验与事务内写引擎（write/edit/rename/delete），并集中维护单页容量常量。

package wiki

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// 根目录、总索引路径与单页容量策略常量：路径仅映射 PostgreSQL 记录，不访问宿主机文件系统。
// MaxPageCharacters 与 WarnPageCharacters 同时供写引擎校验与管理看板容量展示。
const (
	Directory          = "/wiki"
	IndexPath          = "/wiki/index.md"
	MaxPageCharacters  = 12000
	WarnPageCharacters = 9600
)

// writeInput 描述一次个人 Wiki 写操作请求；指针字段区分未传与空字符串。
type writeInput struct {
	Action  string  `json:"action"`
	Path    string  `json:"path"`
	Content *string `json:"content"`
	OldStr  *string `json:"old_str"`
	NewStr  string  `json:"new_str"`
	OldPath string  `json:"old_path"`
	NewPath string  `json:"new_path"`
}

// writeResult 描述 write 或 edit 成功后的结构化回执，帮助主代理及时掌握单页字符占比。
type writeResult struct {
	Action   string `json:"action"`
	Path     string `json:"path"`
	Created  *bool  `json:"created,omitempty"`
	Chars    int    `json:"chars"`
	MaxChars int    `json:"max_chars"`
	Warning  string `json:"warning,omitempty"`
}

// NormalizePath 归一用户私有逻辑路径，拒绝父目录跳转、反斜杠、空字节及越出 /wiki 命名空间的路径。
func NormalizePath(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", errors.New("path is required")
	}
	if strings.ContainsAny(trimmed, "\\\x00") {
		return "", errors.New("invalid wiki path")
	}
	decoded, err := url.PathUnescape(trimmed)
	if err != nil || strings.ContainsAny(decoded, "\\\x00") {
		return "", errors.New("invalid wiki path")
	}
	if slices.Contains(strings.Split(decoded, "/"), "..") {
		return "", errors.New("wiki paths cannot traverse parent directories")
	}
	cleaned := path.Clean(trimmed)
	if cleaned != Directory && !strings.HasPrefix(cleaned, Directory+"/") {
		return "", errors.New("wiki paths must stay under /wiki")
	}
	return cleaned, nil
}

// ExecuteWriteInTx 沿用调用方事务，在用户 Wiki 事务锁内执行一条 write/edit/rename/delete 操作。
// 业务参数错误以 "Error: ..." 字符串返回（error 为 nil），供 HTTP 层映射到 400 并释放幂等占位。
func ExecuteWriteInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawBody []byte) (string, error) {
	input, invalidMessage := parseWriteInput(rawBody)
	if invalidMessage != "" {
		return invalidMessage, nil
	}
	if err := queries.LockUserWiki(ctx, userID); err != nil {
		return "", err
	}
	pages, err := queries.ListWikiPages(ctx, userID)
	if err != nil {
		return "", err
	}

	switch input.Action {
	case "write":
		return executeWrite(ctx, queries, userID, pages, input.Path, *input.Content)
	case "edit":
		return executeEdit(ctx, queries, userID, pages, input.Path, *input.OldStr, input.NewStr)
	case "rename":
		return executeRename(ctx, queries, userID, pages, input.OldPath, input.NewPath)
	case "delete":
		return executeDelete(ctx, queries, userID, pages, input.Path)
	default:
		return "Error: action must be write, edit, rename, or delete", nil
	}
}

// parseWriteInput 严格解码并校验写请求 JSON，拒绝未知字段与非法路径，避免字段拼错被静默忽略。
func parseWriteInput(rawBody []byte) (writeInput, string) {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return writeInput{}, "Error: request body must be a JSON object"
	}
	var input writeInput
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return writeInput{}, "Error: invalid request body: " + err.Error()
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return writeInput{}, "Error: request body must contain one JSON object"
	}

	input.Action = strings.ToLower(strings.TrimSpace(input.Action))
	switch input.Action {
	case "write":
		cleaned, err := normalizeWritablePagePath(input.Path)
		if err != nil {
			return writeInput{}, "Error: " + err.Error()
		}
		if input.Content == nil {
			return writeInput{}, "Error: content is required for write"
		}
		if strings.ContainsRune(*input.Content, 0) {
			return writeInput{}, "Error: content cannot contain null bytes"
		}
		input.Path = cleaned
	case "edit":
		cleaned, err := normalizeWritablePagePath(input.Path)
		if err != nil {
			return writeInput{}, "Error: " + err.Error()
		}
		if input.OldStr == nil || *input.OldStr == "" {
			return writeInput{}, "Error: old_str must be a non-empty string for edit"
		}
		if strings.ContainsRune(*input.OldStr, 0) || strings.ContainsRune(input.NewStr, 0) {
			return writeInput{}, "Error: old_str and new_str cannot contain null bytes"
		}
		input.Path = cleaned
	case "rename":
		oldCleaned, err := NormalizePath(input.OldPath)
		if err != nil {
			return writeInput{}, "Error: invalid old_path: " + err.Error()
		}
		newCleaned, err := NormalizePath(input.NewPath)
		if err != nil {
			return writeInput{}, "Error: invalid new_path: " + err.Error()
		}
		if oldCleaned == Directory || oldCleaned == IndexPath {
			return writeInput{}, "Error: /wiki and /wiki/index.md cannot be renamed"
		}
		if newCleaned == Directory || newCleaned == IndexPath || strings.HasPrefix(newCleaned, IndexPath+"/") {
			return writeInput{}, "Error: cannot rename onto or under /wiki or /wiki/index.md"
		}
		if oldCleaned == newCleaned {
			return writeInput{}, "Error: old_path and new_path must be different"
		}
		input.OldPath = oldCleaned
		input.NewPath = newCleaned
	case "delete":
		cleaned, err := NormalizePath(input.Path)
		if err != nil {
			return writeInput{}, "Error: " + err.Error()
		}
		if cleaned == Directory || cleaned == IndexPath {
			return writeInput{}, "Error: /wiki and /wiki/index.md cannot be deleted"
		}
		input.Path = cleaned
	default:
		return writeInput{}, "Error: action must be write, edit, rename, or delete"
	}
	return input, ""
}

// normalizeWritablePagePath 校验并归一单个可写页面路径，禁止把根目录 /wiki 当成普通页面或把 /wiki/index.md 当成目录。
func normalizeWritablePagePath(rawPath string) (string, error) {
	cleaned, err := NormalizePath(rawPath)
	if err != nil {
		return "", err
	}
	if cleaned == Directory {
		return "", errors.New("path must be a page under /wiki/")
	}
	if strings.HasPrefix(cleaned, IndexPath+"/") {
		return "", errors.New("cannot place pages under /wiki/index.md")
	}
	return cleaned, nil
}

// executeWrite 创建新页面或全量覆写已有页面，保持隐式目录与页面路径互不冲突并执行单页字符上限检查。
func executeWrite(ctx context.Context, queries *database.Queries, userID uuid.UUID, pages []database.ListWikiPagesRow, pagePath, content string) (string, error) {
	isPage, isDirectory := pathKind(pages, pagePath)
	if isDirectory {
		return "Error: path is an existing directory", nil
	}
	if !isPage && hasPageParent(pages, pagePath) {
		return "Error: path has an existing page as parent directory", nil
	}
	var oldContent string
	if isPage {
		existing, err := queries.GetWikiPage(ctx, database.GetWikiPageParams{UserID: userID, Path: pagePath})
		if err != nil {
			return "", err
		}
		oldContent = existing
	}
	errMsg, warning := validatePageSize(pagePath, oldContent, content, !isPage)
	if errMsg != "" {
		return errMsg, nil
	}
	if err := queries.UpsertWikiPage(ctx, database.UpsertWikiPageParams{
		UserID:  userID,
		Path:    pagePath,
		Content: content,
	}); err != nil {
		return "", err
	}
	created := !isPage
	encoded, err := json.Marshal(writeResult{
		Action:   "write",
		Path:     pagePath,
		Created:  &created,
		Chars:    utf8.RuneCountInString(content),
		MaxChars: MaxPageCharacters,
		Warning:  warning,
	})
	return string(encoded), err
}

// executeEdit 对已有页面做唯一片段替换，要求 old_str 恰好命中一次，避免误改多处或盲目覆写整页。
func executeEdit(ctx context.Context, queries *database.Queries, userID uuid.UUID, pages []database.ListWikiPagesRow, pagePath, oldStr, newStr string) (string, error) {
	isPage, _ := pathKind(pages, pagePath)
	if !isPage {
		return "Error: wiki page does not exist", nil
	}
	oldContent, err := queries.GetWikiPage(ctx, database.GetWikiPageParams{UserID: userID, Path: pagePath})
	if err != nil {
		return "", err
	}
	count := strings.Count(oldContent, oldStr)
	if count == 0 {
		return fmt.Sprintf("Error: old_str not found in %s", pagePath), nil
	}
	if count > 1 {
		return fmt.Sprintf("Error: old_str matched %d times in %s; include more surrounding context", count, pagePath), nil
	}
	newContent := strings.Replace(oldContent, oldStr, newStr, 1)
	errMsg, warning := validatePageSize(pagePath, oldContent, newContent, false)
	if errMsg != "" {
		return errMsg, nil
	}
	if err := queries.UpdateWikiPage(ctx, database.UpdateWikiPageParams{
		UserID:  userID,
		Path:    pagePath,
		Content: newContent,
	}); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(writeResult{
		Action:   "edit",
		Path:     pagePath,
		Chars:    utf8.RuneCountInString(newContent),
		MaxChars: MaxPageCharacters,
		Warning:  warning,
	})
	return string(encoded), err
}

// executeRename 重命名或移动单个页面或整个隐式目录，拒绝覆盖已有目标或移入自身子目录。
func executeRename(ctx context.Context, queries *database.Queries, userID uuid.UUID, pages []database.ListWikiPagesRow, oldPath, newPath string) (string, error) {
	oldPage, oldDirectory := pathKind(pages, oldPath)
	if !oldPage && !oldDirectory {
		return "Error: source wiki path does not exist", nil
	}
	newPage, newDirectory := pathKind(pages, newPath)
	if newPage || newDirectory {
		return "Error: destination wiki path already exists", nil
	}
	if strings.HasPrefix(newPath, oldPath+"/") || hasPageParent(pages, newPath) {
		return "Error: destination is inside source or has an existing page as parent", nil
	}
	moved, err := queries.RenameWikiPath(ctx, database.RenameWikiPathParams{
		UserID:  userID,
		OldPath: oldPath,
		NewPath: newPath,
	})
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(map[string]any{
		"action":      "rename",
		"old_path":    oldPath,
		"new_path":    newPath,
		"moved_pages": moved,
	})
	return string(encoded), err
}

// executeDelete 删除单个页面或递归删除整个隐式目录，保护根目录与总索引页面。
func executeDelete(ctx context.Context, queries *database.Queries, userID uuid.UUID, pages []database.ListWikiPagesRow, targetPath string) (string, error) {
	isPage, isDirectory := pathKind(pages, targetPath)
	if !isPage && !isDirectory {
		return "Error: wiki path does not exist", nil
	}
	deleted, err := queries.DeleteWikiPath(ctx, database.DeleteWikiPathParams{
		UserID: userID,
		Path:   targetPath,
	})
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(map[string]any{
		"action":        "delete",
		"path":          targetPath,
		"deleted_pages": deleted,
	})
	return string(encoded), err
}

// validatePageSize 校验单个 Wiki 页面是否超过字符上限：新建超限或使已有超限页面继续增大/不变时拒绝，
// 允许缩减存量超大页面以便逐步拆分；达到 80% 软提醒线或仍超限时返回提示。
func validatePageSize(pagePath, oldContent, newContent string, isCreate bool) (string, string) {
	newRunes := utf8.RuneCountInString(newContent)
	oldRunes := utf8.RuneCountInString(oldContent)
	if newRunes > MaxPageCharacters {
		if isCreate {
			return fmt.Sprintf("Error: %s would be %d characters, exceeding the %d-character per-page limit. Split into smaller focused pages and link them from /wiki/index.md.", pagePath, newRunes, MaxPageCharacters), ""
		}
		if newRunes >= oldRunes {
			return fmt.Sprintf("Error: %s would be %d characters (previously %d), exceeding the %d-character per-page limit. Move content into focused subpages first, then trim %s and update links in /wiki/index.md.", pagePath, newRunes, oldRunes, MaxPageCharacters, pagePath), ""
		}
		return "", fmt.Sprintf("%s is now %d/%d characters; continue splitting until it is under the limit.", pagePath, newRunes, MaxPageCharacters)
	}
	if newRunes >= WarnPageCharacters {
		return "", fmt.Sprintf("%s is now %d/%d characters; consider splitting into focused subpages before it reaches the limit.", pagePath, newRunes, MaxPageCharacters)
	}
	return "", ""
}

// pathKind 从页面清单识别页面与隐式目录，不单独持久化目录记录。
func pathKind(pages []database.ListWikiPagesRow, name string) (bool, bool) {
	for _, page := range pages {
		if page.Path == name {
			return true, false
		}
		if strings.HasPrefix(page.Path, name+"/") {
			return false, true
		}
	}
	return false, false
}

// hasPageParent 阻止在已有页面下面创建或移动另一个页面，保持页面与目录语义一致。
func hasPageParent(pages []database.ListWikiPagesRow, name string) bool {
	for _, page := range pages {
		if strings.HasPrefix(name, page.Path+"/") {
			return true
		}
	}
	return false
}
