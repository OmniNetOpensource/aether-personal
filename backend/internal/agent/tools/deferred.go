// 本文件实现 Main 的低频延迟工具检索与统一代理调用：常驻前缀仅保留高频核心工具、launch_sandbox、launch_browser 与 tool_search/call_tool，低频工具按需加载以压缩固定底噪且不破坏前缀缓存。

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

const (
	// ToolSearchName 是按需查询延迟工具定义与操作规范的常驻工具名。
	ToolSearchName = "tool_search"
	// CallToolName 是执行延迟工具的常驻代理工具名，由请求后阶段解包并沿用目标工具的运行时属性。
	CallToolName = "call_tool"
)

// scheduleGuidelines 在检索到 schedule 工具时附带下发，说明时区与触发事件语义。
const scheduleGuidelines = `Schedule rules:
- Write context for your future self: when it fires you see only that context and the conversation, so include what to do, needed background, and how to deliver the result.
- Give one-time times with an explicit offset and recurring rules with an explicit IANA timezone. current_time markers are UTC; check memory for the person's timezone, or ask when unknown.
- A user-role message named schedule_event is that saved context arriving when due, not a new message from the person; follow the instructions inside it.`

// toolSearchDefinitionWithCollector 与 toolSearchDefinitionWithoutCollector 按用户是否启用外部采集提供对应的工具描述，
// 未启用采集时不暴露 search_collector_events，避免模型在普通问答里误搜空表。
var (
	toolSearchDefinitionWithCollector = functionDefinition(
		ToolSearchName,
		"Search deferred non-sandbox tools and return their full JSON parameter schemas plus usage rules so you can invoke them via call_tool. Available capabilities: interactive task lists (checklist), reminders/recurring jobs (schedule), collected external notifications/messages search (search_collector_events), saved website login credentials (credentials), structured user input forms / SMS verification codes (request_form), China maps/POI & route planning (amap), and travel search for flights, trains, hotels & attractions (fliggy). For Linux sandbox tools call launch_sandbox directly; for persistent Chrome browsing call launch_browser directly. Pass space-separated keywords (e.g. 'checklist', 'schedule', 'collector', 'credentials', 'form', 'amap', 'route', 'flight', 'train', 'hotel', 'attraction') or '*' to list all searchable deferred tools.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:        "string",
					Description: "Keywords, exact tool name, category ('checklist', 'schedule', 'collector', 'credentials', 'request_form', 'amap', 'fliggy', 'travel'), or '*' for a compact catalog of searchable deferred tools.",
				},
			},
			Required: []string{"query"},
		},
	)
	toolSearchDefinitionWithoutCollector = functionDefinition(
		ToolSearchName,
		"Search deferred non-sandbox tools and return their full JSON parameter schemas plus usage rules so you can invoke them via call_tool. Available capabilities: interactive task lists (checklist), reminders/recurring jobs (schedule), saved website login credentials (credentials), structured user input forms / SMS verification codes (request_form), China maps/POI & route planning (amap), and travel search for flights, trains, hotels & attractions (fliggy). For Linux sandbox tools call launch_sandbox directly; for persistent Chrome browsing call launch_browser directly. Pass space-separated keywords (e.g. 'checklist', 'schedule', 'credentials', 'form', 'amap', 'route', 'flight', 'train', 'hotel', 'attraction') or '*' to list all searchable deferred tools.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:        "string",
					Description: "Keywords, exact tool name, category ('checklist', 'schedule', 'credentials', 'request_form', 'amap', 'fliggy', 'travel'), or '*' for a compact catalog of searchable deferred tools.",
				},
			},
			Required: []string{"query"},
		},
	)
)

// toolSearchDefinition 按用户是否启用采集返回对应的 tool_search 工具定义。
func toolSearchDefinition(hasCollector bool) json.RawMessage {
	if hasCollector {
		return toolSearchDefinitionWithCollector
	}
	return toolSearchDefinitionWithoutCollector
}

// toolSearchTool 供 Main 按关键词检索非电脑低频延迟工具的完整参数 Schema，结果追加在对话尾部而不改动顶层 tools 前缀。
var toolSearchTool = Tool{
	Name:               ToolSearchName,
	Definition:         toolSearchDefinitionWithCollector,
	OutsideTransaction: true,
	NoSpill:            true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		var parsed struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
			return "Error: arguments must be JSON with a query string", nil
		}
		hasCollector, err := database.New(deps.DatabasePool).HasCollectorAccess(ctx, userID)
		if err != nil {
			return "", err
		}
		return searchDeferredTools(parsed.Query, hasCollector), nil
	},
}

