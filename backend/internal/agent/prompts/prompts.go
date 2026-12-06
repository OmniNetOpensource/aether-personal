// 本文件集中嵌入并导出后端全部 Markdown 提示词（Main 分区系统指令、上下文压缩、运行时与外部事件触发、延迟工具守则），供 agent、tools、scheduler 与 httpapi 共用且避免循环依赖。

package prompts

import (
	_ "embed"
	"strings"
)

// Main 的系统指令按职责拆放在 main/ 下的独立 Markdown 文件中，编译期嵌入后按顺序拼装。
var (
	//go:embed main/identity.md
	mainIdentity string
	//go:embed main/workflow.md
	mainWorkflow string
	//go:embed main/memory.md
	mainMemory string
	//go:embed main/tools.md
	mainTools string
	//go:embed main/tools_collector.md
	mainToolsCollector string
	//go:embed main/history.md
	mainHistory string
	//go:embed main/style.md
	mainStyle string
	//go:embed main/output.md
	mainOutput string
	//go:embed main/web_research.md
	mainWebResearch string
	//go:embed main/completion.md
	mainCompletion string
)

// 上下文压缩、运行时提醒、系统事件触发与工具操作守则各自存放在对应子目录中，编译期嵌入后去首尾空白导出。
var (
	//go:embed compact/instructions.md
	rawCompactInstructions string
	//go:embed compact/handoff.md
	rawCompactHandoff string
	//go:embed compact/summary_prefix.md
	rawContextSummaryPrefix string

	//go:embed runtime/progress_reminder.md
	rawProgressReminder string
	//go:embed runtime/schedule_event.md
	rawScheduleEvent string
	//go:embed runtime/collector_digest.md
	rawCollectorDigest string
	//go:embed runtime/credential_submitted.md
	rawCredentialSubmitted string
	//go:embed runtime/credential_cancelled.md
	rawCredentialCancelled string

	//go:embed tools/sandbox_guidelines.md
	rawSandboxGuidelines string
	//go:embed tools/schedule_guidelines.md
	rawScheduleGuidelines string
)

// Main 的系统指令按「是否启用外部采集 × 是否有已归档历史」在启动期预拼装四份，避免每次请求重复拼接且保持各用户前缀稳定。
var mainInstructionsMatrix = [2][2]string{
	0: {
		0: buildMainInstructions(false, false),
		1: buildMainInstructions(false, true),
	},
	1: {
		0: buildMainInstructions(true, false),
		1: buildMainInstructions(true, true),
	},
}

// buildMainInstructions 按功能可见性拼装 Main 的固定系统指令：未启用采集时不提采集能力，首次压缩前不提归档历史检索。
func buildMainInstructions(hasCollector, hasArchivedHistory bool) string {
	toolsSection := mainTools
	if hasCollector {
		toolsSection = strings.TrimSpace(mainTools) + "\n" + strings.TrimSpace(mainToolsCollector)
	}
	historySection := ""
	if hasArchivedHistory {
		historySection = mainHistory
	}
	return joinSections(
		mainIdentity,
		mainWorkflow,
		mainMemory,
		toolsSection,
		historySection,
		mainStyle,
		mainOutput,
		mainWebResearch,
		mainCompletion,
	)
}

// MainInstructionsFor 按用户是否启用外部消息采集与是否存在归档历史返回对应系统指令。
func MainInstructionsFor(hasCollector, hasArchivedHistory bool) string {
	collectorIdx, historyIdx := 0, 0
	if hasCollector {
		collectorIdx = 1
	}
	if hasArchivedHistory {
		historyIdx = 1
	}
	return mainInstructionsMatrix[collectorIdx][historyIdx]
}

// 上下文压缩相关提示词：切换压缩职责、五段式续接摘要模板与落库摘要正文前缀。
var (
	CompactInstructions  = strings.TrimSpace(rawCompactInstructions)
	CompactHandoff       = strings.TrimSpace(rawCompactHandoff)
	ContextSummaryPrefix = strings.TrimSpace(rawContextSummaryPrefix)
)

// 运行时提醒与外部事件触发提示词：进度提醒、定时触发、采集汇总与凭据抽屉结果事件。
var (
	ProgressReminder    = strings.TrimSpace(rawProgressReminder)
	ScheduleEvent       = strings.TrimSpace(rawScheduleEvent)
	CollectorDigest     = strings.TrimSpace(rawCollectorDigest)
	CredentialSubmitted = strings.TrimSpace(rawCredentialSubmitted)
	CredentialCancelled = strings.TrimSpace(rawCredentialCancelled)
)

// 按需加载工具时随参数 Schema 一并下发的操作守则。
var (
	SandboxGuidelines  = strings.TrimSpace(rawSandboxGuidelines)
	ScheduleGuidelines = strings.TrimSpace(rawScheduleGuidelines)
)

// joinSections 去除每个分区首尾空白后以空行拼装，避免各 Markdown 文件末尾换行差异影响最终正文。
func joinSections(sections ...string) string {
	trimmed := make([]string, 0, len(sections))
	for _, section := range sections {
		if text := strings.TrimSpace(section); text != "" {
			trimmed = append(trimmed, text)
		}
	}
	return strings.Join(trimmed, "\n\n")
}
