// 本文件定义统一的 computer_use 工具：在原有 X11 桌面视觉截图与键鼠动作之外，集成直连沙箱 Chrome CDP 的浏览器语义动作（快照、导航、标签页、按 ref 点击、批量填表与加密凭据域名校验直填）。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/google/uuid"
)

// ComputerUseName 是通用 Linux 桌面视觉键鼠与 Chrome 语义操控工具的对外名称。
const ComputerUseName = "computer_use"

const maxBrowserFormFields = 30

// computerUseInput 定义模型调用 computer_use 时的扁平参数结构，同时覆盖 X11 键鼠动作与 Chrome CDP 语义动作。
type computerUseInput struct {
	Action string `json:"action"`

	// X11 视觉键鼠动作参数（所有可选数值用指针区分“未传”与“0”）。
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

	// Chrome CDP 浏览器语义动作参数。
	URL               string                     `json:"url"`
	Ref               string                     `json:"ref"`
	TabAction         string                     `json:"tab_action"`
	TabIndex          *int                       `json:"tab_index"`
	IncludeScreenshot bool                       `json:"include_screenshot"`
	Fields            []sandbox.BrowserFormField `json:"fields"`
	SubmitRef         string                     `json:"submit_ref"`
	PressEnter        bool                       `json:"press_enter"`
}

