// 本文件实现基于 Google Gemini 原生音频理解的语音转写（ASR）：通过 inlineData 传入压缩音频并输出带时间戳的忠实逐字稿。

package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// 默认使用低延迟、低成本的 Gemini 3.5 Flash-Lite；14 MiB 原始字节经 Base64 编码后低于 Gemini 20 MiB inlineData 上限。
const (
	GeminiASRModel      = "gemini-3.5-flash-lite"
	MaxGeminiASRBytes   = 14 << 20
	maxASRResponseBytes = 4 << 20
)

// ASRResult 保存单次音频转写的带时间戳逐字稿、所用模型及 Token 消耗。
type ASRResult struct {
	Text         string
	Model        string
	InputTokens  int32
	OutputTokens int32
}

// transcriptTimestampRe 匹配行内或行首的 [MM:SS] 与 [HH:MM:SS] 时间戳，供分段音频确定性叠加起始偏移。
var transcriptTimestampRe = regexp.MustCompile(`\[(\d{1,2}):(\d{2})(?::(\d{2}))?\]`)

// TranscribeGeminiAudio 调用 Gemini generateContent 的 inlineData 通道转写音频并返回带时间戳的逐字稿。
// 若音频是长视频的切片，传入 offsetSeconds 后会由程序确定性偏移每个时间戳，避免模型口算进位出错。
func TranscribeGeminiAudio(
	ctx context.Context,
	client *http.Client,
	config Config,
	model string,
	mimeType string,
	audio []byte,
	hint string,
	offsetSeconds int,
) (ASRResult, error) {
	if config.Protocol != ProtocolGemini || config.APIKey == "" {
		return ASRResult{}, fmt.Errorf("Gemini ASR requires Gemini API config")
	}
	if len(audio) == 0 {
		return ASRResult{}, fmt.Errorf("audio input is empty")
	}
	if len(audio) > MaxGeminiASRBytes {
		return ASRResult{}, fmt.Errorf("audio size %d exceeds %d byte inline limit", len(audio), MaxGeminiASRBytes)
	}
	if strings.TrimSpace(mimeType) == "" {
		return ASRResult{}, fmt.Errorf("audio MIME type is required")
	}
	if model == "" {
		model = GeminiASRModel
	}
	if client == nil {
		client = &http.Client{}
	}

	// Gemini 多模态请求把媒体段放在指令文本之前，低温度保持逐字忠实度。
	endpoint := strings.TrimRight(config.BaseURL, "/") + "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
	payload := map[string]any{
		"contents": []map[string]any{{
			"role": "user",
			"parts": []map[string]any{
				{
					"inlineData": map[string]string{
						"mimeType": mimeType,
						"data":     base64.StdEncoding.EncodeToString(audio),
					},
				},
				{
					"text": buildASRPrompt(hint),
				},
			},
		}},
		"generationConfig": map[string]any{
			"temperature": 0.1,
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ASRResult{}, fmt.Errorf("marshal Gemini ASR request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return ASRResult{}, fmt.Errorf("build Gemini ASR request: %w", err)
	}
	req.Header.Set("x-goog-api-key", config.APIKey)
	req.Header.Set("User-Agent", "aether")
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return ASRResult{}, fmt.Errorf("request Gemini ASR: %w", err)
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxASRResponseBytes))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return ASRResult{}, fmt.Errorf("read Gemini ASR response: %w", readErr)
	}
	if closeErr != nil {
		return ASRResult{}, fmt.Errorf("close Gemini ASR response: %w", closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		return ASRResult{}, fmt.Errorf("Gemini ASR returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var parsed struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		Usage struct {
			PromptTokenCount     int32 `json:"promptTokenCount"`
			CandidatesTokenCount int32 `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return ASRResult{}, fmt.Errorf("decode Gemini ASR response: %w", err)
	}
	if parsed.PromptFeedback.BlockReason != "" {
		return ASRResult{}, fmt.Errorf("Gemini ASR blocked request: %s", parsed.PromptFeedback.BlockReason)
	}

	var transcript strings.Builder
	for _, candidate := range parsed.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.Thought || part.Text == "" {
				continue
			}
			transcript.WriteString(part.Text)
		}
	}
	text := strings.TrimSpace(transcript.String())
	if text == "" {
		return ASRResult{}, fmt.Errorf("Gemini ASR returned empty transcript")
	}
	if offsetSeconds > 0 {
		text = shiftTranscriptTimestamps(text, offsetSeconds)
	}
	return ASRResult{
		Text:         text,
		Model:        model,
		InputTokens:  parsed.Usage.PromptTokenCount,
		OutputTokens: parsed.Usage.CandidatesTokenCount,
	}, nil
}

// buildASRPrompt 构造面向视频理解的转写指令：保留原语言与标点、按句附带精确时间戳并在多人对话时区分说话人。
func buildASRPrompt(hint string) string {
	var b strings.Builder
	b.WriteString("Transcribe this audio verbatim in its original language(s). Do not summarize, translate, or omit spoken details.\n")
	b.WriteString("Format rules:\n")
	b.WriteString("- Output one line per utterance or short sentence, prefixed with its start timestamp in [MM:SS] (or [HH:MM:SS] if >= 1 hour) relative to the start of this audio file.\n")
	b.WriteString("- Label distinct speakers as Speaker 1, Speaker 2, etc. when multiple voices are present.\n")
	b.WriteString("- Note brief non-speech cues in parentheses only when meaningful (e.g. (laughter), (applause), (music only)). If there is no speech, state that explicitly.\n")
	b.WriteString("- Return only the transcript lines with no preamble or commentary.")
	if trimmed := strings.TrimSpace(hint); trimmed != "" {
		b.WriteString("\nContext hint (names, topic, or terms that may appear): ")
		b.WriteString(trimmed)
	}
	return b.String()
}

// shiftTranscriptTimestamps 把切片内部的相对时间戳确定性偏移为原视频绝对时间，避免模型自行心算时间产生误差。
func shiftTranscriptTimestamps(text string, offsetSeconds int) string {
	return transcriptTimestampRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := transcriptTimestampRe.FindStringSubmatch(match)
		if len(groups) < 4 {
			return match
		}
		var total int
		if groups[3] != "" {
			hours, _ := strconv.Atoi(groups[1])
			minutes, _ := strconv.Atoi(groups[2])
			seconds, _ := strconv.Atoi(groups[3])
			total = hours*3600 + minutes*60 + seconds + offsetSeconds
		} else {
			minutes, _ := strconv.Atoi(groups[1])
			seconds, _ := strconv.Atoi(groups[2])
			total = minutes*60 + seconds + offsetSeconds
		}
		if total >= 3600 {
			return fmt.Sprintf("[%02d:%02d:%02d]", total/3600, (total%3600)/60, total%60)
		}
		return fmt.Sprintf("[%02d:%02d]", total/60, total%60)
	})
}
