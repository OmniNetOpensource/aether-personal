// 本文件实现用户私有 /memories Personal Wiki 的路径校验与事务内写引擎（write/edit/rename/delete），并集中维护单文件容量常量。

package memory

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

// 根目录、根索引路径与单文件容量策略常量：路径仅映射 PostgreSQL 记录，不访问宿主机文件系统。
// MaxFileCharacters 与 WarnFileCharacters 同时供写引擎校验与管理看板容量展示。
const (
	Directory          = "/memories"
	RootPath           = "/memories/memory.md"
	MaxFileCharacters  = 12000
	WarnFileCharacters = 9600
)

// writeInput 描述一次 Personal Wiki 写操作请求；指针字段区分未传与空字符串。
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

// NormalizePath 归一用户私有逻辑路径，拒绝父目录跳转、反斜杠、空字节及越出 /memories 命名空间的路径。
func NormalizePath(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", errors.New("path is required")
	}
	if strings.ContainsAny(trimmed, "\\\x00") {
		return "", errors.New("invalid memory path")
	}
	decoded, err := url.PathUnescape(trimmed)
	if err != nil || strings.ContainsAny(decoded, "\\\x00") {
		return "", errors.New("invalid memory path")
	}
	if slices.Contains(strings.Split(decoded, "/"), "..") {
		return "", errors.New("memory paths cannot traverse parent directories")
	}
	cleaned := path.Clean(trimmed)
	if cleaned != Directory && !strings.HasPrefix(cleaned, Directory+"/") {
		return "", errors.New("memory paths must stay under /memories")
	}
	return cleaned, nil
}

