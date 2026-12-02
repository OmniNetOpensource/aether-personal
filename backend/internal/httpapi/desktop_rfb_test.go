// 本文件验证 RFB 代理在只读与控制两种模式下的协议边界，确保不放行非法控制消息且准确解析扩展鼠标、扩展按键与剪贴板帧长。

package httpapi

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

// TestRelayDesktopRequestsReadOnlyBlocksInput 验证只读模式丢弃剪贴板、放行画面刷新并拒绝一切键鼠控制报文。
func TestRelayDesktopRequestsReadOnlyBlocksInput(t *testing.T) {
	// 构造一条 FramebufferUpdateRequest(10B) + 一条 ClientCutText(8B + 4B) 的混合流，只读模式应仅转发前者。
	var input bytes.Buffer
	fbReq := []byte{3, 1, 0, 0, 0, 0, 4, 0, 3, 0}
	input.Write(fbReq)
	input.Write([]byte{6, 0, 0, 0, 0, 0, 0, 4, 't', 'e', 's', 't'})

	var out bytes.Buffer
	err := relayDesktopRequests(&out, &input, false)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
	if !bytes.Equal(out.Bytes(), fbReq) {
		t.Fatalf("unexpected forwarded bytes: got %x, want %x", out.Bytes(), fbReq)
	}

	// 只读模式收到 KeyEvent、PointerEvent、QEMUExtendedKeyEvent 时均必须拒绝。
	blocked := [][]byte{
		{4, 1, 0, 0, 0, 0, 0, 65},
		{5, 1, 0, 10, 0, 20},
		{255, 0, 0, 1, 0, 0, 0, 65, 0, 0, 0, 30},
	}
	for _, packet := range blocked {
		var dst bytes.Buffer
		if err := relayDesktopRequests(&dst, bytes.NewReader(packet), false); err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("expected read-only rejection for msg type %d, got %v", packet[0], err)
		}
	}
}

// TestRelayDesktopRequestsControlForwardsInput 验证控制模式完整按字节长度转发键鼠、扩展鼠标、QEMU 扩展按键与剪贴板报文。
func TestRelayDesktopRequestsControlForwardsInput(t *testing.T) {
	var input bytes.Buffer
	// KeyEvent (8B)
	input.Write([]byte{4, 1, 0, 0, 0, 0, 0, 0x61})
	// Standard PointerEvent (6B, high bit of mask = 0)
	input.Write([]byte{5, 0x01, 0x01, 0x00, 0x00, 0x80})
	// Extended PointerEvent (7B, high bit of mask = 1)
	input.Write([]byte{5, 0x81, 0x01, 0x20, 0x00, 0x90, 0x02})
	// QEMU Extended Key Event (12B, sub-type 0)
	input.Write([]byte{255, 0, 0, 1, 0, 0, 0, 0x61, 0, 0, 0, 0x1e})
	// Extended Clipboard (negative length = -4)
	extClip := make([]byte, 8+4)
	extClip[0] = 6
	extLen := int32(-4)
	binary.BigEndian.PutUint32(extClip[4:8], uint32(extLen))
	copy(extClip[8:], []byte{0x01, 0x02, 0x03, 0x04})
	input.Write(extClip)

	expected := append([]byte(nil), input.Bytes()...)
	var out bytes.Buffer
	err := relayDesktopRequests(&out, &input, true)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
	if !bytes.Equal(out.Bytes(), expected) {
		t.Fatalf("forwarded bytes mismatch: got %x, want %x", out.Bytes(), expected)
	}

	// 未知 QEMU 子类型或未知消息类型即使在控制模式下也必须拒绝。
	invalid := [][]byte{
		{255, 1, 0, 0},
		{250, 1, 2, 3},
	}
	for _, packet := range invalid {
		var dst bytes.Buffer
		if err := relayDesktopRequests(&dst, bytes.NewReader(packet), true); err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("expected rejection for invalid control packet %x, got %v", packet, err)
		}
	}
}
