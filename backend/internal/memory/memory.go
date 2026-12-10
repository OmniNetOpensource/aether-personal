// 本文件实现主代理使用的记忆文件引擎：在 PostgreSQL 的用户私有 /memories 命名空间中按事务锁串行执行六个文件命令。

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
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// 根目录与根文件是固定逻辑名称，路径只映射数据库记录，不访问宿主机文件系统。
// maxMemoryFileCharacters 限制单个记忆文件的最大字符数，避免单次读取撑爆上下文；warnMemoryFileCharacters 为 80% 软提醒线。
const (
	memoryDirectory          = "/memories"
	memoryRootPath           = "/memories/memory.md"
	maxMemoryFileCharacters  = 8000
	warnMemoryFileCharacters = 6400
)

// ToolName 与 ToolDescription 定义单一 memory 工具的协议名称和面向模型的调用说明。
const (
	ToolName        = "memory"
	ToolDescription = "Maintain persistent text files in this user's private /memories namespace. Commands: view lists a directory up to two levels deep or reads a file in full with 1-based line numbers; create writes a new file and refuses an existing path; str_replace replaces exactly one occurrence of old_str (omit new_str to remove it); insert inserts insert_text after insert_line (0 means before the first line); delete removes a file or directory recursively; rename moves a file or directory without overwriting. Directories are implicit. /memories/memory.md is the editable permanent root containing concise core agreements and topic links. Keep every file focused and within 8,000 characters; when a topic grows large, split it into finer subtopic files (e.g. /memories/topics/personal-life/health.md) and update links in /memories/memory.md. No root or topic content is loaded automatically. When stored preferences, prior agreements or project context would help, view /memories/memory.md first, then read only the relevant linked topics. Skip unnecessary memory reads. Read before editing and maintain root links yourself when creating, renaming or deleting topics. The root directory and root file cannot be deleted or renamed. All paths must stay within /memories. Files are text, backed by PostgreSQL, not the host filesystem."
)

// commandInput 表达一次记忆文件操作；指针字段区分必填缺失与允许的空字符串或第 0 行插入。
type commandInput struct {
	Command    string  `json:"command"`
	Path       string  `json:"path"`
	FileText   *string `json:"file_text"`
	OldStr     *string `json:"old_str"`
	NewStr     string  `json:"new_str"`
	InsertLine *int    `json:"insert_line"`
	InsertText *string `json:"insert_text"`
	OldPath    string  `json:"old_path"`
	NewPath    string  `json:"new_path"`
}

// ExecuteInTx 沿用调用方已开启的事务执行一条命令，并在事务内加用户记忆锁，避免并发覆盖。
func ExecuteInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
	input, invalidMessage := parseCommand(arguments)
	if invalidMessage != "" {
		return invalidMessage, nil
	}
	return executeParsedInTx(ctx, queries, userID, input)
}

// parseCommand 在接触数据库前先校验 JSON、命令名与逻辑路径，阻止越界或非法参数触发根初始化。
func parseCommand(arguments string) (commandInput, string) {
	var input commandInput
	if err := json.Unmarshal([]byte(arguments), &input); err != nil {
		return commandInput{}, "Error: memory arguments must be valid JSON"
	}
	var err error
	switch input.Command {
	case "view", "create", "str_replace", "insert", "delete":
		input.Path, err = normalizePath(input.Path)
	case "rename":
		input.OldPath, err = normalizePath(input.OldPath)
		if err == nil {
			input.NewPath, err = normalizePath(input.NewPath)
		}
	default:
		return commandInput{}, "Error: unknown memory command"
	}
	if err != nil {
		return commandInput{}, "Error: " + err.Error()
	}
	return input, ""
}

