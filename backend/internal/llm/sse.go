// 本文件负责各协议共用的 SSE 接收：逐块读取事件流，合并每个事件的载荷并限制累计响应大小。

package llm

import (
	"bufio"
	"bytes"
	"io"
	"strings"
)

// MaxResponseBytes 是流式分片累计的上限（8 MiB），超出按无效响应处理。
const MaxResponseBytes = 8 << 20

// ReadSSEPayloads 逐行读取 SSE 事件流，合并每个事件的 data 行并返回全部分片与原始字节。
// 返回的 truncated 表示累计原始字节超过上限；流被中途断开时读错误原样返回，调用方按可重试的传输失败处理。
func ReadSSEPayloads(body io.Reader) (payloads [][]byte, captured []byte, truncated bool, err error) {
	return ReadSSEStream(body, nil)
}

// ReadSSEStream 边读取 SSE 事件流边将每个完整事件的载荷实时回调给 onPayload，同时保留全部分片供流结束后统一解码与计费。
func ReadSSEStream(body io.Reader, onPayload func(payload []byte)) (payloads [][]byte, captured []byte, truncated bool, err error) {
	reader := bufio.NewReaderSize(body, 32*1024)
	var raw bytes.Buffer
	var dataLines []string
	// flushEvent 在事件之间的空行处把已攒的 data 行合成一条完整载荷，并立即交给流式回调。
	flushEvent := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := []byte(strings.Join(dataLines, "\n"))
		payloads = append(payloads, payload)
		dataLines = nil
		if onPayload != nil {
			onPayload(payload)
		}
	}
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			raw.WriteString(line)
			if raw.Len() > MaxResponseBytes {
				return payloads, raw.Bytes()[:MaxResponseBytes], true, nil
			}
			trimmed := strings.TrimRight(line, "\r\n")
			switch {
			case trimmed == "":
				flushEvent()
			case strings.HasPrefix(trimmed, "data:"):
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
			}
		}
		if readErr == io.EOF {
			flushEvent()
			return payloads, raw.Bytes(), false, nil
		}
		if readErr != nil {
			return payloads, raw.Bytes(), false, readErr
		}
	}
}