// callTool 声明 Main 的统一代理调用入口；真正执行由 agent 请求后阶段解包为目标工具以保留其事务、图文及气泡属性。
var callTool = Tool{
	Name: CallToolName,
	Definition: functionDefinition(
		CallToolName,
		"Invoke a deferred tool (returned by launch_sandbox, launch_browser, or tool_search) by exact name and its arguments object.",
		toolParams{
			Properties: map[string]toolParam{
				"name": {
					Type:        "string",
					Description: "Exact name of the deferred tool to run",
				},
				"arguments": {
					Type:        "object",
					Description: "JSON arguments object matching the target tool's parameter schema",
				},
			},
			Required: []string{"name", "arguments"},
		},
	),
	Execute: func(_ context.Context, _ Dependencies, _ *database.Queries, _ uuid.UUID, _ string) (string, error) {
		return "Error: call_tool must be dispatched through the agent runner", nil
	},
}

// ParseDeferredCall 解包 call_tool 的参数，返回目标工具名与规范化后的 JSON 参数字符串；兼容 arguments 传对象、字符串或省略。
func ParseDeferredCall(rawArguments string) (string, string, error) {
	var parsed struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(rawArguments), &parsed); err != nil {
		return "", "", fmt.Errorf("call_tool arguments must be JSON: %w", err)
	}
	name := strings.TrimSpace(parsed.Name)
	if name == "" {
		return "", "", fmt.Errorf("call_tool requires a non-empty tool name")
	}
	if name == CallToolName {
		return "", "", fmt.Errorf("call_tool cannot invoke itself")
	}
	trimmed := strings.TrimSpace(string(parsed.Arguments))
	if trimmed == "" || trimmed == "null" {
		return name, "{}", nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var nested string
		if err := json.Unmarshal(parsed.Arguments, &nested); err != nil {
			return "", "", fmt.Errorf("call_tool arguments string is invalid: %w", err)
		}
		nested = strings.TrimSpace(nested)
		if nested == "" {
			return name, "{}", nil
		}
		if !json.Valid([]byte(nested)) {
			return "", "", fmt.Errorf("call_tool arguments must be valid JSON")
		}
		return name, nested, nil
	}
	if !json.Valid(parsed.Arguments) {
		return "", "", fmt.Errorf("call_tool arguments must be valid JSON")
	}
	return name, trimmed, nil
}

// deferredToolMeta 提取一条延迟工具的展示元数据，供 tool_search 匹配和输出完整参数 Schema。
type deferredToolMeta struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// extractToolMeta 解析函数工具定义中的名称、描述与参数 Schema。
func extractToolMeta(definition json.RawMessage) deferredToolMeta {
	var wrapper struct {
		Function deferredToolMeta `json:"function"`
	}
	_ = json.Unmarshal(definition, &wrapper)
	return wrapper.Function
}

// deferredKeywords 为非电脑延迟工具补充检索别名，方便模型用自然关键词一次命中。
func deferredKeywords(name string) string {
	switch {
	case name == "checklist":
		return "checklist todo tasks packing 清单 待办 勾选"
	case name == "schedule":
		return "schedule reminder timer cron recurring follow-up alarm"
	case name == "search_collector_events":
		return "collector notification external message wechat dingtalk qq group digest inbox"
	case name == "credentials":
		return "credential login password account sign in vault saved auth website"
	case name == "request_form":
		return "form input otp sms verification code 2fa captcha passcode prompt user fields survey confirm drawer"
	case name == "search_amap":
		return "amap gaode map place poi nearby restaurant cafe shop address location china 高德 地图 地点 周边 餐厅 美食 咖啡"
	case name == "plan_amap_route":
		return "amap gaode route navigation direction driving transit subway bus walking bicycling taxi distance eta 高德 路线 导航 公交 地铁 驾车 打车"
	case name == "search_fliggy_flights":
		return "fliggy flyai flight airfare airline ticket airport travel 飞猪 机票 航班"
	case name == "search_fliggy_trains":
		return "fliggy flyai train rail high-speed 12306 ticket station travel 飞猪 火车票 高铁 动车"
	case name == "search_fliggy_hotels":
		return "fliggy flyai hotel homestay inn stay accommodation lodging travel 飞猪 酒店 民宿 住宿"
	case name == "search_fliggy_attractions":
		return "fliggy flyai attraction scenic park museum ticket poi sightseeing travel 飞猪 景点 景区 门票 游玩"
	default:
		return ""
	}
}

