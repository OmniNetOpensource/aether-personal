// 本文件实现请求后阶段的全工具渐进式披露：在单条或同轮聚合字符预算超限时，将完整输出落库 tool_outputs，
// 并生成写库即冻结的正向预览信封（含可选结构目录与头尾片段），护住前缀缓存且完整保留多模态图片与气泡。

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

const (
	// maxInlineToolOutputRunes 是单个工具调用直接内联进上下文的字符上限，超过则落库并改为按需读取。
	maxInlineToolOutputRunes = 10000
	// maxTurnInlineToolOutputRunes 是同一轮并行工具调用累计内联的字符上限，防止多路并发把上下文凑爆。
	maxTurnInlineToolOutputRunes = 32000

	spillHeadRunes        = 6000
	spillTailRunes        = 2000
	spillCompactHeadRunes = 2500
	spillCompactTailRunes = 500
	spillMaxOutlineRunes  = 1500
	spillMaxOutlineItems  = 30

	// compactJSONLineThreshold 控制合法 JSON 何时需要先美化换行再入库，避免单行十万字无法按行阅读。
	compactJSONLineThreshold = 1000
)

// cnHeadingPattern 匹配中文长文档、财报与公文中常见的章节标题行，用于为纯文本生成轻量目录。
var cnHeadingPattern = regexp.MustCompile(`^(第[一二三四五六七八九十百零0-9]+[章节部分篇条]|[一二三四五六七八九十]+、|（[一二三四五六七八九十0-9]+）)`)

// turnOutputBudget 统计同一轮并发工具调用已直接内联进上下文的字符数，以互斥锁串行裁决落库与否。
type turnOutputBudget struct {
	mu          sync.Mutex
	inlineRunes int
}