// computerUseTool 将 Chrome CDP 语义操控与 X11 桌面视觉键鼠收口为单个工具：网页优先用 browser_*，视觉/非浏览器窗口用截图坐标兜底。
var computerUseTool = Tool{
	Name:       ComputerUseName,
	StatusText: "正在操作云电脑",
	Definition: functionDefinition(
		ComputerUseName,
		"Control the personal Linux desktop (X11 1440x900 display) and its persistent Chrome browser. For web pages, prefer the semantic browser_* actions (fast, UTF-8/Chinese safe, React/Vue compatible, and supports domain-verified credential autofill): browser_navigate (go to URL or back/forward/reload and return snapshot), browser_snapshot (get compact interactive elements with e1/e2 refs + page text, optionally with include_screenshot=true), browser_click (click by ref), browser_fill_form (fill 1-30 fields in one call, including saved credentials via credential_id + credential_field without exposing passwords, plus optional submit_ref/press_enter), and browser_tabs (list/switch/new/close tabs). Use X11 GUI actions (screenshot, click, double_click, right_click, move, drag, scroll, type, press, hotkey, wait) for visual verification, canvas/captcha widgets, or non-browser desktop apps. Tool calls in one turn run concurrently without guaranteed order, so run dependent steps via run_code or across turns.",
		toolParams{
			Properties: map[string]toolParam{
				"action": {
					Type: "string",
					Enum: []string{
						"browser_snapshot", "browser_navigate", "browser_tabs", "browser_click", "browser_fill_form",
						"screenshot", "click", "double_click", "right_click", "move", "move_rel",
						"drag", "drag_rel", "mouse_down", "mouse_up", "scroll", "type", "press",
						"key_down", "key_up", "hotkey", "wait",
					},
					Description: "Browser semantic action (browser_*) or X11 desktop action to perform",
				},
				"url": {
					Type:        "string",
					Description: "Target http(s) URL (or 'back', 'forward', 'reload') for browser_navigate, or optional URL for browser_tabs(tab_action='new')",
				},
				"ref": {
					Type:        "string",
					Description: "Element ref (e.g. 'e3') returned by browser_snapshot/browser_navigate, required for browser_click",
				},
				"tab_action": {
					Type:        "string",
					Enum:        []string{"list", "switch", "new", "close"},
					Description: "Tab operation for browser_tabs (default 'list')",
				},
				"tab_index": {
					Type:        "integer",
					Minimum:     0,
					Description: "Zero-based tab index for browser_tabs switch/close",
				},
				"include_screenshot": {
					Type:        "boolean",
					Description: "Also attach a viewport screenshot for visual inspection on browser_snapshot/browser_navigate/browser_tabs (default false)",
				},
				"fields": {
					Type:        "array",
					MinItems:    1,
					MaxItems:    30,
					Description: "Fields to fill in one batch for browser_fill_form.",
					Items: &toolParam{
						Type:                 "object",
						AdditionalProperties: false,
						Properties: map[string]toolParam{
							"ref": {
								Type:        "string",
								Description: "Element ref from browser_snapshot (e.g. 'e4')",
							},
							"value": {
								Type:        "string",
								Description: "Text value for textbox/textarea/contenteditable or option label/value for select (omit when using credential_id)",
							},
							"checked": {
								Type:        "boolean",
								Description: "Target checked state for checkbox/radio/switch",
							},
							"slowly": {
								Type:        "boolean",
								Description: "Type character-by-character instead of instant fill (useful for split 6-box OTP inputs or custom keystroke listeners)",
							},
							"credential_id": {
								Type:        "string",
								Description: "UUID of a saved website credential from credentials(action='list') or credential_event; backend decrypts and verifies page domain match automatically",
							},
							"credential_field": {
								Type:        "string",
								Enum:        []string{"username", "password"},
								Description: "Required when credential_id is set: fills username or decrypted password directly into the target ref (password enforces <input type='password'>)",
							},
						},
						Required: []string{"ref"},
					},
				},
				"submit_ref": {
					Type:        "string",
					Description: "Optional button ref to click immediately after filling all fields in browser_fill_form",
				},
				"press_enter": {
					Type:        "boolean",
					Description: "Optional: press Enter after filling fields in browser_fill_form when submit_ref is not set",
				},
				"x": {
					Type:        "number",
					Description: "Absolute horizontal pixel coordinate (0..1439) for X11 move/drag/click/double_click/right_click",
				},
				"y": {
					Type:        "number",
					Description: "Absolute vertical pixel coordinate (0..899) for X11 move/drag/click/double_click/right_click",
				},
				"x_offset": {
					Type:        "number",
					Description: "Relative horizontal pixel offset for X11 move_rel/drag_rel",
				},
				"y_offset": {
					Type:        "number",
					Description: "Relative vertical pixel offset for X11 move_rel/drag_rel",
				},
				"button": {
					Type:        "string",
					Enum:        []string{"left", "right", "middle"},
					Description: "Mouse button for X11 click/mouse_down/mouse_up",
				},
				"num_clicks": {
					Type:        "integer",
					Description: "Click count for X11 click (default 1)",
				},
				"dx": {
					Type:        "number",
					Description: "Horizontal scroll delta for X11 scroll",
				},
				"dy": {
					Type:        "number",
					Description: "Vertical scroll delta for X11 scroll",
				},
				"text": {
					Type:        "string",
					Description: "Literal ASCII text to type for X11 type",
				},
				"key": {
					Type:        "string",
					Description: "Single key name (for example Enter, Tab, Escape, BackSpace) for X11 press/key_down/key_up",
				},
				"keys": {
					Type:        "array",
					Items:       &toolParam{Type: "string"},
					Description: `Key combination list (for example ["ctrl", "l"]) for X11 hotkey`,
				},
				"duration": {
					Type:        "number",
					Description: "Seconds to pause (0 < duration <= 60) for X11 wait",
				},
			},
			Required: []string{"action"},
		},
	),
	OutsideTransaction: true,
	ContentArray:       true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		var input computerUseInput
		if err := decodeArguments(json.RawMessage(arguments), &input); err != nil {
			return "Error: " + err.Error(), nil
		}
		action := strings.ToLower(strings.TrimSpace(input.Action))
		if action == "" {
			return "Error: action is required", nil
		}
		if strings.HasPrefix(action, "browser_") {
			req, err := parseBrowserRequest(action, input)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return deps.Sandbox.BrowserAction(ctx, userID, req)
		}
		mcpTool, mcpArgs, err := translateDesktopAction(action, input)
		if err != nil {
			return "Error: " + err.Error(), nil
		}
		return deps.Sandbox.Call(ctx, userID, mcpTool, mcpArgs)
	},
}

