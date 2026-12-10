// 本文件实现 read_tool_output 工具：按 output_id 只读查询已落库 tool_outputs 的大工具输出，
// 支持多关键词相关性段落排序（queries）、RE2 正则上下文定位（pattern）以及行号切片/末尾读取（start_line/end_line）。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// readToolOutputMaxRunes 限制单次 read_tool_output 返回的字符上限，确保低于全局折叠阈值且不撑爆上下文。
	readToolOutputMaxRunes = 12000
	// readToolOutputMaxQueries 限制单次多词相关性检索最多传入的关键词个数。
	readToolOutputMaxQueries = 10
	// readToolOutputParagraphRunes 是相关性检索时无空行长文的自动切块目标大小。
	readToolOutputParagraphRunes = 800
	// readToolOutputMaxParagraphRenderRunes 防止单个极长段落占满整次返回预算。
	readToolOutputMaxParagraphRenderRunes = 2500
	// readToolOutputPatternContextLines 是正则命中行前后附带的上下文行数。
	readToolOutputPatternContextLines = 3
	// readToolOutputMaxPatternWindows 限制单次正则搜索最多返回的连续上下文窗口数。
	readToolOutputMaxPatternWindows = 20
	// readToolOutputLongLineThreshold 是单行触发居中切片保护的长度阈值。
	readToolOutputLongLineThreshold = 600
	// readToolOutputLongLineRadius 是超长单行居中切片时在命中位置左右各保留的字符半径。
	readToolOutputLongLineRadius = 300
)

// readToolOutputCNHeading 匹配中文长文档章节头，供相关性检索标注段落所属章节。
var readToolOutputCNHeading = regexp.MustCompile(`^(第[一二三四五六七八九十百零0-9]+[章节部分篇条]|[一二三四五六七八九十]+、|（[一二三四五六七八九十0-9]+）)`)

// readToolOutputTool 登记 read_tool_output：只读点查 tool_outputs 且自带长度上限，豁免二次落盘防递归。
var readToolOutputTool = Tool{
	Name:       "read_tool_output",
	StatusText: "正在读取工具结果",
	Definition: functionDefinition(
		"read_tool_output",
		"Read or search a large tool output previously saved as output_id. Supports three modes (max ~12,000 chars per call): (1) Ranked paragraph search via queries (OR keywords, ranked by multi-term coverage and relevance—best for long articles/reports); (2) Exact regex search via pattern (case-insensitive RE2, returns matching lines with +-3 context lines; pair with start_line to continue scanning); (3) Line-range read via start_line/end_line (1-based; negative start_line such as -80 reads the last N lines like tail). Do not pass both queries and pattern in the same call.",
		toolParams{
			Properties: map[string]toolParam{
				"output_id": {
					Type:        "string",
					Description: "UUID of the saved tool output from the truncation notice.",
				},
				"queries": {
					Type:        "array",
					Items:       &toolParam{Type: "string"},
					Description: "Keywords for relevance-ranked paragraph search (OR matching, up to 10 terms). Best for finding key sections in long documents when a single term appears many times.",
				},
				"pattern": {
					Type:        "string",
					Description: "Case-insensitive RE2 regex to locate exact strings, numbers, identifiers, or error lines. Returns matching lines with +-3 lines of context.",
				},
				"start_line": {
					Type:        "integer",
					Description: "1-based starting line number for line-range read (default 1) or to resume pattern search from a later line. Negative value (e.g. -80) reads the last N lines in line-range mode.",
				},
				"end_line": {
					Type:        "integer",
					Description: "1-based inclusive ending line number for line-range read. Ignored when queries or pattern is set; automatically capped at ~12,000 chars per call.",
				},
			},
			Required: []string{"output_id"},
		},
	),
	OutsideTransaction: true,
	NoSpill:            true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return executeReadToolOutput(ctx, deps, userID, arguments)
	},
}

// readToolOutputInput 保存校验完成后的 read_tool_output 请求参数。
type readToolOutputInput struct {
	OutputID  uuid.UUID
	Queries   []string
	Pattern   string
	StartLine *int
	EndLine   *int
}

