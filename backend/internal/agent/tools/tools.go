// 本文件登记 Main 对外暴露的单工具 bash（及启用外部采集时的 search_collector_events）与过渡期历史工具查找表。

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
	// NoSpill 为 true 时豁免全局大输出落盘折叠，用于工具 Schema 下发与只读切片工具自身，防止截断协议或递归套娃。
	NoSpill bool
	Execute func(ctx context.Context, deps Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error)
}

// eagerMainTools 是过渡期保留的旧版常驻工具表，仅用于滚动升级期间历史未回执工具的按名查找，不再下发给新请求（PR 5 统一清理）。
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

// all 是 Main 可执行的完整工具登记表（新单工具 bash 加过渡期旧工具），供按名查找与调用日志归类使用。
var all = append(append(append(append([]Tool{BashTool}, eagerMainTools...), searchableDeferredTools...), sandboxDeferredTools...), browserDeferredTools...)

// Definitions 返回暴露给 Main 的工具定义：默认仅暴露单个 bash 工具；
// 启用外部采集权限的账号在 collector 只读 SQL 视图开放前暂保留 search_collector_events。
func Definitions(hasCollector bool) []json.RawMessage {
	if !hasCollector {
		return []json.RawMessage{BashTool.Definition}
	}
	return []json.RawMessage{BashTool.Definition, searchCollectorEventsTool.Definition}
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
