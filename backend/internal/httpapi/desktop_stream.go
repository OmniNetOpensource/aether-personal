// 本文件按 WebSocket 帧转发 H.264 桌面流与控制指令：下行对慢客户端按关键帧边界丢帧防延迟累积，上行按白名单严格隔离只读与控制模式。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"golang.org/x/sync/errgroup"
)

const (
	desktopStreamProtocol     = "h264v1"
	desktopWidth              = 1024
	desktopHeight             = 768
	desktopVideoHeaderBytes   = 9
	desktopVideoFlagKeyframe  = 0x01
	// 容纳约 1.5 秒（30 FPS 下 1 个完整 GOP）的跨国网络抖动与突发帧，避免轻微拥塞就丢弃整段 P 帧。
	desktopVideoQueueSize     = 45
	// 新关键帧到来时若队列已有超过 ~260ms 的旧帧积压，先清空旧帧直达最新画面。
	desktopKeyframeFlushDepth = 8
	desktopWriteTimeout       = 15 * time.Second
	maxDesktopClipboardBytes  = 64 << 10
	maxDesktopTextBytes       = 4 << 10
)

type desktopClipboardMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type desktopControlMessage struct {
	Type   string `json:"type"`
	X      int    `json:"x,omitempty"`
	Y      int    `json:"y,omitempty"`
	Button int    `json:"button,omitempty"`
	Down   bool   `json:"down,omitempty"`
	DX     int    `json:"dx,omitempty"`
	DY     int    `json:"dy,omitempty"`
	Keysym int    `json:"keysym,omitempty"`
	Text   string `json:"text,omitempty"`
}

// relayDesktopDownstream 从沙箱读取 H.264 视频帧与剪贴板事件并由单一写协程串行写回浏览器。
// 当浏览器端网络拥塞导致有界队列写满时，丢弃旧增量帧直到下一个关键帧到来，避免跨国 TCP 队头阻塞累积延迟。
func relayDesktopDownstream(ctx context.Context, provider, viewer *websocket.Conn, allowClipboard bool) error {
	videoCh := make(chan []byte, desktopVideoQueueSize)
	textCh := make(chan []byte, 4)

	group, relayCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		waitingKeyframe := true
		for {
			msgType, payload, err := provider.Read(relayCtx)
			if err != nil {
				return err
			}
			switch msgType {
			case websocket.MessageBinary:
				if len(payload) <= desktopVideoHeaderBytes {
					continue
				}
				isKey := payload[0]&desktopVideoFlagKeyframe != 0
				if waitingKeyframe && !isKey {
					continue
				}
				if isKey {
					if enqueueKeyframe(videoCh, payload) {
						waitingKeyframe = false
					}
					continue
				}
				select {
				case videoCh <- payload:
				default:
					// 浏览器消费变慢导致队列满：立刻进入等关键帧态，跳过后续依赖已断的 P 帧。
					waitingKeyframe = true
				}
			case websocket.MessageText:
				if !allowClipboard {
					continue
				}
				encoded, ok := sanitizeDesktopClipboard(payload)
				if !ok {
					continue
				}
				select {
				case textCh <- encoded:
				default:
					select {
					case <-textCh:
					default:
					}
					select {
					case textCh <- encoded:
					default:
					}
				}
			}
		}
	})

	group.Go(func() error {
		for {
			select {
			case <-relayCtx.Done():
				return relayCtx.Err()
			case frame := <-videoCh:
				writeCtx, stopWrite := context.WithTimeout(relayCtx, desktopWriteTimeout)
				err := viewer.Write(writeCtx, websocket.MessageBinary, frame)
				stopWrite()
				if err != nil {
					return err
				}
			case text := <-textCh:
				writeCtx, stopWrite := context.WithTimeout(relayCtx, desktopWriteTimeout)
				err := viewer.Write(writeCtx, websocket.MessageText, text)
				stopWrite()
				if err != nil {
					return err
				}
			}
		}
	})

	return group.Wait()
}

// enqueueKeyframe 优先保证最新关键帧进入发送队列；若队列已满或已有明显旧帧积压则先清空再入队，让慢客户端立刻跳到最新画面。
func enqueueKeyframe(videoCh chan []byte, frame []byte) bool {
	if len(videoCh) <= desktopKeyframeFlushDepth {
		select {
		case videoCh <- frame:
			return true
		default:
		}
	}
	for {
		select {
		case <-videoCh:
		default:
			select {
			case videoCh <- frame:
				return true
			default:
				return false
			}
		}
	}
}

