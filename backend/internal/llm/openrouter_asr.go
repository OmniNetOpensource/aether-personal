// 本文件封装基于 OpenRouter 专用转写接口（/audio/transcriptions）的语音转文字客户端，供实时分段听写调用。

package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// 默认使用中文与方言表现领先、低成本的 Qwen-Audio-3.1-ASR Flash；10 MiB 上限可容纳超 5 分钟 16kHz 单声道 WAV。
const (
	OpenRouterASRModel            = "qwen/qwen-audio-3.1-asr-flash"
	MaxOpenRouterASRBytes         = 10 << 20
	maxOpenRouterASRResponseBytes = 1 << 20
)

// TranscribeOpenRouterAudio 通过 OpenRouter /audio/transcriptions 接口将单段音频转写为纯文本；纯静音未识别到内容时返回空串。
func TranscribeOpenRouterAudio(
	ctx context.Context,
	client *http.Client,
	config Config,
	model string,
	format string,
	audio []byte,
) (string, error) {
	if config.APIKey == "" || strings.TrimSpace(config.BaseURL) == "" {
		return "", fmt.Errorf("OpenRouter ASR requires OpenRouter API config")
	}
	if len(audio) == 0 {
		return "", fmt.Errorf("audio input is empty")
	}
	if len(audio) > MaxOpenRouterASRBytes {
		return "", fmt.Errorf("audio size %d exceeds %d byte limit", len(audio), MaxOpenRouterASRBytes)
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		return "", fmt.Errorf("audio format is required")
	}
	if model == "" {
		model = OpenRouterASRModel
	}
	if client == nil {
		client = &http.Client{}
	}

	endpoint := strings.TrimRight(config.BaseURL, "/") + "/audio/transcriptions"
	payload := map[string]any{
		"model": model,
		"input_audio": map[string]string{
			"data":   base64.StdEncoding.EncodeToString(audio),
			"format": format,
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal OpenRouter ASR request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("build OpenRouter ASR request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+config.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aether")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request OpenRouter ASR: %w", err)
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOpenRouterASRResponseBytes))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("read OpenRouter ASR response: %w", readErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("close OpenRouter ASR response: %w", closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenRouter ASR returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return "", fmt.Errorf("decode OpenRouter ASR response: %w", err)
	}
	return strings.TrimSpace(parsed.Text), nil
}
