// 本文件存放运行时不可见消息名常量与时间格式串，并从 prompts 子包透出各阶段所需的模型指令文本。

package agent

import "github.com/OmniNetOpensource/aether-personal/backend/internal/agent/prompts"

// 运行期间按时间点插入的不可见 user 消息用 name 标明用途；固定系统指令改走各协议原生的 system 槽位。
const (
	currentTimeMessageName      = "current_time"
	progressReminderMessageName = "progress_reminder"
	// ScheduleEventMessageName 标明调度器投进对话的定时触发消息；它落库，模型据此区分触发与用户本人的消息。
	ScheduleEventMessageName = "schedule_event"
	// CollectorDigestMessageName 标明每日 10:00/13:00/16:00/19:00/22:00 外部采集消息汇总触发；它落库，模型据此区分系统汇总与用户本人发言。
	CollectorDigestMessageName = "collector_digest"
	// CredentialEventMessageName 标明用户在前端凭据抽屉提交或取消后的系统事件；不含密码明文，模型据此继续或终止登录流程。
	CredentialEventMessageName = "credential_event"
)

// currentTimePrompt 紧跟无时区历史用户消息，%s 填这条消息固定的 UTC 入库时间。
const currentTimePrompt = "Current time (UTC): %s"

// currentLocalTimePrompt 紧跟带客户端时区的用户消息，同时提供本地 RFC3339 时间与 IANA 时区名。
const currentLocalTimePrompt = "Current time: %s (%s)"

// MainInstructionsFor 按用户是否启用外部消息采集与是否存在归档历史返回对应系统指令，供请求前阶段、热压缩与管理看板共用。
func MainInstructionsFor(hasCollector, hasArchivedHistory bool) string {
	return prompts.MainInstructionsFor(hasCollector, hasArchivedHistory)
}

// 对外与包内使用的固定提示词统一来自 prompts 子包嵌入的 Markdown 文件。
var (
	// ScheduleEventPrompt 是定时触发消息的开头，后面接调度器写入的安排快照 JSON。
	ScheduleEventPrompt = prompts.ScheduleEvent
	// CollectorDigestPrompt 是每日外部采集消息汇总的开头，后面接本批采集事件 JSON。
	CollectorDigestPrompt = prompts.CollectorDigest
	// CredentialSubmittedPrompt 是用户提交凭据抽屉后注入的 credential_event 开头。
	CredentialSubmittedPrompt = prompts.CredentialSubmitted
	// CredentialCancelledPrompt 是用户取消凭据抽屉后注入的 credential_event 开头。
	CredentialCancelledPrompt = prompts.CredentialCancelled

	compactInstructions  = prompts.CompactInstructions
	compactPrompt        = prompts.CompactHandoff
	contextSummaryPrompt = prompts.ContextSummaryPrefix
	progressReminder     = prompts.ProgressReminder
)
