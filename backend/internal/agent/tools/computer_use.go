// 本文件定义通用的 computer_use 工具，将跨模型一致的桌面截图与键鼠动作参数校验并翻译为沙箱 aiod 的 X11 GUI MCP 调用。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// ComputerUseName 是通用 Linux 桌面视觉与键鼠控制工具的对外名称。
const ComputerUseName = "computer_use"

// computerUseInput 定义模型调用 computer_use 时的扁平参数结构，所有可选数值用指针区分“未传”与“0”。
type computerUseInput struct {
	Action    string   `json:"action"`
	X         *float64 `json:"x"`
	Y         *float64 `json:"y"`
	XOffset   *float64 `json:"x_offset"`
	YOffset   *float64 `json:"y_offset"`
	Button    string   `json:"button"`
	NumClicks *int     `json:"num_clicks"`
	DX        *float64 `json:"dx"`
	DY        *float64 `json:"dy"`
	Text      string   `json:"text"`
	Key       string   `json:"key"`
	Keys      []string `json:"keys"`
	Duration  *float64 `json:"duration"`
}

// computerUseTool 把底层 X11 截图与键鼠动作收口为一个跨模型通用工具，截图自动落私有 OSS 返回多模态引用。
var computerUseTool = Tool{
	Name:               ComputerUseName,
	StatusText:         "正在操作云电脑",
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"computer_use","description":"Control the personal Linux desktop (X11 1024x768 display, including the browser and any GUI window). Use action='screenshot' to capture the full screen (visible only to you, not sent to chat), or perform mouse/keyboard actions. Tool calls in one turn run concurrently without guaranteed order, so run dependent actions (like click then screenshot) in separate turns.","parameters":{"type":"object","additionalProperties":false,"properties":{"action":{"type":"string","enum":["screenshot","click","double_click","right_click","move","move_rel","drag","drag_rel","mouse_down","mouse_up","scroll","type","press","key_down","key_up","hotkey","wait"],"description":"Desktop action to perform"},"x":{"type":"number","description":"Absolute horizontal pixel coordinate (0..1023) for move/drag/click/double_click/right_click"},"y":{"type":"number","description":"Absolute vertical pixel coordinate (0..767) for move/drag/click/double_click/right_click"},"x_offset":{"type":"number","description":"Relative horizontal pixel offset for move_rel/drag_rel"},"y_offset":{"type":"number","description":"Relative vertical pixel offset for move_rel/drag_rel"},"button":{"type":"string","enum":["left","right","middle"],"description":"Mouse button for click/mouse_down/mouse_up"},"num_clicks":{"type":"integer","description":"Click count for click (default 1)"},"dx":{"type":"number","description":"Horizontal scroll delta for scroll"},"dy":{"type":"number","description":"Vertical scroll delta for scroll (negative scrolls down or up per X11 wheel direction)"},"text":{"type":"string","description":"Literal text to type for type"},"key":{"type":"string","description":"Single key name (for example Enter, Tab, Escape, BackSpace) for press/key_down/key_up"},"keys":{"type":"array","items":{"type":"string"},"description":"Key combination list (for example [\"ctrl\", \"l\"]) for hotkey"},"duration":{"type":"number","description":"Seconds to pause (0 < duration <= 60) for wait"}},"required":["action"]}}}`),
	OutsideTransaction: true,
	ContentArray:       true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		mcpTool, mcpArgs, err := translateComputerUseCall(arguments)
		if err != nil {
			return "Error: " + err.Error(), nil
		}
		return deps.Sandbox.Call(ctx, userID, mcpTool, mcpArgs)
	},
}

// translateComputerUseCall 校验通用 computer_use 参数并转换为 aiod 实际接受的 MCP 工具名与 JSON 载荷，避免字段猜错触发 422。
func translateComputerUseCall(rawArguments string) (string, string, error) {
	var input computerUseInput
	if err := decodeArguments(json.RawMessage(rawArguments), &input); err != nil {
		return "", "", err
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action == "" {
		return "", "", errors.New("action is required")
	}
	if action == "screenshot" {
		return "browser_gui_screenshot", "{}", nil
	}

	payload := map[string]any{}
	switch action {
	case "move":
		if input.X == nil || input.Y == nil {
			return "", "", errors.New("move requires both x and y")
		}
		payload["action_type"] = "MOVE_TO"
		payload["x"] = *input.X
		payload["y"] = *input.Y
	case "move_rel":
		if input.XOffset == nil || input.YOffset == nil {
			return "", "", errors.New("move_rel requires both x_offset and y_offset")
		}
		payload["action_type"] = "MOVE_REL"
		payload["x_offset"] = *input.XOffset
		payload["y_offset"] = *input.YOffset
	case "drag":
		if input.X == nil || input.Y == nil {
			return "", "", errors.New("drag requires both x and y")
		}
		payload["action_type"] = "DRAG_TO"
		payload["x"] = *input.X
		payload["y"] = *input.Y
	case "drag_rel":
		if input.XOffset == nil || input.YOffset == nil {
			return "", "", errors.New("drag_rel requires both x_offset and y_offset")
		}
		payload["action_type"] = "DRAG_REL"
		payload["x_offset"] = *input.XOffset
		payload["y_offset"] = *input.YOffset
	case "click", "double_click", "right_click":
		if (input.X == nil) != (input.Y == nil) {
			return "", "", fmt.Errorf("%s requires x and y together when coordinates are provided", action)
		}
		switch action {
		case "click":
			payload["action_type"] = "CLICK"
			if input.Button != "" {
				if err := validateMouseButton(input.Button); err != nil {
					return "", "", err
				}
				payload["button"] = input.Button
			}
			if input.NumClicks != nil {
				if *input.NumClicks <= 0 {
					return "", "", errors.New("num_clicks must be positive")
				}
				payload["num_clicks"] = *input.NumClicks
			}
		case "double_click":
			payload["action_type"] = "DOUBLE_CLICK"
		case "right_click":
			payload["action_type"] = "RIGHT_CLICK"
		}
		if input.X != nil {
			payload["x"] = *input.X
			payload["y"] = *input.Y
		}
	case "mouse_down", "mouse_up":
		if action == "mouse_down" {
			payload["action_type"] = "MOUSE_DOWN"
		} else {
			payload["action_type"] = "MOUSE_UP"
		}
		if input.Button != "" {
			if err := validateMouseButton(input.Button); err != nil {
				return "", "", err
			}
			payload["button"] = input.Button
		}
	case "scroll":
		if input.DX == nil && input.DY == nil {
			return "", "", errors.New("scroll requires dx or dy")
		}
		payload["action_type"] = "SCROLL"
		if input.DX != nil {
			payload["dx"] = *input.DX
		}
		if input.DY != nil {
			payload["dy"] = *input.DY
		}
	case "type":
		if input.Text == "" {
			return "", "", errors.New("type requires non-empty text")
		}
		payload["action_type"] = "TYPING"
		payload["text"] = input.Text
	case "press", "key_down", "key_up":
		key := strings.TrimSpace(input.Key)
		if key == "" {
			return "", "", fmt.Errorf("%s requires non-empty key", action)
		}
		switch action {
		case "press":
			payload["action_type"] = "PRESS"
		case "key_down":
			payload["action_type"] = "KEY_DOWN"
		case "key_up":
			payload["action_type"] = "KEY_UP"
		}
		payload["key"] = key
	case "hotkey":
		if len(input.Keys) == 0 {
			return "", "", errors.New("hotkey requires a non-empty keys list")
		}
		cleaned := make([]string, 0, len(input.Keys))
		for _, k := range input.Keys {
			trimmed := strings.TrimSpace(k)
			if trimmed == "" {
				return "", "", errors.New("hotkey keys must not contain empty strings")
			}
			cleaned = append(cleaned, trimmed)
		}
		payload["action_type"] = "HOTKEY"
		payload["keys"] = cleaned
	case "wait":
		if input.Duration == nil || *input.Duration <= 0 || *input.Duration > 60 {
			return "", "", errors.New("wait requires duration in (0, 60] seconds")
		}
		payload["action_type"] = "WAIT"
		payload["duration"] = *input.Duration
	default:
		return "", "", fmt.Errorf("unsupported computer_use action %q", input.Action)
	}

	encoded, err := json.Marshal(map[string]any{"action": payload})
	if err != nil {
		return "", "", err
	}
	return "browser_gui_execute_action", string(encoded), nil
}

// validateMouseButton 限制鼠标按键取值为标准三键，避免把无效按键名传给底层 worker。
func validateMouseButton(button string) error {
	switch button {
	case "left", "right", "middle":
		return nil
	default:
		return fmt.Errorf("unsupported mouse button %q (must be left, right, or middle)", button)
	}
}
