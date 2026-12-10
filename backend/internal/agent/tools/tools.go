// 本文件登记 Main 可用的常驻核心工具与延迟加载工具集合，提供常驻定义输出与按名查找入口。

package tools

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Dependencies 是 Runner 的外部依赖：连接池供工具查库，凭证与客户端供联网请求，共享对象存储负责 R2 图片与文件读写。
type Dependencies struct {
	DatabasePool *pgxpool.Pool
	Services     *services.Store
	HTTPClient   *http.Client
	Storage      *storage.Store
	Sandbox      *sandbox.Store
	NotifyChat   func(ctx context.Context, userID uuid.UUID)
	NotifyPush   func(userID uuid.UUID, payload push.Payload)
}

// Tool 是一条工具登记：模型看到的定义、前端状态耳签文案、执行是在事务外还是与回执同一事务，以及调用哪个实现。
type Tool struct {
	Name string
	// StatusText 是工具运行期间在聊天界面展示的用户友好状态文案；留空表示沿用默认「思考中」（如内部检索 schema）。
	StatusText string
	Definition json.RawMessage
	// OutsideTransaction 为 true 时在事务外执行，回执单独提交。默认与回执在同一事务里提交。
	OutsideTransaction bool
	// ContentArray 表示成功结果使用文字和图片组成的内容数组。
	ContentArray bool
	// UserVisibleParts 表示工具可返回对用户可见的聊天内容气泡（编码为含 content 与 parts 的 JSON）。
	UserVisibleParts bool
	// NoSpill 为 true 时豁免全局大输出落盘折叠，用于工具 Schema 下发与只读切片工具自身，防止截断协议或递归套娃。
	NoSpill bool
	Execute func(ctx context.Context, deps Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error)
}

// eagerMainTools 是每次发给 Main 模型的常驻核心工具定义，顺序固定以保住前缀缓存。
var eagerMainTools = []Tool{
	searchMessageTool,
	readMessageTool,
	skillTool,
	searchGoogleTool,
	searchWeixinTool,
	searchRednoteTool,
	searchTwitterTool,
	searchDouyinTool,
	searchRedditTool,
	searchBilibiliTool,
	searchYouTubeTool,
	searchTaobaoTool,
	searchJDTool,
	searchXianyuTool,
	fetchURLTool,
	readImageTool,
	launchSandboxTool,
	toolSearchTool,
	callTool,
	readToolOutputTool,
	runCodeTool,
}

// searchableDeferredTools 是通过 tool_search 按需检索、再经 call_tool 调用的非电脑低频工具集合。
var searchableDeferredTools = []Tool{
	scheduleTool,
	searchCollectorEventsTool,
	credentialsTool,
	requestFormTool,
}

// sandboxDeferredTools 是由 launch_sandbox 启动成功后一次性下发 Schema、再经 call_tool 调用的电脑与浏览器工具集合。
var sandboxDeferredTools = sandboxTools()

// all 是 Main 可执行的完整工具登记表（常驻 + 可检索延迟 + 沙箱延迟），供按名查找与调用日志归类使用。
var all = append(append(append([]Tool{}, eagerMainTools...), searchableDeferredTools...), sandboxDeferredTools...)

// Definitions 返回 Main 常驻核心工具的定义，顺序与 eagerMainTools 一致；
// 首次压缩前隐藏归档历史检索工具，未启用外部采集时裁剪 tool_search 描述。
func Definitions(hasCollector, hasArchivedHistory bool) []json.RawMessage {
	definitions := make([]json.RawMessage, 0, len(eagerMainTools))
	for _, tool := range eagerMainTools {
		if !hasArchivedHistory && (tool.Name == searchMessageTool.Name || tool.Name == readMessageTool.Name) {
			continue
		}
		if tool.Name == ToolSearchName {
			definitions = append(definitions, toolSearchDefinition(hasCollector))
			continue
		}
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

// RecordedName 把模型点出的工具名收成调用日志认识的名字，未登记的归为 other。
func RecordedName(name string) string {
	if _, ok := ByName(name); ok {
		return name
	}
	return "other"
}