// parseReadToolOutputInput 严格解析并校验参数，出错时返回可读错误文本交还模型修正。
func parseReadToolOutputInput(arguments string) (readToolOutputInput, string) {
	var raw struct {
		OutputID  string   `json:"output_id"`
		Queries   []string `json:"queries"`
		Pattern   string   `json:"pattern"`
		StartLine *int     `json:"start_line"`
		EndLine   *int     `json:"end_line"`
	}
	if err := decodeArguments(json.RawMessage(arguments), &raw); err != nil {
		return readToolOutputInput{}, "Error: " + err.Error()
	}
	outputID, err := uuid.Parse(strings.TrimSpace(raw.OutputID))
	if err != nil {
		return readToolOutputInput{}, "Error: output_id must be a valid UUID"
	}
	pattern := strings.TrimSpace(raw.Pattern)
	var queries []string
	if raw.Queries != nil {
		seen := make(map[string]bool, len(raw.Queries))
		for _, item := range raw.Queries {
			term := strings.TrimSpace(item)
			if term == "" {
				continue
			}
			key := strings.ToLower(term)
			if seen[key] {
				continue
			}
			seen[key] = true
			queries = append(queries, term)
		}
		if len(queries) == 0 {
			return readToolOutputInput{}, "Error: queries must contain at least one non-empty keyword"
		}
		if len(queries) > readToolOutputMaxQueries {
			return readToolOutputInput{}, fmt.Sprintf("Error: queries supports at most %d keywords", readToolOutputMaxQueries)
		}
	}
	if len(queries) > 0 && pattern != "" {
		return readToolOutputInput{}, "Error: pass either queries or pattern, not both"
	}
	if pattern != "" && raw.StartLine != nil && *raw.StartLine < 1 {
		return readToolOutputInput{}, "Error: start_line must be >= 1 when using pattern"
	}
	if len(queries) == 0 && pattern == "" {
		if raw.StartLine != nil && *raw.StartLine == 0 {
			return readToolOutputInput{}, "Error: start_line is 1-based (or negative to read from the end)"
		}
		if raw.EndLine != nil && *raw.EndLine < 1 {
			return readToolOutputInput{}, "Error: end_line must be >= 1"
		}
		if raw.StartLine != nil && raw.EndLine != nil && *raw.StartLine > 0 && *raw.EndLine < *raw.StartLine {
			return readToolOutputInput{}, "Error: end_line must be >= start_line"
		}
	}
	return readToolOutputInput{
		OutputID:  outputID,
		Queries:   queries,
		Pattern:   pattern,
		StartLine: raw.StartLine,
		EndLine:   raw.EndLine,
	}, ""
}

// executeReadToolOutput 按当前用户隔离读取 tool_outputs 原文，并按入参分派到三种检索/切片模式。
func executeReadToolOutput(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	input, errText := parseReadToolOutputInput(arguments)
	if errText != "" {
		return errText, nil
	}
	row, err := database.New(deps.DatabasePool).GetToolOutput(ctx, database.GetToolOutputParams{
		ID:     input.OutputID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "Error: tool output not found", nil
	}
	if err != nil {
		return "", err
	}
	lines := strings.Split(row.Content, "\n")
	totalRunes := utf8.RuneCountInString(row.Content)
	header := fmt.Sprintf("output_id=%s (tool=%s, %d chars, %d lines)", row.ID, row.ToolName, totalRunes, len(lines))

	switch {
	case len(input.Queries) > 0:
		return searchToolOutputByQueries(header, lines, input.Queries), nil
	case input.Pattern != "":
		startLine := 1
		if input.StartLine != nil {
			startLine = *input.StartLine
		}
		return searchToolOutputByPattern(header, lines, input.Pattern, startLine), nil
	default:
		return sliceToolOutputLines(header, lines, input.StartLine, input.EndLine), nil
	}
}

// outputParagraph 是多词相关性检索的切块单元，保留原始 1-based 行号与所属章节标题。
type outputParagraph struct {
	startLine int
	endLine   int
	heading   string
	lines     []string
	lower     string
}

// buildOutputParagraphs 将全文按空行、标题行与约 800 字符上限切分为段落，同时追踪最近章节标题。
func buildOutputParagraphs(lines []string) []outputParagraph {
	var paragraphs []outputParagraph
	currentHeading := ""
	startIdx := -1
	chunkRunes := 0

	flush := func(endIdx int) {
		if startIdx < 0 || endIdx < startIdx {
			startIdx = -1
			chunkRunes = 0
			return
		}
		slice := lines[startIdx : endIdx+1]
		paragraphs = append(paragraphs, outputParagraph{
			startLine: startIdx + 1,
			endLine:   endIdx + 1,
			heading:   currentHeading,
			lines:     slice,
			lower:     strings.ToLower(strings.Join(slice, "\n")),
		})
		startIdx = -1
		chunkRunes = 0
	}

	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush(index - 1)
			continue
		}
		if isToolOutputHeading(trimmed) {
			flush(index - 1)
			currentHeading = trimmed
			startIdx = index
			chunkRunes = utf8.RuneCountInString(line)
			continue
		}
		lineRunes := utf8.RuneCountInString(line)
		if startIdx >= 0 && chunkRunes+lineRunes+1 > readToolOutputParagraphRunes {
			flush(index - 1)
		}
		if startIdx < 0 {
			startIdx = index
		}
		chunkRunes += lineRunes + 1
	}
	flush(len(lines) - 1)
	return paragraphs
}