// decide 根据单条上限与本轮聚合上限裁决当前文本是否需要落库，以及是否改用更紧凑的预览窗口。
func (b *turnOutputBudget) decide(textRunes int, noSpill bool) (spill, compact bool) {
	if b == nil || noSpill {
		return false, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if textRunes > maxInlineToolOutputRunes {
		return true, b.inlineRunes >= maxTurnInlineToolOutputRunes
	}
	if b.inlineRunes+textRunes > maxTurnInlineToolOutputRunes {
		return true, true
	}
	b.inlineRunes += textRunes
	return false, false
}

// prepareToolResultMessage 在当前租约事务内组装 tool 消息载荷：超限时先把完整原文写入 tool_outputs，
// 再把冻结预览与 output_id 写入消息；多模态数组保留全部图片段，可见气泡工具保留 parts。
func (r *Runner) prepareToolResultMessage(ctx context.Context, queries *database.Queries, stepID uuid.UUID, call toolCall, resolved resolvedToolCall, result string, budget *turnOutputBudget) ([]byte, *string, bool, error) {
	noSpill := resolved.ok && resolved.tool.NoSpill
	trimmed := strings.TrimSpace(result)

	// 可见气泡工具（如 sandbox_send_file 或包含发文件的 run_code）同时兼容纯文本与多模态内容数组，不改动展示给用户的 parts。
	if resolved.ok && resolved.tool.UserVisibleParts && strings.HasPrefix(trimmed, "{") {
		var visible struct {
			Content json.RawMessage `json:"content"`
			Parts   json.RawMessage `json:"parts"`
		}
		if json.Unmarshal([]byte(trimmed), &visible) == nil && len(visible.Parts) > 0 && len(visible.Content) > 0 {
			var contentValue any
			var textContent string
			if json.Unmarshal(visible.Content, &textContent) == nil {
				spilled, err := r.maybeSpillText(ctx, queries, stepID, call.ID, resolved.name, textContent, noSpill, budget)
				if err != nil {
					return nil, nil, false, err
				}
				contentValue = spilled
			} else if resolved.tool.ContentArray {
				if items, ok := tools.ParseContentBlocks(visible.Content); ok {
					spilled, err := r.maybeSpillContentArray(ctx, queries, stepID, call.ID, resolved.name, items, string(visible.Content), noSpill, budget)
					if err != nil {
						return nil, nil, false, err
					}
					contentValue = spilled
				}
			}
			if contentValue != nil {
				sender := "main"
				encoded, err := json.Marshal(map[string]any{"role": "tool", "tool_call_id": call.ID, "content": contentValue, "parts": visible.Parts})
				return encoded, &sender, true, err
			}
		}
	}

	// 多模态数组工具只统计并按需折叠其中的 text 段，原样保留所有 image_url 等非文本段。
	if resolved.ok && resolved.tool.ContentArray {
		if items, ok := tools.ParseContentBlocks([]byte(trimmed)); ok {
			arrayContent, err := r.maybeSpillContentArray(ctx, queries, stepID, call.ID, resolved.name, items, trimmed, noSpill, budget)
			if err != nil {
				return nil, nil, false, err
			}
			encoded, err := json.Marshal(map[string]any{"role": "tool", "tool_call_id": call.ID, "content": arrayContent})
			return encoded, nil, false, err
		}
	}

	contentText, err := r.maybeSpillText(ctx, queries, stepID, call.ID, resolved.name, result, noSpill, budget)
	if err != nil {
		return nil, nil, false, err
	}
	encoded, err := json.Marshal(map[string]any{"role": "tool", "tool_call_id": call.ID, "content": contentText})
	return encoded, nil, false, err
}

// maybeSpillContentArray 检查多模态工具回执里的全部文本块总长度；超限时仅替换文本块，完整保留图片等非文本段。
func (r *Runner) maybeSpillContentArray(ctx context.Context, queries *database.Queries, stepID uuid.UUID, callID, toolName string, items []json.RawMessage, original string, noSpill bool, budget *turnOutputBudget) (any, error) {
	texts := make([]string, 0, len(items))
	nonText := make([]json.RawMessage, 0, len(items))
	for _, raw := range items {
		var block struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &block) == nil && block.Type == "text" {
			texts = append(texts, block.Text)
			continue
		}
		nonText = append(nonText, raw)
	}
	if len(texts) == 0 {
		return json.RawMessage(original), nil
	}
	combined := strings.Join(texts, "\n")
	spill, compact := budget.decide(utf8.RuneCountInString(combined), noSpill)
	if !spill {
		return json.RawMessage(original), nil
	}
	preview, err := r.spillTextToStore(ctx, queries, stepID, callID, toolName, combined, compact)
	if err != nil {
		return nil, err
	}
	rebuilt := make([]any, 0, len(nonText)+1)
	rebuilt = append(rebuilt, map[string]string{"type": "text", "text": preview})
	for _, item := range nonText {
		rebuilt = append(rebuilt, item)
	}
	return rebuilt, nil
}

// maybeSpillText 判断纯文本是否超过本条或本轮预算；未超限原样返回，超限时写入 tool_outputs 并返回冻结预览信封。
func (r *Runner) maybeSpillText(ctx context.Context, queries *database.Queries, stepID uuid.UUID, callID, toolName, text string, noSpill bool, budget *turnOutputBudget) (string, error) {
	spill, compact := budget.decide(utf8.RuneCountInString(text), noSpill)
	if !spill {
		return text, nil
	}
	return r.spillTextToStore(ctx, queries, stepID, callID, toolName, text, compact)
}

// spillTextToStore 规范化并落库完整原文，再组装冻结的预览信封返回给模型。
func (r *Runner) spillTextToStore(ctx context.Context, queries *database.Queries, stepID uuid.UUID, callID, toolName, raw string, compact bool) (string, error) {
	stored, kind := normalizeSpillContent(raw)
	outputID, err := queries.InsertToolOutput(ctx, database.InsertToolOutputParams{
		UserID:     r.userID,
		StepID:     &stepID,
		ToolCallID: callID,
		ToolName:   toolName,
		Content:    stored,
	})
	if err != nil {
		return "", err
	}
	return buildSpillEnvelope(outputID, stored, kind, strings.HasPrefix(strings.TrimSpace(raw), "Error:"), compact), nil
}

