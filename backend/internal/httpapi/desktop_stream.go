// 本文件按 WebSocket 帧只读转发 H.264 桌面视频流：下行对慢客户端按关键帧边界丢帧防延迟累积，上行持续监听断连并拒绝一切输入。

package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/errgroup"
)

const (
	desktopStreamProtocol    = "h264v1"
	desktopWidth             = 1024
	desktopHeight            = 768
	desktopVideoHeaderBytes  = 9
	desktopVideoFlagKeyframe = 0x01
	// 容纳约 1.5 秒（30 FPS 下 1 个完整 GOP）的跨国网络抖动与突发帧，避免轻微拥塞就丢弃整段 P 帧。
	desktopVideoQueueSize = 45
	// 新关键帧到来时若队列已有超过 ~260ms 的旧帧积压，先清空旧帧直达最新画面。
	desktopKeyframeFlushDepth = 8
	desktopWriteTimeout       = 15 * time.Second
)

// relayDesktopDownstream 从沙箱读取 H.264 二进制视频帧并由单一写协程串行写回浏览器。
// 当浏览器端网络拥塞导致有界队列写满时，丢弃旧增量帧直到下一个关键帧到来，避免跨国 TCP 队头阻塞累积延迟。
func relayDesktopDownstream(ctx context.Context, provider, viewer *websocket.Conn) error {
	videoCh := make(chan []byte, desktopVideoQueueSize)

	group, relayCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		waitingKeyframe := true
		for {
			msgType, payload, err := provider.Read(relayCtx)
			if err != nil {
				return err
			}
			if msgType != websocket.MessageBinary || len(payload) <= desktopVideoHeaderBytes {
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

// rejectDesktopInput 持续读取浏览器连接以处理 WebSocket 控制帧与断连，并在收到任意上行消息时立即拒绝。
func rejectDesktopInput(ctx context.Context, viewer *websocket.Conn) error {
	_, _, err := viewer.Read(ctx)
	if err != nil {
		return err
	}
	return errors.New("desktop input is not allowed")
}