// isToolOutputHeading 判断一行是否为 Markdown 或中文常见章节标题，用于给命中段落标注上下文位置。
func isToolOutputHeading(trimmed string) bool {
	if utf8.RuneCountInString(trimmed) > 100 {
		return false
	}
	if strings.HasPrefix(trimmed, "#") {
		hashes := 0
		for hashes < len(trimmed) && trimmed[hashes] == '#' {
			hashes++
		}
		return hashes >= 1 && hashes <= 4 && len(trimmed) > hashes && trimmed[hashes] == ' '
	}
	return readToolOutputCNHeading.MatchString(trimmed)
}

// searchToolOutputByQueries 按多词覆盖度优先、逆文档频率加权词频次之的规则排序返回最相关段落。
func searchToolOutputByQueries(header string, lines, queries []string) string {
	paragraphs := buildOutputParagraphs(lines)
	lowerQueries := make([]string, len(queries))
	for i, q := range queries {
		lowerQueries[i] = strings.ToLower(q)
	}

	// 先统计每个词出现在多少段落，抑制高频泛词淹没核心信号。
	docFreq := make([]int, len(lowerQueries))
	for _, p := range paragraphs {
		for qi, q := range lowerQueries {
			if strings.Contains(p.lower, q) {
				docFreq[qi]++
			}
		}
	}

	type scoredParagraph struct {
		para         outputParagraph
		distinctHits int
		score        float64
		matchedTerms []string
	}
	var hits []scoredParagraph
	for _, p := range paragraphs {
		distinct := 0
		score := 0.0
		var matched []string
		for qi, q := range lowerQueries {
			count := strings.Count(p.lower, q)
			if count == 0 {
				continue
			}
			distinct++
			matched = append(matched, queries[qi])
			capped := min(count, 5)
			score += float64(capped) / float64(1+docFreq[qi])
		}
		if distinct > 0 {
			hits = append(hits, scoredParagraph{
				para:         p,
				distinctHits: distinct,
				score:        score,
				matchedTerms: matched,
			})
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("%s\nmode=queries | 0 paragraphs matched %v. Try broader keywords, pattern (regex), or start_line/end_line.", header, queries)
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].distinctHits != hits[j].distinctHits {
			return hits[i].distinctHits > hits[j].distinctHits
		}
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].para.startLine < hits[j].para.startLine
	})

	var b strings.Builder
	var blocks []string
	used := utf8.RuneCountInString(header) + 120
	for _, hit := range hits {
		var seg strings.Builder
		fmt.Fprintf(&seg, "--- [L%d-L%d]", hit.para.startLine, hit.para.endLine)
		if hit.para.heading != "" {
			fmt.Fprintf(&seg, " section: %s", hit.para.heading)
		}
		fmt.Fprintf(&seg, " (matched: %s) ---\n", strings.Join(hit.matchedTerms, ", "))
		segRunes := 0
		for offset, line := range hit.para.lines {
			rendered := renderQueryLine(line, lowerQueries)
			lineText := fmt.Sprintf("%d: %s", hit.para.startLine+offset, rendered)
			rLen := utf8.RuneCountInString(lineText) + 1
			if segRunes+rLen > readToolOutputMaxParagraphRenderRunes {
				seg.WriteString("... (paragraph truncated; use start_line/end_line to read full lines)\n")
				break
			}
			seg.WriteString(lineText)
			seg.WriteByte('\n')
			segRunes += rLen
		}
		block := strings.TrimRight(seg.String(), "\n")
		blockRunes := utf8.RuneCountInString(block) + 2
		if len(blocks) > 0 && used+blockRunes > readToolOutputMaxRunes {
			break
		}
		blocks = append(blocks, block)
		used += blockRunes
	}

	fmt.Fprintf(&b, "%s\nmode=queries | showing top %d of %d matched paragraphs (ranked by keyword coverage & relevance)\n\n", header, len(blocks), len(hits))
	b.WriteString(strings.Join(blocks, "\n\n"))
	if len(blocks) < len(hits) {
		fmt.Fprintf(&b, "\n\n[%d more matched paragraphs omitted due to size limit; refine queries or use start_line/end_line around lines of interest.]", len(hits)-len(blocks))
	}
	return b.String()
}