// normalizeSpillContent 统一换行并在遇到单行压缩 JSON 时先格式化，确保按行切片和正则定位始终可用。
func normalizeSpillContent(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		if hasLongLine(trimmed, compactJSONLineThreshold) {
			var indented bytes.Buffer
			if json.Indent(&indented, []byte(trimmed), "", "  ") == nil {
				return indented.String(), "json"
			}
		}
		return strings.ReplaceAll(trimmed, "\r\n", "\n"), "json"
	}
	return strings.ReplaceAll(raw, "\r\n", "\n"), "text"
}

// hasLongLine 判断文本中是否存在超过指定字符数的超长单行。
func hasLongLine(text string, threshold int) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if utf8.RuneCountInString(line) > threshold {
			return true
		}
	}
	return false
}

// buildSpillEnvelope 拼装冻结的预览信封：写明执行成功/大报错状态、output_id、结构目录及头尾片段。
func buildSpillEnvelope(outputID uuid.UUID, stored, kind string, isError, compact bool) string {
	lines := strings.Split(stored, "\n")
	totalRunes := utf8.RuneCountInString(stored)
	headLimit, tailLimit := spillHeadRunes, spillTailRunes
	if compact {
		headLimit, tailLimit = spillCompactHeadRunes, spillCompactTailRunes
	}

	var b strings.Builder
	if isError {
		fmt.Fprintf(&b, "Tool returned a large error output, saved as output_id=%s (%d chars, %d lines, %s).\n", outputID, totalRunes, len(lines), kind)
	} else {
		fmt.Fprintf(&b, "Tool succeeded. Full output saved as output_id=%s (%d chars, %d lines, %s).\n", outputID, totalRunes, len(lines), kind)
	}
	fmt.Fprintf(&b, "Use read_tool_output(output_id=%q, ...) with queries (ranked search), pattern (regex), or start_line/end_line (slice) to inspect specific sections.", outputID)

	if outline := buildSpillOutline(stored, kind, lines); outline != "" {
		b.WriteString("\n\n[Outline]\n")
		b.WriteString(outline)
	}

	headText, headEnd := sliceHeadLines(lines, headLimit)
	fmt.Fprintf(&b, "\n\n[Head preview (lines 1-%d of %d)]\n", headEnd, len(lines))
	b.WriteString(headText)

	if tailText, tailStart := sliceTailLines(lines, headEnd, tailLimit); tailText != "" {
		fmt.Fprintf(&b, "\n\n[Tail preview (lines %d-%d of %d)]\n", tailStart, len(lines), len(lines))
		b.WriteString(tailText)
	}
	return b.String()
}

// buildSpillOutline 为文本提取带行号的章节目录，为 JSON 提取顶层键和数组元素结构，减少模型盲搜。
func buildSpillOutline(stored, kind string, lines []string) string {
	if kind == "json" {
		return buildJSONOutline(stored)
	}
	var entries []string
	usedRunes := 0
	for index, line := range lines {
		heading := strings.TrimSpace(line)
		if heading == "" || !isOutlineHeading(heading) {
			continue
		}
		if utf8.RuneCountInString(heading) > 100 {
			continue
		}
		entry := fmt.Sprintf("L%d: %s", index+1, heading)
		entryRunes := utf8.RuneCountInString(entry) + 1
		if len(entries) >= spillMaxOutlineItems || usedRunes+entryRunes > spillMaxOutlineRunes {
			entries = append(entries, "... (more headings omitted)")
			break
		}
		entries = append(entries, entry)
		usedRunes += entryRunes
	}
	return strings.Join(entries, "\n")
}

// isOutlineHeading 判断一行文本是否为 Markdown 标题或中文公文/财报章节标题。
func isOutlineHeading(trimmed string) bool {
	if strings.HasPrefix(trimmed, "#") {
		hashes := 0
		for hashes < len(trimmed) && trimmed[hashes] == '#' {
			hashes++
		}
		return hashes >= 1 && hashes <= 4 && len(trimmed) > hashes && trimmed[hashes] == ' '
	}
	return cnHeadingPattern.MatchString(trimmed)
}

