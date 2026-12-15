// 本文件登记 Main 对外暴露的单工具 bash（及启用外部采集时的 search_collector_events），并提供参数解码与多模态内容块校验。

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Dependencies 是 Agent 工具与平台业务接口共用的外部依赖：连接池供查库、对象存储供图片解析、沙箱负责 Bash 与浏览器凭据注入。
type Dependencies struct {
	DatabasePool *pgxpool.Pool
	Storage      *storage.Store
	Sandbox      *sandbox.Store
	NotifyChat   func(ctx context.Context, userID uuid.UUID)
	NotifyPush   func(userID uuid.UUID, payload push.Payload)
}

// Tool 描述暴露给 Main 模型的工具声明与前端状态文案。
type Tool struct {
	Name string
	// StatusText 是工具运行期间在聊天界面展示的用户友好状态文案。
	StatusText string
	Definition json.RawMessage
}

// Definitions 返回暴露给 Main 的工具定义：默认仅暴露单个 bash 工具；
// 启用外部采集权限的账号在 collector 只读 SQL 视图开放前暂保留 search_collector_events。
func Definitions(hasCollector bool) []json.RawMessage {
	if !hasCollector {
		return []json.RawMessage{BashTool.Definition}
	}
	return []json.RawMessage{BashTool.Definition, SearchCollectorEventsTool.Definition}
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

// decodeArguments 严格解码工具或业务参数：必须是单个 JSON 对象且不含未知字段，参数拼错时尽早报错。
func decodeArguments(args json.RawMessage, result any) error {
	args = bytes.TrimSpace(args)
	if len(args) == 0 || args[0] != '{' {
		return errors.New("tool arguments must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(result); err != nil {
		return fmt.Errorf("invalid tool arguments: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("tool arguments must contain one JSON object")
	}
	return nil
}

// toolParam 描述工具单个参数（含数组元素与嵌套对象）的 JSON Schema 约束；可能取 0 或 false 的字段用 any，防止 omitempty 吞掉有效零值。
type toolParam struct {
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	MinLength   int    `json:"minLength,omitempty"`
	MaxLength   int    `json:"maxLength,omitempty"`
	Minimum     any    `json:"minimum,omitempty"`
	Maximum     any    `json:"maximum,omitempty"`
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