// ExecuteWriteInTx 沿用调用方事务，在用户记忆事务锁内执行一条 write/edit/rename/delete 操作。
// 业务参数错误以 "Error: ..." 字符串返回（error 为 nil），供 HTTP 层映射到 400 并释放幂等占位。
func ExecuteWriteInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawBody []byte) (string, error) {
	input, invalidMessage := parseWriteInput(rawBody)
	if invalidMessage != "" {
		return invalidMessage, nil
	}
	if err := queries.LockUserMemory(ctx, userID); err != nil {
		return "", err
	}
	files, err := queries.ListMemoryFiles(ctx, userID)
	if err != nil {
		return "", err
	}

	switch input.Action {
	case "write":
		return executeWrite(ctx, queries, userID, files, input.Path, *input.Content)
	case "edit":
		return executeEdit(ctx, queries, userID, files, input.Path, *input.OldStr, input.NewStr)
	case "rename":
		return executeRename(ctx, queries, userID, files, input.OldPath, input.NewPath)
	case "delete":
		return executeDelete(ctx, queries, userID, files, input.Path)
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
		cleaned, err := normalizeWritableFilePath(input.Path)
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
		cleaned, err := normalizeWritableFilePath(input.Path)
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
		if oldCleaned == Directory || oldCleaned == RootPath {
			return writeInput{}, "Error: /memories and /memories/memory.md cannot be renamed"
		}
		if newCleaned == Directory || newCleaned == RootPath {
			return writeInput{}, "Error: cannot rename onto /memories or /memories/memory.md"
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
		if cleaned == Directory || cleaned == RootPath {
			return writeInput{}, "Error: /memories and /memories/memory.md cannot be deleted"
		}
		input.Path = cleaned
	default:
		return writeInput{}, "Error: action must be write, edit, rename, or delete"
	}
	return input, ""
}

// normalizeWritableFilePath 校验并归一单个可写文件路径，禁止把根目录 /memories 当成普通文件写入。
func normalizeWritableFilePath(rawPath string) (string, error) {
	cleaned, err := NormalizePath(rawPath)
	if err != nil {
		return "", err
	}
	if cleaned == Directory {
		return "", errors.New("path must be a file under /memories/")
	}
	return cleaned, nil
}

// executeWrite 创建新页面或全量覆写已有页面，保持隐式目录与文件路径互不冲突并执行单页字符上限检查。
func executeWrite(ctx context.Context, queries *database.Queries, userID uuid.UUID, files []database.ListMemoryFilesRow, filePath, content string) (string, error) {
	isFile, isDirectory := pathKind(files, filePath)
	if isDirectory {
		return "Error: path is an existing directory", nil
	}
	if !isFile && hasFileParent(files, filePath) {
		return "Error: path has an existing file as parent directory", nil
	}
	var oldContent string
	if isFile {
		existing, err := queries.GetMemoryFile(ctx, database.GetMemoryFileParams{UserID: userID, Path: filePath})
		if err != nil {
			return "", err
		}
		oldContent = existing
	}
	errMsg, warning := validateFileSize(filePath, oldContent, content, !isFile)
	if errMsg != "" {
		return errMsg, nil
	}
	if err := queries.UpsertMemoryFile(ctx, database.UpsertMemoryFileParams{
		UserID:  userID,
		Path:    filePath,
		Content: content,
	}); err != nil {
		return "", err
	}
	created := !isFile
	encoded, err := json.Marshal(writeResult{
		Action:   "write",
		Path:     filePath,
		Created:  &created,
		Chars:    utf8.RuneCountInString(content),
		MaxChars: MaxFileCharacters,
		Warning:  warning,
	})
	return string(encoded), err
}

// executeEdit 对已有页面做唯一片段替换，要求 old_str 恰好命中一次，避免误改多处或盲目覆写整页。
func executeEdit(ctx context.Context, queries *database.Queries, userID uuid.UUID, files []database.ListMemoryFilesRow, filePath, oldStr, newStr string) (string, error) {
	isFile, _ := pathKind(files, filePath)
	if !isFile {
		return "Error: memory file does not exist", nil
	}
	oldContent, err := queries.GetMemoryFile(ctx, database.GetMemoryFileParams{UserID: userID, Path: filePath})
	if err != nil {
		return "", err
	}
	count := strings.Count(oldContent, oldStr)
	if count == 0 {
		return fmt.Sprintf("Error: old_str not found in %s", filePath), nil
	}
	if count > 1 {
		return fmt.Sprintf("Error: old_str matched %d times in %s; include more surrounding context", count, filePath), nil
	}
	newContent := strings.Replace(oldContent, oldStr, newStr, 1)
	errMsg, warning := validateFileSize(filePath, oldContent, newContent, false)
	if errMsg != "" {
		return errMsg, nil
	}
	if err := queries.UpdateMemoryFile(ctx, database.UpdateMemoryFileParams{
		UserID:  userID,
		Path:    filePath,
		Content: newContent,
	}); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(writeResult{
		Action:   "edit",
		Path:     filePath,
		Chars:    utf8.RuneCountInString(newContent),
		MaxChars: MaxFileCharacters,
		Warning:  warning,
	})
	return string(encoded), err
}

// executeRename 重命名或移动单个文件或整个隐式目录，拒绝覆盖已有目标或移入自身子目录。
func executeRename(ctx context.Context, queries *database.Queries, userID uuid.UUID, files []database.ListMemoryFilesRow, oldPath, newPath string) (string, error) {
	oldFile, oldDirectory := pathKind(files, oldPath)
	if !oldFile && !oldDirectory {
		return "Error: source memory path does not exist", nil
	}
	newFile, newDirectory := pathKind(files, newPath)
	if newFile || newDirectory {
		return "Error: destination memory path already exists", nil
	}
	if strings.HasPrefix(newPath, oldPath+"/") || hasFileParent(files, newPath) {
		return "Error: destination is inside source or has an existing file as parent", nil
	}
	moved, err := queries.RenameMemoryPath(ctx, database.RenameMemoryPathParams{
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
		"moved_files": moved,
	})
	return string(encoded), err
}

// executeDelete 删除单个页面或递归删除整个隐式目录，保护根目录与根索引文件。
func executeDelete(ctx context.Context, queries *database.Queries, userID uuid.UUID, files []database.ListMemoryFilesRow, targetPath string) (string, error) {
	isFile, isDirectory := pathKind(files, targetPath)
	if !isFile && !isDirectory {
		return "Error: memory path does not exist", nil
	}
	deleted, err := queries.DeleteMemoryPath(ctx, database.DeleteMemoryPathParams{
		UserID: userID,
		Path:   targetPath,
	})
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(map[string]any{
		"action":        "delete",
		"path":          targetPath,
		"deleted_files": deleted,
	})
	return string(encoded), err
}

// validateFileSize 校验单个记忆文件是否超过字符上限：新建超限或使已有超限文件继续增大/不变时拒绝，
// 允许缩减存量超大文件以便逐步拆分；达到 80% 软提醒线或仍超限时返回提示。
func validateFileSize(filePath, oldContent, newContent string, isCreate bool) (string, string) {
	newRunes := utf8.RuneCountInString(newContent)
	oldRunes := utf8.RuneCountInString(oldContent)
	if newRunes > MaxFileCharacters {
		if isCreate {
			return fmt.Sprintf("Error: %s would be %d characters, exceeding the %d-character per-file limit. Split into smaller focused pages and link them from /memories/memory.md.", filePath, newRunes, MaxFileCharacters), ""
		}
		if newRunes >= oldRunes {
			return fmt.Sprintf("Error: %s would be %d characters (previously %d), exceeding the %d-character per-file limit. Move content into focused subpages first, then trim %s and update links in /memories/memory.md.", filePath, newRunes, oldRunes, MaxFileCharacters, filePath), ""
		}
		return "", fmt.Sprintf("%s is now %d/%d characters; continue splitting until it is under the limit.", filePath, newRunes, MaxFileCharacters)
	}
	if newRunes >= WarnFileCharacters {
		return "", fmt.Sprintf("%s is now %d/%d characters; consider splitting into focused subpages before it reaches the limit.", filePath, newRunes, MaxFileCharacters)
	}
	return "", ""
}

// pathKind 从文件清单识别文件与隐式目录，不单独持久化目录记录。
func pathKind(files []database.ListMemoryFilesRow, name string) (bool, bool) {
	for _, file := range files {
		if file.Path == name {
			return true, false
		}
		if strings.HasPrefix(file.Path, name+"/") {
			return false, true
		}
	}
	return false, false
}

// hasFileParent 阻止在已有文本文件下面创建或移动另一个文件，保持文件与目录语义一致。
func hasFileParent(files []database.ListMemoryFilesRow, name string) bool {
	for _, file := range files {
		if strings.HasPrefix(name, file.Path+"/") {
			return true
		}
	}
	return false
}
