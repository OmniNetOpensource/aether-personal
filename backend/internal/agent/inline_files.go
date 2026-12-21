// 本文件在请求后阶段提取 OpenUI 下载卡片、交互演示与内联视频的文件引用，供管理时间线、历史检索与表单最近附件列表索引。只处理工具约定的字面量参数。

package agent

import (
	"regexp"
	"strings"
)

// 只读第一个位置参数中的字面量字符串或数组，避免把演示标题或视频说明里的文本当成文件引用。
var fileExpression = regexp.MustCompile(`\b(?:File(?:List)?|Artifact|Video)\s*\(\s*(\[[^\]]*\]|"[^"]*")\s*[,)]`)
var fileReference = regexp.MustCompile(`"(oss://[a-z0-9-]+/aether-chat/[a-f0-9-]+/files/[a-f0-9-]+)"`)

// inlineFileSources 跳过普通正文和代码示例，保留文件在回复中的首次出现顺序。
func inlineFileSources(text string) []string {
	if !strings.Contains(text, "/files/") {
		return nil
	}
	var sources []string
	seen := make(map[string]bool)
	inOpenUI := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if info, ok := strings.CutPrefix(line, "```"); ok {
			info = strings.TrimSpace(info)
			inOpenUI = strings.EqualFold(info, "openui") || strings.EqualFold(info, "openui-lang")
			continue
		}
		if !inOpenUI {
			continue
		}
		for _, call := range fileExpression.FindAllStringSubmatch(line, -1) {
			for _, match := range fileReference.FindAllStringSubmatch(call[1], -1) {
				if !seen[match[1]] {
					sources = append(sources, match[1])
					seen[match[1]] = true
				}
			}
		}
	}
	return sources
}
