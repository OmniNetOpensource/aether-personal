// 本文件登记 Main 可用的常驻核心工具与延迟加载工具集合，提供常驻定义输出与按名查找入口。

package tools

import (
	"bytes"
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
	memoryTool,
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
	readTextAttachmentTool,
	launchSandboxTool,
	launchBrowserTool,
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
	searchAmapTool,
	planAmapRouteTool,
	searchFliggyFlightsTool,
	searchFliggyTrainsTool,
	searchFliggyHotelsTool,
	searchFliggyAttractionsTool,
}

// sandboxDeferredTools 是由 launch_sandbox 启动成功后一次性下发 Schema、再经 call_tool 调用的无头沙箱工具集合。
var sandboxDeferredTools = sandboxTools()

// browserDeferredTools 是由 launch_browser 启动成功后下发的受控浏览器凭据工具集合。
var browserDeferredTools = []Tool{browserFillCredentialTool}

// all 是 Main 可执行的完整工具登记表（常驻 + 可检索延迟 + 沙箱延迟 + 浏览器延迟），供按名查找与调用日志归类使用。
var all = append(append(append(append([]Tool{}, eagerMainTools...), searchableDeferredTools...), sandboxDeferredTools...), browserDeferredTools...)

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

// ParseContentBlocks 校验并拆出工具返回的多模态内容块数组；
// 仅当非空且每一项都是合法的 text 或 image_url 对象时返回 ok=true，避免把普通 JSON 数组文本误判为多模态块。
func ParseContentBlocks(raw []byte) ([]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	if json.Unmarshal(trimmed, &items) != nil || len(items) == 0 {
		return nil, false
	}
	for _, item := range items {
		var block struct {
			Type     string  `json:"type"`
			Text     *string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if json.Unmarshal(item, &block) != nil {
			return nil, false
		}
		switch block.Type {
		case "text":
			if block.Text == nil {
				return nil, false
			}
		case "image_url":
			if block.ImageURL == nil || block.ImageURL.URL == "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return items, true
}

// toolParam 描述工具单个参数（含数组元素与嵌套对象）的 JSON Schema 约束；可能取 0 或 false 的字段用 any，防止 omitempty 吞掉有效零值。
type toolParam struct {
	Type                 string               `json:"type,omitempty"`
	Description          string               `json:"description,omitempty"`
	Enum                 []string             `json:"enum,omitempty"`
	Default              any                  `json:"default,omitempty"`
	MinLength            int                  `json:"minLength,omitempty"`
	MaxLength            int                  `json:"maxLength,omitempty"`
	Minimum              any                  `json:"minimum,omitempty"`
	Maximum              any                  `json:"maximum,omitempty"`
	MinItems             int                  `json:"minItems,omitempty"`
	MaxItems             int                  `json:"maxItems,omitempty"`
	Items                *toolParam           `json:"items,omitempty"`
	AdditionalProperties any                  `json:"additionalProperties,omitempty"`
	Properties           map[string]toolParam `json:"properties,omitempty"`
	Required             []string             `json:"required,omitempty"`
}

// stringParam 描述无长度限制的文本字段。
func stringParam(description string) toolParam {
	return toolParam{Type: "string", Description: description}
}

// nonEmptyStringParam 只限制已传字符串的长度，是否必填仍由 Required 指定。
func nonEmptyStringParam(description string) toolParam {
	return toolParam{Type: "string", MinLength: 1, Description: description}
}

// boolParam 描述没有显式默认值的布尔开关。
func boolParam(description string) toolParam {
	return toolParam{Type: "boolean", Description: description}
}

// limitParam 描述从 1 开始、带默认条数的搜索上限。
func limitParam(maximum, defaultCount int) toolParam {
	return toolParam{Type: "integer", Minimum: 1, Maximum: maximum, Default: defaultCount}
}

// toolParams 描述函数工具的顶层参数表与必填项；由 functionDefinition 自动补齐 type="object" 与 additionalProperties=false。
type toolParams struct {
	Properties map[string]toolParam
	Required   []string
}

// functionDefinition 将声明式的工具定义编码为紧凑且顺序确定的 JSON，避免手写单行原始 JSON 字符串。
func functionDefinition(name, description string, params toolParams) json.RawMessage {
	type parametersSchema struct {
		Type                 string               `json:"type"`
		AdditionalProperties bool                 `json:"additionalProperties"`
		Properties           map[string]toolParam `json:"properties"`
		Required             []string             `json:"required,omitempty"`
	}
	type functionSchema struct {
		Name        string           `json:"name"`
		Description string           `json:"description"`
		Parameters  parametersSchema `json:"parameters"`
	}
	properties := params.Properties
	if properties == nil {
		properties = map[string]toolParam{}
	}
	encoded, err := json.Marshal(struct {
		Type     string         `json:"type"`
		Function functionSchema `json:"function"`
	}{
		Type: "function",
		Function: functionSchema{
			Name:        name,
			Description: description,
			Parameters: parametersSchema{
				Type:                 "object",
				AdditionalProperties: false,
				Properties:           properties,
				Required:             params.Required,
			},
		},
	})
	if err != nil {
		panic(err)
	}
	return encoded
}