// executeParsedInTx 在活跃事务内先获取按用户维度的记忆咨询锁，再完成根初始化与具体文件读写。
func executeParsedInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, input commandInput) (string, error) {
	if err := queries.LockUserMemory(ctx, userID); err != nil {
		return "", err
	}
	if err := queries.EnsureMemoryRoot(ctx, userID); err != nil {
		return "", err
	}
	files, err := queries.ListMemoryFiles(ctx, userID)
	if err != nil {
		return "", err
	}
	isFile, isDirectory := pathKind(files, input.Path)
	switch input.Command {
	case "view":
		if isFile {
			content, err := queries.GetMemoryFile(ctx, database.GetMemoryFileParams{UserID: userID, Path: input.Path})
			if err != nil {
				return "", err
			}
			return viewFile(input.Path, content), nil
		}
		if isDirectory {
			return viewDirectory(input.Path, files), nil
		}
		return "Error: memory path does not exist", nil
	case "create":
		if input.FileText == nil {
			return "Error: file_text is required", nil
		}
		if isFile || isDirectory {
			return "Error: memory path already exists", nil
		}
		if hasFileParent(files, input.Path) {
			return "Error: a parent path is a file", nil
		}
		errMsg, note := validateFileSize(input.Path, "", *input.FileText, true)
		if errMsg != "" {
			return errMsg, nil
		}
		err := queries.CreateMemoryFile(ctx, database.CreateMemoryFileParams{UserID: userID, Path: input.Path, Content: *input.FileText})
		return "File created successfully at: " + input.Path + note, err
	case "str_replace", "insert":
		if !isFile {
			return "Error: memory file does not exist", nil
		}
		oldContent, err := queries.GetMemoryFile(ctx, database.GetMemoryFileParams{UserID: userID, Path: input.Path})
		if err != nil {
			return "", err
		}
		content := oldContent
		// 精确替换拒绝未匹配和重复匹配，插入按刚读到的行号进行；不裁剪 Markdown 正文。
		if input.Command == "str_replace" {
			if input.OldStr == nil || *input.OldStr == "" {
				return "Error: a nonempty old_str is required", nil
			}
			if count := strings.Count(content, *input.OldStr); count != 1 {
				return fmt.Sprintf("Error: old_str must match exactly once; found %d occurrences. View the file and choose unique text.", count), nil
			}
			content = strings.Replace(content, *input.OldStr, input.NewStr, 1)
		} else {
			lines := splitLines(content)
			if input.InsertLine == nil || *input.InsertLine < 0 || *input.InsertLine > len(lines) || input.InsertText == nil {
				return fmt.Sprintf("Error: insert_text and insert_line between 0 and %d are required", len(lines)), nil
			}
			if *input.InsertText != "" {
				offset := len(strings.Join(lines[:*input.InsertLine], ""))
				before, after, inserted := content[:offset], content[offset:], *input.InsertText
				if before != "" && !strings.HasSuffix(before, "\n") {
					before += "\n"
				}
				if after != "" && !strings.HasSuffix(inserted, "\n") {
					inserted += "\n"
				}
				content = before + inserted + after
			}
		}
		errMsg, note := validateFileSize(input.Path, oldContent, content, false)
		if errMsg != "" {
			return errMsg, nil
		}
		err = queries.UpdateMemoryFile(ctx, database.UpdateMemoryFileParams{UserID: userID, Path: input.Path, Content: content})
		return "The memory file has been edited: " + input.Path + note, err
	case "delete":
		if input.Path == memoryDirectory || input.Path == memoryRootPath {
			return "Error: edit the permanent memory.md root instead of deleting it", nil
		}
		if !isFile && !isDirectory {
			return "Error: memory path does not exist", nil
		}
		err := queries.DeleteMemoryPath(ctx, database.DeleteMemoryPathParams{UserID: userID, Path: input.Path})
		return "Successfully deleted " + input.Path, err
	case "rename":
		if input.OldPath == memoryDirectory || input.OldPath == memoryRootPath {
			return "Error: the memory root cannot be renamed", nil
		}
		oldFile, oldDirectory := pathKind(files, input.OldPath)
		if !oldFile && !oldDirectory {
			return "Error: memory source path does not exist", nil
		}
		newFile, newDirectory := pathKind(files, input.NewPath)
		if newFile || newDirectory {
			return "Error: memory destination already exists", nil
		}
		if strings.HasPrefix(input.NewPath, input.OldPath+"/") || hasFileParent(files, input.NewPath) {
			return "Error: destination is inside the source or has a file parent", nil
		}
		err := queries.RenameMemoryPath(ctx, database.RenameMemoryPathParams{UserID: userID, OldPath: input.OldPath, NewPath: input.NewPath})
		return fmt.Sprintf("Successfully renamed %s to %s", input.OldPath, input.NewPath), err
	}
	return "", nil
}

// validateFileSize 校验单个记忆文件是否超过字符上限：新建超限或使已有超限文件继续增大/不变时拒绝，
// 允许缩减存量超大文件以便逐步拆分；达到 80% 软提醒线或仍超限时返回提示。
func validateFileSize(filePath, oldContent, newContent string, isCreate bool) (string, string) {
	newRunes := utf8.RuneCountInString(newContent)
	oldRunes := utf8.RuneCountInString(oldContent)
	if newRunes > maxMemoryFileCharacters {
		if isCreate {
			return fmt.Sprintf("Error: %s would be %d characters, exceeding the %d-character per-file limit. Split into smaller focused topic files (e.g. under /memories/topics/...) and link them from /memories/memory.md.", filePath, newRunes, maxMemoryFileCharacters), ""
		}
		if newRunes >= oldRunes {
			return fmt.Sprintf("Error: %s would be %d characters (previously %d), exceeding the %d-character per-file limit. Move content into focused subtopic files first, then trim %s and update links in /memories/memory.md.", filePath, newRunes, oldRunes, maxMemoryFileCharacters, filePath), ""
		}
		return "", fmt.Sprintf(" Note: %s is now %d/%d characters; continue splitting until it is under the limit.", filePath, newRunes, maxMemoryFileCharacters)
	}
	if newRunes >= warnMemoryFileCharacters {
		return "", fmt.Sprintf(" Note: %s is now %d/%d characters; consider splitting into focused subtopic files before it reaches the limit.", filePath, newRunes, maxMemoryFileCharacters)
	}
	return "", ""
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

// hasFileParent 阻止在文本文件下面创建或移动另一个文件，保持文件与目录语义一致。
func hasFileParent(files []database.ListMemoryFilesRow, name string) bool {
	for _, file := range files {
		if strings.HasPrefix(name, file.Path+"/") {
			return true
		}
	}
	return false
}

// splitLines 保留每行原始换行符，供查看与插入共用；末尾换行不额外算一行。
func splitLines(content string) []string {
	lines := strings.SplitAfter(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// viewFile 按 1 起算的行号返回完整记忆文件正文；单文件写入已受字符上限约束，不再分页截断。
func viewFile(name, content string) string {
	lines := splitLines(content)
	var result strings.Builder
	fmt.Fprintf(&result, "Here's the content of %s with line numbers:\n", name)
	for index, lineContent := range lines {
		line := fmt.Sprintf("%6d\t%s", index+1, lineContent)
		if !strings.HasSuffix(line, "\n") {
			line += "\n"
		}
		result.WriteString(line)
	}
	return result.String()
}

// viewDirectory 以最多两层展示文件与隐式目录及其总字节数，不生成或重写根正文。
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
