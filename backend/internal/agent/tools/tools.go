// 本文件登记 Main 与 Subagent 各自可用的工具集合：按角色提供常驻定义与完整查找入口，物理限制 Subagent 不得发送聊天气泡、改写长期记忆/定时任务/凭据或递归派生子代理。

package tools

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/images"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Dependencies 是 Runner 的外部依赖：连接池供工具查库，凭证与客户端供联网请求，共享图片存储负责 OSS 与 Redis 缓存。
type Dependencies struct {
	DatabasePool *pgxpool.Pool
	Services     *services.Store
	HTTPClient   *http.Client
	Images       *images.Store
	Sandbox      *sandbox.Store
	NotifyChat   func(ctx context.Context, userID uuid.UUID)
}

// Tool 是一条工具登记：模型看到的定义、执行是在事务外还是与回执同一事务，以及调用哪个实现。
type Tool struct {
	Name       string
	Definition json.RawMessage
	// OutsideTransaction 为 true 时在事务外执行，回执单独提交。默认与回执在同一事务里提交。
	OutsideTransaction bool
	// ContentArray 表示成功结果使用文字和图片组成的内容数组。
	ContentArray bool
	// UserVisibleParts 表示工具可返回对用户可见的聊天内容气泡（编码为含 content 与 parts 的 JSON）。
	UserVisibleParts bool
	Execute          func(ctx context.Context, deps Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error)
}

// eagerMainTools 是每次发给 Main 模型的常驻核心工具定义，顺序固定以保住前缀缓存。
var eagerMainTools = []Tool{
	subagentTool,
	searchMessageTool,
	readMessageTool,
	memoryTool,
	searchTool,
	fetchURLTool,
	readImageTool,
	launchSandboxTool,
	toolSearchTool,
	callTool,
}

// searchableDeferredTools 是通过 tool_search 按需检索、再经 call_tool 调用的非电脑低频工具集合。
var searchableDeferredTools = []Tool{
	scheduleTool,
	searchTwitterTool,
	searchCollectorEventsTool,
	credentialsTool,
}

// sandboxDeferredTools 是由 launch_sandbox 启动成功后一次性下发 Schema、再经 call_tool 调用的电脑与浏览器工具集合。
var sandboxDeferredTools = sandboxTools()

// all 是 Main 可执行的完整工具登记表（常驻 + 可检索延迟 + 沙箱延迟），供按名查找与调用日志归类使用。
var all = append(append(append([]Tool{}, eagerMainTools...), searchableDeferredTools...), sandboxDeferredTools...)

// subagentSandboxDeferredTools 是 Subagent 经 launch_sandbox 解锁、再由 call_tool 调用的电脑与桌面工具（不含 sandbox_send_file）。
var subagentSandboxDeferredTools = subagentSandboxTools()

// eagerSubagentTools 是每次发给 Subagent 模型的常驻工具定义，顺序固定以保住前缀缓存并避免纯调研携带沙箱 Schema。
var eagerSubagentTools = []Tool{
	searchMessageTool,
	readMessageTool,
	searchCollectorEventsTool,
	subagentMemoryTool,
	searchTool,
	searchTwitterTool,
	fetchURLTool,
	readImageTool,
	subagentLaunchSandboxTool,
	subagentCallTool,
}

// subagentAll 是 Subagent 可执行的完整工具登记表（常驻只读/检索 + 电脑按需工具），物理拦截 sandbox_send_file、写记忆、改日程、凭据抽屉及递归派生。
var subagentAll = append(append([]Tool{}, eagerSubagentTools...), subagentSandboxDeferredTools...)

// Definitions 返回 Main 常驻核心工具的定义，顺序与 eagerMainTools 一致；延迟工具经 tool_search 按需提供。
func Definitions() []json.RawMessage {
	definitions := make([]json.RawMessage, 0, len(eagerMainTools))
	for _, tool := range eagerMainTools {
		definitions = append(definitions, tool.Definition)
	}
	return definitions
}

// SubagentDefinitions 返回 Subagent 常驻工具的定义，顺序与 eagerSubagentTools 一致；电脑工具经 launch_sandbox 按需下发。
func SubagentDefinitions() []json.RawMessage {
	definitions := make([]json.RawMessage, 0, len(eagerSubagentTools))
	for _, tool := range eagerSubagentTools {
		definitions = append(definitions, tool.Definition)
	}
	return definitions
}

// ByName 按名字查找 Main 可用的工具。
func ByName(name string) (Tool, bool) {
	for _, tool := range all {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}

// SubagentByName 按名字查找 Subagent 可用的全部工具（含已解锁沙箱工具），拦截越权调用。
func SubagentByName(name string) (Tool, bool) {
	for _, tool := range subagentAll {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}

// RecordedName 把模型点出的工具名收成调用日志认识的名字，未登记的归为 other。
func RecordedName(name string) string {
	if _, ok := ByName(name); ok {
		return name
	}
	return "other"
}