// renderQueryLine 在普通行上原样返回；遇到超长单行时以首个命中的关键词为中心截取前后窗口，避免行首硬截丢掉关键词。
func renderQueryLine(line string, lowerQueries []string) string {
	if utf8.RuneCountInString(line) <= readToolOutputLongLineThreshold {
		return line
	}
	lower := strings.ToLower(line)
	matchByte := -1
	for _, q := range lowerQueries {
		if idx := strings.Index(lower, q); idx >= 0 && (matchByte < 0 || idx < matchByte) {
			matchByte = idx
		}
	}
	if matchByte < 0 {
		return clipRunesPrefix(line, 400) + "..."
	}
	return centerRuneWindow(line, utf8.RuneCountInString(lower[:matchByte]), readToolOutputLongLineRadius)
}

// searchToolOutputByPattern 使用 Go RE2 正则从 startLine 起扫描匹配行，合并前后 ±3 行上下文并保护超长单行。
func searchToolOutputByPattern(header string, lines []string, pattern string, startLine int) string {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return fmt.Sprintf("Error: invalid RE2 pattern: %v", err)
	}
	if startLine > len(lines) {
		return fmt.Sprintf("%s\nmode=pattern | start_line %d exceeds total lines (%d).", header, startLine, len(lines))
	}

	type lineMatch struct {
		lineIdx   int
		matchByte int
	}
	var matches []lineMatch
	for idx := startLine - 1; idx < len(lines); idx++ {
		if loc := re.FindStringIndex(lines[idx]); loc != nil {
			matches = append(matches, lineMatch{lineIdx: idx, matchByte: loc[0]})
		}
	}
	if len(matches) == 0 {
		return fmt.Sprintf("%s\nmode=pattern | 0 matches for %q from line %d to %d.", header, pattern, startLine, len(lines))
	}

	// 将命中行扩展上下文后合并相邻或重叠的区段，避免重复输出同一行。
	type window struct {
		startIdx  int
		endIdx    int
		matchByte map[int]int
	}
	var windows []window
	for _, m := range matches {
		lo := max(startLine-1, m.lineIdx-readToolOutputPatternContextLines)
		hi := min(len(lines)-1, m.lineIdx+readToolOutputPatternContextLines)
		if len(windows) > 0 && lo <= windows[len(windows)-1].endIdx+1 {
			last := &windows[len(windows)-1]
			if hi > last.endIdx {
				last.endIdx = hi
			}
			last.matchByte[m.lineIdx] = m.matchByte
			continue
		}
		windows = append(windows, window{
			startIdx:  lo,
			endIdx:    hi,
			matchByte: map[int]int{m.lineIdx: m.matchByte},
		})
	}

	var renderedWindows []string
	used := utf8.RuneCountInString(header) + 160
	lastShownLine := startLine - 1
	shownWindows := 0
	for _, w := range windows {
		if shownWindows >= readToolOutputMaxPatternWindows {
			break
		}
		var seg strings.Builder
		fmt.Fprintf(&seg, "--- [L%d-L%d] ---\n", w.startIdx+1, w.endIdx+1)
		for idx := w.startIdx; idx <= w.endIdx; idx++ {
			line := lines[idx]
			if mb, ok := w.matchByte[idx]; ok {
				if utf8.RuneCountInString(line) > readToolOutputLongLineThreshold {
					line = centerRuneWindow(line, utf8.RuneCountInString(line[:mb]), readToolOutputLongLineRadius)
				}
				fmt.Fprintf(&seg, "%d*: %s\n", idx+1, line)
			} else {
				if utf8.RuneCountInString(line) > readToolOutputLongLineThreshold {
					line = clipRunesPrefix(line, 400) + "..."
				}
				fmt.Fprintf(&seg, "%d: %s\n", idx+1, line)
			}
		}
		block := strings.TrimRight(seg.String(), "\n")
		blockRunes := utf8.RuneCountInString(block) + 2
		if len(renderedWindows) > 0 && used+blockRunes > readToolOutputMaxRunes {
			break
		}
		renderedWindows = append(renderedWindows, block)
		used += blockRunes
		lastShownLine = w.endIdx + 1
		shownWindows++
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s\nmode=pattern | %d matching lines (%d windows) from line %d; showing %d windows (* marks matching lines)\n\n", header, len(matches), len(windows), startLine, shownWindows)
	b.WriteString(strings.Join(renderedWindows, "\n\n"))
	if shownWindows < len(windows) {
		fmt.Fprintf(&b, "\n\n[More matches after line %d; call read_tool_output with pattern=%q and start_line=%d to continue.]", lastShownLine, pattern, lastShownLine+1)
	}
	return b.String()
}

