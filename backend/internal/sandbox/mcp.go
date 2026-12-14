// 本文件把 AIO MCP 工具回执转换成模型内容段；截图存入用户的 OSS，消息历史只保存对象引用。

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/errorcollector"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// sandboxEditorMCPName 是 AIO 文件编辑工具在 MCP 中的真实名称，其编辑回执默认附带整份文件正文。
	sandboxEditorMCPName = "sandbox_str_replace_editor"
	// maxEditorOutputRunes 限制编辑类命令返回 output 片段的字符数，避免单次替换把整份大文件灌进上下文。
	maxEditorOutputRunes = 4000
)

// authenticatedTransport 为 FC 代理与 AIO 分别携带令牌，不把凭证写入 URL 或工具回执。
type authenticatedTransport struct {
	token   string
	traffic string
}

// RoundTrip 复制请求后加鉴权，保持 MCP SDK 原请求不变。
func (t authenticatedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+t.token)
	request.Header.Set("e2b-traffic-access-token", t.traffic)
	return http.DefaultTransport.RoundTrip(request)
}

// ConnectMCP 创建一次短生命周期会话；超时统一由上层 ctx（如 Store.Call 的 4 分钟截止时间）控制，避免固定客户端超时提前掐断长命令。
func ConnectMCP(ctx context.Context, endpoint, token, traffic string) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "aether-personal", Version: "1"}, nil)
	return client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint,
		HTTPClient: &http.Client{Transport: authenticatedTransport{token: token, traffic: traffic}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		MaxRetries: -1, DisableStandaloneSSE: true}, nil)
}

// Call 执行登记过的沙箱 MCP 工具，并在调用结束后归还实例空闲超时策略。
func (s *Store) Call(ctx context.Context, userID uuid.UUID, name, arguments string) (output string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, token, err := s.ensureSandbox(ctx, userID)
	if err != nil {
		return "", err
	}
	// 即使 MCP 调用超时，也把实例交回 FC 的空闲销毁策略；不取消已经落在 NAS 的文件。
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after tool execution: %w", timeoutErr))
		}
	}()
	session, err := ConnectMCP(ctx, "https://"+instance.GetHost(18091)+"/mcp", token, instance.TrafficAccessToken())
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: json.RawMessage(arguments)})
	if err != nil {
		return "", err
	}
	parts := make([]any, 0, len(result.Content)+1)
	if result.IsError {
		parts = append(parts, map[string]any{"type": "text", "text": "Error: sandbox tool reported failure."})
	}
	reportToolError := result.IsError && name != sandboxEditorMCPName
	var errorTexts []string
	for _, content := range result.Content {
		switch item := content.(type) {
		case *mcp.TextContent:
			text := item.Text
			if name == sandboxEditorMCPName {
				text = compactEditorOutput(text)
			}
			if reportToolError && strings.TrimSpace(text) != "" {
				errorTexts = append(errorTexts, text)
			}
			parts = append(parts, map[string]any{"type": "text", "text": text})
		case *mcp.ImageContent:
			image, err := s.storage.Put(ctx, userID, "sandbox-screenshot", item.Data)
			if err != nil {
				return "", fmt.Errorf("save sandbox screenshot: %w", err)
			}
			parts = append(parts, map[string]string{"type": "text", "text": "OpenUI source: " + image.StorageURL}, map[string]any{"type": "image_url", "image_url": map[string]string{"url": image.StorageURL}})
		default:
			return "", fmt.Errorf("unsupported sandbox MCP content %T", content)
		}
	}
	// 文件编辑工具的 IsError 多为模型传错 old_str 等正常自纠错回执，不作为后端故障上报；真正的连接与 RPC 错误由上层记录。
	if reportToolError {
		detail := strings.Join(errorTexts, "\n")
		if detail == "" {
			detail = "sandbox tool reported failure"
		}
		slog.Error("sandbox tool failed: "+name,
			"user_id", userID,
			"tool", name,
			errorcollector.IncludeSelf(),
			"error", detail,
		)
	}
	encoded, err := json.Marshal(parts)
	return string(encoded), err
}

// compactEditorOutput 裁剪 AIO 文件编辑工具的冗余全文回执：view 成功时直接解包返回纯文本 output，
// 避免 old_content 与 output 双份重复及落库退化成转义 JSON；编辑类命令则移除 old_content/new_content 并截断超长 output。
func compactEditorOutput(raw string) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return raw
	}
	command, _ := payload["command"].(string)
	switch command {
	case "view":
		success, _ := payload["success"].(bool)
		if success && payload["error"] == nil {
			if output, ok := payload["output"].(string); ok && output != "" {
				return output
			}
		}
		delete(payload, "old_content")
		delete(payload, "new_content")
	case "create", "str_replace", "insert", "undo_edit":
		delete(payload, "old_content")
		delete(payload, "new_content")
		if output, ok := payload["output"].(string); ok && utf8.RuneCountInString(output) > maxEditorOutputRunes {
			payload["output"] = string([]rune(output)[:maxEditorOutputRunes]) + "\n[Truncated; use view to inspect more of the file if needed.]"
		}
	default:
		return raw
	}
	compacted, err := json.Marshal(payload)
	if err != nil {
		return raw
	}
	return string(compacted)
}