// sanitizeDesktopClipboard 只放行合法 UTF-8 且在上限内的下行剪贴板文本消息。
func sanitizeDesktopClipboard(raw []byte) ([]byte, bool) {
	var msg desktopClipboardMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, false
	}
	if msg.Type != "clipboard" || len(msg.Text) == 0 || len(msg.Text) > maxDesktopClipboardBytes || !utf8.ValidString(msg.Text) {
		return nil, false
	}
	encoded, err := json.Marshal(msg)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

// relayDesktopControl 读取浏览器上行控制指令：只读模式拒绝一切输入，控制模式严格校验范围后重新序列化转发。
func relayDesktopControl(ctx context.Context, provider, viewer *websocket.Conn, allowInput bool) error {
	for {
		msgType, payload, err := viewer.Read(ctx)
		if err != nil {
			return err
		}
		if msgType != websocket.MessageText {
			return errors.New("desktop binary input is not allowed")
		}
		if !allowInput {
			return errors.New("desktop input is not allowed")
		}
		encoded, err := validateDesktopControl(payload)
		if err != nil {
			return err
		}
		writeCtx, stopWrite := context.WithTimeout(ctx, desktopWriteTimeout)
		err = provider.Write(writeCtx, websocket.MessageText, encoded)
		stopWrite()
		if err != nil {
			return err
		}
	}
}

// validateDesktopControl 按白名单检查客户端键鼠、中文输入与剪贴板指令并剥离多余字段。
func validateDesktopControl(raw []byte) ([]byte, error) {
	var msg desktopControlMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, errors.New("invalid desktop control message")
	}
	var clean any
	switch msg.Type {
	case "mouse_move":
		if msg.X < 0 || msg.X >= desktopWidth || msg.Y < 0 || msg.Y >= desktopHeight {
			return nil, errors.New("desktop mouse coordinates out of range")
		}
		clean = struct {
			Type string `json:"type"`
			X    int    `json:"x"`
			Y    int    `json:"y"`
		}{Type: msg.Type, X: msg.X, Y: msg.Y}
	case "mouse_button":
		if msg.X < 0 || msg.X >= desktopWidth || msg.Y < 0 || msg.Y >= desktopHeight || msg.Button < 1 || msg.Button > 5 {
			return nil, errors.New("desktop mouse button out of range")
		}
		clean = struct {
			Type   string `json:"type"`
			X      int    `json:"x"`
			Y      int    `json:"y"`
			Button int    `json:"button"`
			Down   bool   `json:"down"`
		}{Type: msg.Type, X: msg.X, Y: msg.Y, Button: msg.Button, Down: msg.Down}
	case "mouse_wheel":
		if msg.X < 0 || msg.X >= desktopWidth || msg.Y < 0 || msg.Y >= desktopHeight || msg.DX < -10 || msg.DX > 10 || msg.DY < -10 || msg.DY > 10 {
			return nil, errors.New("desktop mouse wheel out of range")
		}
		clean = struct {
			Type string `json:"type"`
			X    int    `json:"x"`
			Y    int    `json:"y"`
			DX   int    `json:"dx"`
			DY   int    `json:"dy"`
		}{Type: msg.Type, X: msg.X, Y: msg.Y, DX: msg.DX, DY: msg.DY}
	case "key":
		if msg.Keysym <= 0 || msg.Keysym > 0x1FFFFFFF {
			return nil, errors.New("desktop keysym out of range")
		}
		clean = struct {
			Type   string `json:"type"`
			Keysym int    `json:"keysym"`
			Down   bool   `json:"down"`
		}{Type: msg.Type, Keysym: msg.Keysym, Down: msg.Down}
	case "text":
		if len(msg.Text) == 0 || len(msg.Text) > maxDesktopTextBytes || !utf8.ValidString(msg.Text) {
			return nil, errors.New("desktop text exceeds limit")
		}
		clean = struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{Type: msg.Type, Text: msg.Text}
	case "clipboard":
		if len(msg.Text) > maxDesktopClipboardBytes || !utf8.ValidString(msg.Text) {
			return nil, errors.New("desktop clipboard exceeds limit")
		}
		clean = desktopClipboardMessage{Type: msg.Type, Text: msg.Text}
	case "release_all":
		clean = struct {
			Type string `json:"type"`
		}{Type: msg.Type}
	default:
		return nil, errors.New("unsupported desktop control message")
	}
	return json.Marshal(clean)
}
