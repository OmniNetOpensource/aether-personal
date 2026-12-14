// 本文件实现主代理使用的只读记忆查询引擎：在 PostgreSQL 的用户私有 /memories 命名空间中按路径列出目录或读取完整正文。

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// 根目录、根文件与单文件容量参考常量：路径仅映射数据库记录，不访问宿主机文件系统。
// MaxFileCharacters 与 WarnFileCharacters 供管理看板展示单文件容量占比。
const (
	memoryDirectory    = "/memories"
	memoryRootPath     = "/memories/memory.md"
	MaxFileCharacters  = 12000
	WarnFileCharacters = 9600
)

// ToolName 与 ToolDescription 定义只读 memory 工具的协议名称与面向模型的调用说明。
const (
	ToolName        = "memory"
	ToolDescription = "Read this user's private read-only /memories files (long-term distilled user context, preferences, relationships, recurring patterns, and active multi-week threads maintained by the daily_memory schedule from past conversations). Pass path to read a file in full or list a directory up to two levels deep; omit path to read /memories/memory.md. No memory is loaded automatically—read /memories/memory.md first when stored background or prior agreements would help, then read only the relevant linked files. Skip unnecessary reads. All paths must stay under /memories."
)

// readInput 描述一次只读记忆查询参数；同时显式捕获模型可能误传的写命令与写字段，以便直接返回清晰的只读拒绝提示。
type readInput struct {
	Path       string          `json:"path"`
	Command    string          `json:"command"`
	FileText   json.RawMessage `json:"file_text"`
	OldStr     json.RawMessage `json:"old_str"`
	NewStr     json.RawMessage `json:"new_str"`
	InsertLine json.RawMessage `json:"insert_line"`
	Content    json.RawMessage `json:"content"`
}

// isWriteAttempt 判断工具入参是否包含非只读 command 或写入类字段。
func (in readInput) isWriteAttempt() bool {
	cmd := strings.ToLower(strings.TrimSpace(in.Command))
	if cmd != "" && cmd != "view" && cmd != "read" && cmd != "list" {
		return true
	}
	for _, field := range []json.RawMessage{in.FileText, in.OldStr, in.NewStr, in.InsertLine, in.Content} {
		trimmed := strings.TrimSpace(string(field))
		if trimmed != "" && trimmed != "null" {
			return true
		}
	}
	return false
}

// ReadInTx 沿用调用方已开启的事务执行只读记忆查询，不产生写锁或隐式初始化写入。
func ReadInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
	targetPath, invalidMessage := parseReadPath(arguments)
	if invalidMessage != "" {
		return invalidMessage, nil
	}
	files, err := queries.ListMemoryFiles(ctx, userID)
	if err != nil {
		return "", err
	}
	if len(files) == 0 && (targetPath == memoryDirectory || targetPath == memoryRootPath) {
		return "No memory files stored yet.", nil
	}
	isFile, isDirectory := pathKind(files, targetPath)
	if isFile {
		content, err := queries.GetMemoryFile(ctx, database.GetMemoryFileParams{UserID: userID, Path: targetPath})
		if err != nil {
			return "", err
		}
		return content, nil
	}
	if isDirectory {
		return viewDirectory(targetPath, files), nil
	}
	return "Error: memory path does not exist", nil
}

// parseReadPath 解析工具 JSON 参数并校验逻辑路径，拒绝写入尝试、目录穿越或越出 /memories 的路径。
func parseReadPath(arguments string) (string, string) {
	var input readInput
	if strings.TrimSpace(arguments) != "" {
		if err := json.Unmarshal([]byte(arguments), &input); err != nil {
			return "", "Error: memory arguments must be valid JSON"
		}
	}
	if input.isWriteAttempt() {
		return "", "Error: /memories is read-only and distilled by the daily_memory schedule; write commands are not supported. Do not retry writing."
	}
	rawPath := strings.TrimSpace(input.Path)
	if rawPath == "" {
		return memoryRootPath, ""
	}
	cleaned, err := normalizePath(rawPath)
	if err != nil {
		return "", "Error: " + err.Error()
	}
	return cleaned, ""
}

// normalizePath 归一用户私有逻辑路径，拒绝父目录跳转、反斜杠及编码后的跳转写法。
func normalizePath(value string) (string, error) {
	decoded, err := url.PathUnescape(value)
	if err != nil || strings.ContainsAny(decoded, "\\\x00") {
		return "", errors.New("invalid memory path")
	}
	if slices.Contains(strings.Split(decoded, "/"), "..") {
		return "", errors.New("memory paths cannot traverse parent directories")
	}
	cleaned := path.Clean(value)
	if cleaned != memoryDirectory && !strings.HasPrefix(cleaned, memoryDirectory+"/") {
		return "", errors.New("memory paths must stay under /memories")
	}
	return cleaned, nil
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

// viewDirectory 以最多两层展示文件与隐式目录及其总字节数，供主代理浏览可用主题。
func viewDirectory(name string, files []database.ListMemoryFilesRow) string {
	entries := map[string]int64{}
	for _, file := range files {
		relative, found := strings.CutPrefix(file.Path, name+"/")
		if !found {
			continue
		}
		parts := strings.Split(relative, "/")
		if len(parts) <= 2 {
			entries[file.Path] = file.Bytes
		}
		for depth := 1; depth <= min(2, len(parts)-1); depth++ {
			entries[name+"/"+strings.Join(parts[:depth], "/")+"/"] += file.Bytes
		}
	}
	names := make([]string, 0, len(entries))
	for entry := range entries {
		names = append(names, entry)
	}
	slices.Sort(names)
	var result strings.Builder
	fmt.Fprintf(&result, "Files and directories up to 2 levels deep in %s:\n", name)
	for _, entry := range names {
		fmt.Fprintf(&result, "%d B\t%s\n", entries[entry], entry)
	}
	return result.String()
}