// parseBrowserRequest 校验 Chrome CDP 浏览器语义动作的参数边界，确保模型传错字段时能得到清晰报错。
func parseBrowserRequest(action string, input computerUseInput) (sandbox.BrowserRequest, error) {
	req := sandbox.BrowserRequest{
		Action:            action,
		IncludeScreenshot: input.IncludeScreenshot,
	}
	switch action {
	case "browser_snapshot":
		return req, nil

	case "browser_navigate":
		target := strings.TrimSpace(input.URL)
		if target == "" {
			return req, errors.New("browser_navigate requires url (http://, https://, back, forward, or reload)")
		}
		lower := strings.ToLower(target)
		if lower != "back" && lower != "forward" && lower != "reload" &&
			!strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			return req, errors.New("browser_navigate url must start with http:// or https://, or be back/forward/reload")
		}
		if lower == "back" || lower == "forward" || lower == "reload" {
			target = lower
		}
		req.URL = target
		return req, nil

	case "browser_tabs":
		tabAction := strings.ToLower(strings.TrimSpace(input.TabAction))
		if tabAction == "" {
			tabAction = "list"
		}
		switch tabAction {
		case "list":
		case "switch":
			if input.TabIndex == nil || *input.TabIndex < 0 {
				return req, errors.New("browser_tabs(tab_action='switch') requires a non-negative tab_index")
			}
			req.TabIndex = input.TabIndex
		case "new":
			if target := strings.TrimSpace(input.URL); target != "" {
				lower := strings.ToLower(target)
				if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
					return req, errors.New("browser_tabs(tab_action='new') url must start with http:// or https://")
				}
				req.URL = target
			}
		case "close":
			if input.TabIndex != nil {
				if *input.TabIndex < 0 {
					return req, errors.New("tab_index must be non-negative")
				}
				req.TabIndex = input.TabIndex
			}
		default:
			return req, fmt.Errorf("unsupported tab_action %q (must be list, switch, new, or close)", input.TabAction)
		}
		req.TabAction = tabAction
		return req, nil

	case "browser_click":
		ref := strings.TrimSpace(input.Ref)
		if ref == "" {
			return req, errors.New("browser_click requires ref (e.g. 'e3')")
		}
		req.Ref = ref
		return req, nil

	case "browser_fill_form":
		if len(input.Fields) == 0 || len(input.Fields) > maxBrowserFormFields {
			return req, fmt.Errorf("browser_fill_form requires between 1 and %d fields", maxBrowserFormFields)
		}
		cleanedFields := make([]sandbox.BrowserFormField, 0, len(input.Fields))
		for index, raw := range input.Fields {
			ref := strings.TrimSpace(raw.Ref)
			if ref == "" {
				return req, fmt.Errorf("fields[%d].ref is required", index)
			}
			credID := strings.TrimSpace(raw.CredentialID)
			credField := strings.TrimSpace(raw.CredentialField)
			if credID != "" {
				if _, err := uuid.Parse(credID); err != nil {
					return req, fmt.Errorf("fields[%d].credential_id must be a valid UUID", index)
				}
				if credField != "username" && credField != "password" {
					return req, fmt.Errorf("fields[%d].credential_field must be username or password when credential_id is set", index)
				}
				if raw.Value != "" || raw.Checked != nil {
					return req, fmt.Errorf("fields[%d]: do not pass value or checked together with credential_id", index)
				}
			} else if credField != "" {
				return req, fmt.Errorf("fields[%d].credential_id is required when credential_field is set", index)
			}
			cleanedFields = append(cleanedFields, sandbox.BrowserFormField{
				Ref:             ref,
				Value:           raw.Value,
				Checked:         raw.Checked,
				Slowly:          raw.Slowly,
				CredentialID:    credID,
				CredentialField: credField,
			})
		}
		req.Fields = cleanedFields
		req.SubmitRef = strings.TrimSpace(input.SubmitRef)
		req.PressEnter = input.PressEnter
		return req, nil

	default:
		return req, fmt.Errorf("unsupported computer_use action %q", action)
	}
}

// translateDesktopAction 校验通用 X11 键鼠动作参数并转换为 aiod 实际接受的 MCP 工具名与 JSON 载荷，避免字段猜错触发 422。
func translateDesktopAction(action string, input computerUseInput) (string, string, error) {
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