// sliceToolOutputLines 按 1-based 行号区间精读原文；支持负 start_line 从末尾倒数（类似 tail）。
func sliceToolOutputLines(header string, lines []string, startPtr, endPtr *int) string {
	total := len(lines)
	start := 1
	end := total
	if startPtr != nil {
		if *startPtr < 0 {
			start = max(1, total+*startPtr+1)
		} else {
			start = *startPtr
		}
	}
	if endPtr != nil {
		end = min(total, *endPtr)
	}
	if start > total {
		return fmt.Sprintf("%s\nmode=slice | start_line %d exceeds total lines (%d).", header, start, total)
	}
	if end < start {
		end = start
	}

	var b strings.Builder
	var body strings.Builder
	used := utf8.RuneCountInString(header) + 160
	actualEnd := start - 1
	clippedSingleLine := false
	for lineNum := start; lineNum <= end; lineNum++ {
		line := lines[lineNum-1]
		prefix := fmt.Sprintf("%d: ", lineNum)
		lineRunes := utf8.RuneCountInString(prefix) + utf8.RuneCountInString(line) + 1
		if used+lineRunes > readToolOutputMaxRunes {
			if actualEnd < start {
				remain := max(200, readToolOutputMaxRunes-used-utf8.RuneCountInString(prefix)-60)
				body.WriteString(prefix)
				body.WriteString(clipRunesPrefix(line, remain))
				body.WriteString("... (line truncated; use pattern to locate content inside this line)\n")
				actualEnd = lineNum
				clippedSingleLine = true
			}
			break
		}
		body.WriteString(prefix)
		body.WriteString(line)
		body.WriteByte('\n')
		used += lineRunes
		actualEnd = lineNum
	}

	fmt.Fprintf(&b, "%s\nmode=slice | showing lines %d-%d of %d\n\n", header, start, actualEnd, total)
	b.WriteString(strings.TrimRight(body.String(), "\n"))
	if actualEnd < total && !clippedSingleLine {
		fmt.Fprintf(&b, "\n\n[Lines %d-%d remaining; call read_tool_output with start_line=%d to continue.]", actualEnd+1, total, actualEnd+1)
	}
	return b.String()
}

// centerRuneWindow 以字符下标 centerRune 为中心，向左右各保留 radius 个字符，确保超长单行里的命中内容居中可见。
func centerRuneWindow(line string, centerRune, radius int) string {
	runes := []rune(line)
	centerRune = min(max(0, centerRune), len(runes))
	lo := max(0, centerRune-radius)
	hi := min(len(runes), centerRune+radius)
	var b strings.Builder
	if lo > 0 {
		b.WriteString("...")
	}
	b.WriteString(string(runes[lo:hi]))
	if hi < len(runes) {
		b.WriteString("...")
	}
	return b.String()
}

// clipRunesPrefix 安全截取字符串前 limit 个 UTF-8 字符，不在多字节字符中间断开。
func clipRunesPrefix(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	count := 0
	for index := range s {
		if count == limit {
			return s[:index]
		}
		count++
	}
	return s
}
