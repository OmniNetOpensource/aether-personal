// 本文件实现用户私有 /wiki 个人知识库的路径校验与事务内在线追加引擎（append-only），并集中维护单页容量常量；
// 全量整理、抽象、改写、拆分、删除与 /wiki/index.md 总索引维护统一由本机定时 Dreaming 完成。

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
// MaxPageCharacters 与 WarnPageCharacters 同时供在线追加校验与管理看板容量展示。
const (
	Directory          = "/wiki"
	IndexPath          = "/wiki/index.md"
	MaxPageCharacters  = 12000
	WarnPageCharacters = 9600
)

// appendInput 描述一次在线个人 Wiki 追加请求；仅允许 append 动作，避免模型误传覆写或删除字段。
type appendInput struct {
	Action  string  `json:"action"`
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

// appendResult 描述在线追加成功后的结构化回执，帮助主代理及时掌握单页字符占比。
type appendResult struct {
	Action   string `json:"action"`
	Path     string `json:"path"`
	Created  bool   `json:"created"`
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

// AppendInTx 沿用调用方事务，在用户 Wiki 事务锁内向目标专题子页执行追加（不存在时新建，已存在时末尾追加，不修改原有正文）。
// 业务参数或权限错误以 "Error: ..." 字符串返回（error 为 nil），供 HTTP 层映射到 400 并释放幂等占位。
func AppendInTx(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawBody []byte) (string, error) {
	input, invalidMessage := parseAppendInput(rawBody)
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

	isPage, isDirectory := pathKind(pages, input.Path)
	if isDirectory {
		return "Error: path is an existing directory", nil
	}
	if !isPage && hasPageParent(pages, input.Path) {
		return "Error: path has an existing page as parent directory", nil
	}

	var oldContent string
	if isPage {
		existing, err := queries.GetWikiPage(ctx, database.GetWikiPageParams{UserID: userID, Path: input.Path})
		if err != nil {
			return "", err
		}
		oldContent = existing
	}

	newContent := joinAppendedContent(oldContent, *input.Content)
	errMsg, warning := validateAppendSize(input.Path, newContent)
	if errMsg != "" {
		return errMsg, nil
	}
	if err := queries.UpsertWikiPage(ctx, database.UpsertWikiPageParams{
		UserID:  userID,
		Path:    input.Path,
		Content: newContent,
	}); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(appendResult{
		Action:   "append",
		Path:     input.Path,
		Created:  !isPage,
		Chars:    utf8.RuneCountInString(newContent),
		MaxChars: MaxPageCharacters,
		Warning:  warning,
	})
	return string(encoded), err
}

// parseAppendInput 严格解码并校验在线追加请求：拒绝未知字段与非 append 动作，禁止写入 /wiki 根目录或 /wiki/index.md。
func parseAppendInput(rawBody []byte) (appendInput, string) {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return appendInput{}, "Error: request body must be a JSON object"
	}
	var input appendInput
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return appendInput{}, "Error: invalid request body (only append with path and content is supported online): " + err.Error()
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return appendInput{}, "Error: request body must contain one JSON object"
	}

	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action != "" && action != "append" {
		return appendInput{}, "Error: /wiki only supports action=\"append\" online; rewriting, renaming, and deleting are handled by offline Dreaming"
	}
	cleaned, err := normalizeAppendablePagePath(input.Path)
	if err != nil {
		return appendInput{}, "Error: " + err.Error()
	}
	if input.Content == nil || strings.TrimSpace(*input.Content) == "" {
		return appendInput{}, "Error: content must be a non-empty string for append"
	}
	if strings.ContainsRune(*input.Content, 0) {
		return appendInput{}, "Error: content cannot contain null bytes"
	}
	input.Action = "append"
	input.Path = cleaned
	return input, ""
}

// normalizeAppendablePagePath 校验并归一允许在线追加的专题子页路径，保护根目录 /wiki 与由离线 Dreaming 维护的总索引 /wiki/index.md。
func normalizeAppendablePagePath(rawPath string) (string, error) {
	cleaned, err := NormalizePath(rawPath)
	if err != nil {
		return "", err
	}
	if cleaned == Directory {
		return "", errors.New("path must be a topic subpage under /wiki/")
	}
	if cleaned == IndexPath || strings.HasPrefix(cleaned, IndexPath+"/") {
		return "", errors.New("/wiki/index.md is maintained by offline Dreaming; append to a topic subpage under /wiki/ instead")
	}
	return cleaned, nil
}

// joinAppendedContent 将新增片段以干净的段落分隔拼接到原页面末尾，保留原有正文一字不改。
func joinAppendedContent(oldContent, addition string) string {
	cleanedAddition := strings.TrimLeft(addition, "\n")
	if strings.TrimSpace(oldContent) == "" {
		return cleanedAddition
	}
	switch {
	case strings.HasSuffix(oldContent, "\n\n"):
		return oldContent + cleanedAddition
	case strings.HasSuffix(oldContent, "\n"):
		return oldContent + "\n" + cleanedAddition
	default:
		return oldContent + "\n\n" + cleanedAddition
	}
}

// validateAppendSize 校验追加后的页面是否超过单页字符上限；达到 80% 软提醒线时返回提示。
func validateAppendSize(pagePath, newContent string) (string, string) {
	newRunes := utf8.RuneCountInString(newContent)
	if newRunes > MaxPageCharacters {
		return fmt.Sprintf("Error: %s would be %d characters, exceeding the %d-character per-page limit. Append to a more focused subpage under /wiki/ instead.", pagePath, newRunes, MaxPageCharacters), ""
	}
	if newRunes >= WarnPageCharacters {
		return "", fmt.Sprintf("%s is now %d/%d characters; append new notes to a more focused subpage until offline Dreaming splits it.", pagePath, newRunes, MaxPageCharacters)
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

// hasPageParent 阻止在已有页面下面创建另一个页面，保持页面与目录语义一致。
func hasPageParent(pages []database.ListWikiPagesRow, name string) bool {
	for _, page := range pages {
		if strings.HasPrefix(name, page.Path+"/") {
			return true
		}
	}
	return false
}