// buildJSONOutline 概要描述 JSON 的顶层结构与数组长度，帮助模型决定正则字段名或切片范围。
func buildJSONOutline(stored string) string {
	var parsed any
	if json.Unmarshal([]byte(stored), &parsed) != nil {
		return ""
	}
	switch root := parsed.(type) {
	case map[string]any:
		keys := make([]string, 0, len(root))
		for k := range root {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var lines []string
		used := 0
		for _, key := range keys {
			line := fmt.Sprintf("- %s: %s", key, describeJSONValue(root[key]))
			cost := utf8.RuneCountInString(line) + 1
			if len(lines) >= spillMaxOutlineItems || used+cost > spillMaxOutlineRunes {
				lines = append(lines, fmt.Sprintf("... (%d total top-level keys)", len(keys)))
				break
			}
			lines = append(lines, line)
			used += cost
		}
		return strings.Join(lines, "\n")
	case []any:
		return fmt.Sprintf("root: %s", describeJSONValue(root))
	default:
		return ""
	}
}

// describeJSONValue 生成单个 JSON 字段值的紧凑类型摘要（含数组长度及首元素对象字段名）。
func describeJSONValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case string:
		return fmt.Sprintf("string (%d chars)", utf8.RuneCountInString(v))
	case []any:
		if len(v) == 0 {
			return "array[0]"
		}
		if first, ok := v[0].(map[string]any); ok {
			keys := sortedMapKeys(first, 8)
			return fmt.Sprintf("array[%d] of object{%s}", len(v), strings.Join(keys, ", "))
		}
		return fmt.Sprintf("array[%d] of %s", len(v), describeJSONValue(v[0]))
	case map[string]any:
		keys := sortedMapKeys(v, 8)
		return fmt.Sprintf("object{%s}", strings.Join(keys, ", "))
	default:
		return "unknown"
	}
}

// sortedMapKeys 返回按字典序排列的前 limit 个键名；超出时附上总数提示。
func sortedMapKeys(m map[string]any, limit int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > limit {
		return append(keys[:limit], fmt.Sprintf("+%d more", len(keys)-limit))
	}
	return keys
}

// sliceHeadLines 从第 1 行起按字符预算切出开头预览，单行超预算时按 rune 截断避免越界。
func sliceHeadLines(lines []string, limit int) (string, int) {
	var b strings.Builder
	used := 0
	endLine := 0
	for index, line := range lines {
		lineRunes := utf8.RuneCountInString(line)
		add := lineRunes
		if index > 0 {
			add++
		}
		if used+add > limit {
			if index == 0 {
				b.WriteString(takePrefixRunes(line, limit))
				b.WriteString("...")
				return b.String(), 1
			}
			break
		}
		if index > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		used += add
		endLine = index + 1
	}
	return b.String(), max(endLine, 1)
}

// sliceTailLines 从末尾往前按字符预算切出尾部预览，跳过已包含在开头预览中的行。
func sliceTailLines(lines []string, headEnd, limit int) (string, int) {
	if headEnd >= len(lines) || limit <= 0 {
		return "", 0
	}
	startIdx := len(lines)
	used := 0
	for index := len(lines) - 1; index >= headEnd; index-- {
		lineRunes := utf8.RuneCountInString(lines[index])
		add := lineRunes
		if startIdx < len(lines) {
			add++
		}
		if used+add > limit {
			if startIdx == len(lines) {
				return "..." + takeSuffixRunes(lines[index], limit), index + 1
			}
			break
		}
		used += add
		startIdx = index
	}
	if startIdx >= len(lines) {
		return "", 0
	}
	return strings.Join(lines[startIdx:], "\n"), startIdx + 1
}

// takePrefixRunes 安全截取字符串前 n 个 UTF-8 字符，不会切坏多字节字符。
func takePrefixRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for index := range s {
		if count == n {
			return s[:index]
		}
		count++
	}
	return s
}

// takeSuffixRunes 安全截取字符串最后 n 个 UTF-8 字符。
func takeSuffixRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[len(runes)-n:])
}
