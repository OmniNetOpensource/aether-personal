// 本文件解析 RFB 3.8 流：只读模式仅放行画面协商与刷新并丢弃剪贴板，控制模式按白名单放行键鼠输入与剪贴板。

package httpapi

import (
	"encoding/binary"
	"errors"
	"io"
)

const maxDesktopClipboardBytes = 64 << 10

// relayDesktopHandshake 协商共享的 RFB 3.8 显示连接；应用和 FC 已完成两层鉴权。
func relayDesktopHandshake(provider, viewer io.ReadWriter) error {
	version := make([]byte, 12)
	for _, endpoints := range [][2]io.ReadWriter{{provider, viewer}, {viewer, provider}} {
		if _, err := io.ReadFull(endpoints[0], version); err != nil {
			return err
		}
		if string(version) != "RFB 003.008\n" {
			return errors.New("unsupported desktop handshake")
		}
		if _, err := endpoints[1].Write(version); err != nil {
			return err
		}
	}
	security := make([]byte, 1)
	if _, err := io.ReadFull(provider, security); err != nil {
		return err
	}
	count := int(security[0])
	if count == 0 || count > 32 {
		return errors.New("unsupported desktop security")
	}
	security = append(security, make([]byte, count)...)
	if _, err := io.ReadFull(provider, security[1:]); err != nil {
		return err
	}
	// VNC 仅接受已经通过应用与 FC 鉴权的代理连接，不向浏览器泄露云端凭证。
	found := false
	for _, kind := range security[1:] {
		if kind == 1 {
			found = true
		}
	}
	if !found {
		return errors.New("unsupported desktop security")
	}
	if _, err := viewer.Write([]byte{1, 1}); err != nil {
		return err
	}
	if _, err := io.ReadFull(viewer, security[:1]); err != nil {
		return err
	}
	if security[0] != 1 {
		return errors.New("unsupported desktop security selection")
	}
	if _, err := provider.Write(security[:1]); err != nil {
		return err
	}
	result := make([]byte, 4)
	if _, err := io.ReadFull(provider, result); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(result) != 0 {
		return errors.New("desktop authentication failed")
	}
	if _, err := viewer.Write(result); err != nil {
		return err
	}
	if _, err := io.ReadFull(viewer, security[:1]); err != nil {
		return err
	}
	if security[0] != 1 {
		return errors.New("desktop must use shared mode")
	}
	if _, err := provider.Write(security[:1]); err != nil {
		return err
	}
	initial := make([]byte, 24)
	if _, err := io.ReadFull(provider, initial); err != nil {
		return err
	}
	nameLength := binary.BigEndian.Uint32(initial[20:24])
	if nameLength > 4096 {
		return errors.New("desktop name exceeds limit")
	}
	initial = append(initial, make([]byte, int(nameLength))...)
	if _, err := io.ReadFull(provider, initial[24:]); err != nil {
		return err
	}
	_, err := viewer.Write(initial)
	return err
}

// relayDesktopRequests 按字节流读取客户端消息，不能把 WebSocket 帧边界当成 RFB 消息边界。
// allowInput 为 false 时保持严格只读；为 true 时按白名单放行键鼠（含扩展鼠标与 QEMU 扩展按键）和剪贴板。
func relayDesktopRequests(provider io.Writer, viewer io.Reader, allowInput bool) error {
	buffer := make([]byte, 8<<10)
	for {
		if _, err := io.ReadFull(viewer, buffer[:1]); err != nil {
			return err
		}
		length := 0
		switch buffer[0] {
		case 0:
			length = 20 // SetPixelFormat
			if _, err := io.ReadFull(viewer, buffer[1:length]); err != nil {
				return err
			}
		case 2:
			if _, err := io.ReadFull(viewer, buffer[1:4]); err != nil {
				return err
			}
			count := int(binary.BigEndian.Uint16(buffer[2:4]))
			if count > 1024 {
				return errors.New("too many desktop encodings")
			}
			length = 4 + 4*count
			if _, err := io.ReadFull(viewer, buffer[4:length]); err != nil {
				return err
			}
		case 3, 150:
			length = 10 // FramebufferUpdateRequest / EnableContinuousUpdates
			if _, err := io.ReadFull(viewer, buffer[1:length]); err != nil {
				return err
			}
		case 4:
			if !allowInput {
				return errors.New("desktop input is not allowed")
			}
			length = 8 // KeyEvent
			if _, err := io.ReadFull(viewer, buffer[1:length]); err != nil {
				return err
			}
		case 5:
			if !allowInput {
				return errors.New("desktop input is not allowed")
			}
			// 标准 PointerEvent 占 6 字节；当按键掩码最高位（0x80）置位时为扩展鼠标事件，额外多 1 字节高阶掩码。
			if _, err := io.ReadFull(viewer, buffer[1:6]); err != nil {
				return err
			}
			length = 6
			if buffer[1]&0x80 != 0 {
				if _, err := io.ReadFull(viewer, buffer[6:7]); err != nil {
					return err
				}
				length = 7
			}
		case 6:
			// ClientCutText（含负数长度的 Extended Clipboard）：只读模式消费并丢弃，控制模式校验上限后流式转发。
			if _, err := io.ReadFull(viewer, buffer[1:8]); err != nil {
				return err
			}
			payloadLength := int64(int32(binary.BigEndian.Uint32(buffer[4:8])))
			if payloadLength < 0 {
				payloadLength = -payloadLength
			}
			if payloadLength > maxDesktopClipboardBytes {
				return errors.New("desktop clipboard exceeds limit")
			}
			if !allowInput {
				if _, err := io.CopyN(io.Discard, viewer, payloadLength); err != nil {
					return err
				}
				continue
			}
			if _, err := provider.Write(buffer[:8]); err != nil {
				return err
			}
			if _, err := io.CopyN(provider, viewer, payloadLength); err != nil {
				return err
			}
			continue
		case 248:
			if _, err := io.ReadFull(viewer, buffer[1:9]); err != nil {
				return err
			}
			if buffer[8] > 64 {
				return errors.New("desktop fence exceeds limit")
			}
			length = 9 + int(buffer[8])
			if _, err := io.ReadFull(viewer, buffer[9:length]); err != nil {
				return err
			}
		case 255:
			if !allowInput {
				return errors.New("desktop input is not allowed")
			}
			// 仅放行 QEMU Extended Key Event（子类型 0，固定 12 字节），拒绝其他私有扩展指令。
			if _, err := io.ReadFull(viewer, buffer[1:2]); err != nil {
				return err
			}
			if buffer[1] != 0 {
				return errors.New("unsupported desktop extended message")
			}
			length = 12
			if _, err := io.ReadFull(viewer, buffer[2:length]); err != nil {
				return err
			}
		default:
			return errors.New("desktop input is not allowed")
		}
		if _, err := provider.Write(buffer[:length]); err != nil {
			return err
		}
	}
}