// isBrowserQuery 判断检索词是否在寻找由 launch_browser 解锁的浏览器工具。
func isBrowserQuery(tokens []string) bool {
	for _, token := range tokens {
		if strings.HasPrefix(token, "browser") || strings.HasPrefix(token, "chrome") {
			return true
		}
		switch token {
		case "web", "webpage", "screenshot", "playwright", "cdp", "agent-browser":
			return true
		}
	}
	return false
}

// isSandboxQuery 判断检索词是否在寻找由 launch_sandbox 解锁的沙箱与文件工具。
func isSandboxQuery(tokens []string) bool {
	for _, token := range tokens {
		if strings.HasPrefix(token, "sandbox") || strings.HasPrefix(token, "computer") {
			return true
		}
		switch token {
		case "linux", "desktop", "workspace", "terminal", "bash", "code", "file", "pdf", "slides":
			return true
		}
	}
	return false
}

// searchableDeferredToolsFor 返回当前用户可见的非电脑延迟工具列表；未启用采集时排除 search_collector_events。
func searchableDeferredToolsFor(hasCollector bool) []Tool {
	if hasCollector {
		return searchableDeferredTools
	}
	filtered := make([]Tool, 0, len(searchableDeferredTools))
	for _, tool := range searchableDeferredTools {
		if tool.Name == searchCollectorEventsTool.Name {
			continue
		}
		filtered = append(filtered, tool)
	}
	return filtered
}

// searchDeferredTools 按关键词检索非电脑延迟工具并返回完整参数定义，同时按类别附带必要操作守则。
func searchDeferredTools(query string, hasCollector bool) string {
	candidates := searchableDeferredToolsFor(hasCollector)
	trimmed := strings.TrimSpace(strings.ToLower(query))
	if trimmed == "" || trimmed == "*" || trimmed == "all" {
		type summary struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		items := make([]summary, 0, len(candidates))
		for _, tool := range candidates {
			meta := extractToolMeta(tool.Definition)
			items = append(items, summary{Name: meta.Name, Description: meta.Description})
		}
		encoded, _ := json.Marshal(map[string]any{
			"deferred_tools": items,
			"hint":           "Call tool_search with specific tool names or keywords to retrieve full parameter schemas, then invoke via call_tool(name, arguments). Use launch_sandbox directly for Linux sandbox tools and launch_browser directly for persistent Chrome browsing.",
		})
		return string(encoded)
	}

	tokens := strings.Fields(trimmed)
	type scored struct {
		meta  deferredToolMeta
		score int
		index int
	}
	matches := []scored{}
	for idx, tool := range candidates {
		meta := extractToolMeta(tool.Definition)
		nameLower := strings.ToLower(meta.Name)
		haystack := strings.ToLower(meta.Name + " " + meta.Description + " " + deferredKeywords(meta.Name))
		score := 0
		for _, token := range tokens {
			switch {
			case nameLower == token:
				score += 10
			case strings.Contains(nameLower, token):
				score += 4
			case strings.Contains(haystack, token):
				score += 1
			}
		}
		if score > 0 {
			matches = append(matches, scored{meta: meta, score: score, index: idx})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].index < matches[j].index
	})
	if len(matches) == 0 {
		if isBrowserQuery(tokens) {
			return "Browser tools (agent-browser CLI + browser_fill_credential) are unlocked by calling launch_browser directly (not tool_search). Call launch_browser first."
		}
		if isSandboxQuery(tokens) {
			return "Sandbox tools (sandbox_*) are unlocked by calling launch_sandbox directly (not tool_search). Call launch_sandbox first, then invoke the returned sandbox_* tools via call_tool."
		}
		names := make([]string, 0, len(candidates))
		for _, tool := range candidates {
			names = append(names, tool.Name)
		}
		return "No deferred tools matched. Available searchable deferred tools: " + strings.Join(names, ", ") + ". Call launch_sandbox directly for sandbox tools or launch_browser directly for Chrome browsing."
	}

	matchedTools := make([]deferredToolMeta, 0, len(matches))
	hasSchedule := false
	for _, match := range matches {
		matchedTools = append(matchedTools, match.meta)
		if match.meta.Name == "schedule" {
			hasSchedule = true
		}
	}
	payload := map[string]any{
		"tools": matchedTools,
		"usage": "Invoke any matched tool via call_tool with {\"name\": \"<tool_name>\", \"arguments\": { ... }}.",
	}
	if hasSchedule {
		payload["guidelines"] = scheduleGuidelines
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}
