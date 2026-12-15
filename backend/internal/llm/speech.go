// 本文件实现文本朗读语音合成：清洗 Markdown 噪音、按段切块调用 OpenRouter /audio/speech 或官方 Gemini 原生 TTS 获取 PCM，并封装为标准 WAV 音频。

package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultTTSSampleRate = 24000
	defaultTTSChunkRunes = 1500
	maxTTSResponseBytes  = 32 << 20
)

var (
	fencedCodeBlockRe   = regexp.MustCompile("(?m)^[ \t]*(?:```|~~~)[^\\n]*\\n[\\s\\S]*?^[ \t]*(?:```|~~~)[ \t]*$")
	unclosedCodeBlockRe = regexp.MustCompile("(?s)(?:```|~~~)[^\\n]*\\n.*$")
	markdownImageRe     = regexp.MustCompile(`!\[[^\]]*\]\([^)\s]+(?:\s+"[^"]*")?\)`)
	markdownLinkRe      = regexp.MustCompile(`\[([^\]]+)\]\([^)\s]+(?:\s+"[^"]*")?\)`)
	rawURLRe            = regexp.MustCompile(`https?://[^\s<>()]+`)
	tableDividerRe      = regexp.MustCompile(`(?m)^\s*\|?(?:\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?\s*$`)
	horizontalRuleRe    = regexp.MustCompile(`(?m)^\s*(?:[-*_]\s*){3,}$`)
	headingPrefixRe     = regexp.MustCompile(`(?m)^\s*#{1,6}\s+`)
	blockquotePrefixRe  = regexp.MustCompile(`(?m)^\s*(?:>\s?)+`)
	unorderedListRe     = regexp.MustCompile(`(?m)^\s*[-*+]\s+`)
	inlineCodeRe        = regexp.MustCompile("`([^`\n]+)`")
	boldStarRe          = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	boldUnderscoreRe    = regexp.MustCompile(`__([^_]+)__`)
	strikeRe            = regexp.MustCompile(`~~([^~]+)~~`)
	italicStarRe        = regexp.MustCompile(`\*([^*\n]+)\*`)
	multiSpaceRe        = regexp.MustCompile(`[ \t]{2,}`)
	multiNewlineRe      = regexp.MustCompile(`\n{3,}`)
)

// PrepareSpeechText 将助手回复的 Markdown 清洗为适合朗读的纯文本：略过代码块与排版符号，避免逐字念出语法噪音。
func PrepareSpeechText(raw string) string {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	// 先检查去掉围栏代码块后是否仍有实际文字；若整条消息仅含代码，不强行朗读“代码略”。
	withoutCode := fencedCodeBlockRe.ReplaceAllString(text, "")
	withoutCode = unclosedCodeBlockRe.ReplaceAllString(withoutCode, "")
	if strings.TrimSpace(cleanNonCodeMarkdown(withoutCode)) == "" {
		return ""
	}

	text = fencedCodeBlockRe.ReplaceAllString(text, "\n代码略。\n")
	text = unclosedCodeBlockRe.ReplaceAllString(text, "\n代码略。\n")
	return strings.TrimSpace(cleanNonCodeMarkdown(text))
}

// cleanNonCodeMarkdown 剥离图片、链接地址、标题/列表/加粗符号与表格分隔线，保留自然段落与标点。
func cleanNonCodeMarkdown(text string) string {
	text = markdownImageRe.ReplaceAllString(text, "")
	text = markdownLinkRe.ReplaceAllString(text, "$1")
	text = rawURLRe.ReplaceAllString(text, "链接")
	text = tableDividerRe.ReplaceAllString(text, "")
	text = horizontalRuleRe.ReplaceAllString(text, "")
	text = headingPrefixRe.ReplaceAllString(text, "")
	text = blockquotePrefixRe.ReplaceAllString(text, "")
	text = unorderedListRe.ReplaceAllString(text, "")
	text = inlineCodeRe.ReplaceAllString(text, "$1")
	text = boldStarRe.ReplaceAllString(text, "$1")
	text = boldUnderscoreRe.ReplaceAllString(text, "$1")
	text = strikeRe.ReplaceAllString(text, "$1")
	text = italicStarRe.ReplaceAllString(text, "$1")
	text = strings.ReplaceAll(text, "|", " ")
	text = strings.ReplaceAll(text, "`", "")
	text = strings.ReplaceAll(text, "**", "")

	lines := strings.Split(text, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(multiSpaceRe.ReplaceAllString(line, " "))
		cleaned = append(cleaned, line)
	}
	text = strings.Join(cleaned, "\n")
	text = multiNewlineRe.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

// SplitSpeechChunks 按自然段与句末标点切分长文本，确保每段不超过字符上限且不在 UTF-8 多字节字符中间截断。
func SplitSpeechChunks(text string, maxRunes int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if maxRunes <= 0 {
		maxRunes = defaultTTSChunkRunes
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return []string{text}
	}

	paragraphs := strings.Split(text, "\n\n")
	var chunks []string
	var current strings.Builder
	currentRunes := 0

	flush := func() {
		if current.Len() == 0 {
			return
		}
		chunks = append(chunks, strings.TrimSpace(current.String()))
		current.Reset()
		currentRunes = 0
	}

	for _, para := range paragraphs {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		paraRunes := utf8.RuneCountInString(para)
		if paraRunes <= maxRunes {
			separatorRunes := 0
			if currentRunes > 0 {
				separatorRunes = 2
			}
			if currentRunes+separatorRunes+paraRunes > maxRunes {
				flush()
			}
			if current.Len() > 0 {
				current.WriteString("\n\n")
				currentRunes += 2
			}
			current.WriteString(para)
			currentRunes += paraRunes
			continue
		}

		// 单段本身超过上限时先冲出已有内容，再按句末标点细切，极端无标点长串按字符上限硬切。
		flush()
		for _, part := range splitLongParagraph(para, maxRunes) {
			chunks = append(chunks, part)
		}
	}
	flush()
	return chunks
}

// splitLongParagraph 将超长单段优先在句末标点处断开，避免生硬打断词语。
func splitLongParagraph(paragraph string, maxRunes int) []string {
	runes := []rune(paragraph)
	var parts []string
	for len(runes) > maxRunes {
		cut := maxRunes
		minSearch := maxRunes / 2
		for i := maxRunes - 1; i >= minSearch; i-- {
			if isSentenceBoundary(runes[i]) {
				cut = i + 1
				break
			}
		}
		part := strings.TrimSpace(string(runes[:cut]))
		if part != "" {
			parts = append(parts, part)
		}
		runes = []rune(strings.TrimSpace(string(runes[cut:])))
	}
	if len(runes) > 0 {
		parts = append(parts, string(runes))
	}
	return parts
}

func isSentenceBoundary(r rune) bool {
	switch r {
	case '。', '！', '？', '；', '.', '!', '?', ';', '\n':
		return true
	default:
		return false
	}
}

// SynthesizeSpeech 按协议将清洗后的文本分块合成为完整 WAV 音频：OpenAI 协议走 OpenRouter /audio/speech，Gemini 协议走官方原生 TTS。
func SynthesizeSpeech(ctx context.Context, client *http.Client, config Config, model, voice, text string) ([]byte, error) {
	if config.APIKey == "" || strings.TrimSpace(config.BaseURL) == "" {
		return nil, fmt.Errorf("speech synthesis requires API config")
	}
	model = strings.TrimSpace(model)
	voice = strings.TrimSpace(voice)
	if model == "" || voice == "" {
		return nil, fmt.Errorf("speech model and voice are required")
	}
	chunks := SplitSpeechChunks(text, defaultTTSChunkRunes)
	if len(chunks) == 0 {
		return nil, fmt.Errorf("speech text is empty")
	}
	if client == nil {
		client = &http.Client{}
	}

	var pcm bytes.Buffer
	sampleRate := defaultTTSSampleRate
	sampleRateSet := false

	for _, chunk := range chunks {
		var (
			chunkPCM  []byte
			chunkRate int
			err       error
		)
		switch config.Protocol {
		case ProtocolOpenAI:
			chunkPCM, chunkRate, err = synthesizeOpenRouterSpeechChunk(ctx, client, config, model, voice, chunk)
		case ProtocolGemini:
			chunkPCM, chunkRate, err = synthesizeGeminiSpeechChunk(ctx, client, config, model, voice, chunk)
		default:
			return nil, fmt.Errorf("unsupported speech protocol %q", config.Protocol)
		}
		if err != nil {
			return nil, err
		}
		if !sampleRateSet && chunkRate > 0 {
			sampleRate = chunkRate
			sampleRateSet = true
		}
		pcm.Write(chunkPCM)
	}
	if pcm.Len() == 0 {
		return nil, fmt.Errorf("TTS returned empty audio")
	}
	return EncodePCM16MonoWAV(pcm.Bytes(), sampleRate), nil
}

// synthesizeOpenRouterSpeechChunk 调用 OpenRouter POST /audio/speech（response_format=pcm）返回原始 16-bit 小端单声道 PCM 字节与响应头采样率。
func synthesizeOpenRouterSpeechChunk(ctx context.Context, client *http.Client, config Config, model, voice, text string) ([]byte, int, error) {
	endpoint := strings.TrimRight(config.BaseURL, "/") + "/audio/speech"
	payload := map[string]any{
		"model":           model,
		"input":           text,
		"voice":           voice,
		"response_format": "pcm",
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal OpenRouter TTS request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("build OpenRouter TTS request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+config.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "aether")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("request OpenRouter TTS: %w", err)
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTTSResponseBytes))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return nil, 0, fmt.Errorf("read OpenRouter TTS response: %w", readErr)
	}
	if closeErr != nil {
		return nil, 0, fmt.Errorf("close OpenRouter TTS response: %w", closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("OpenRouter TTS returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	if len(rawBody) == 0 {
		return nil, 0, fmt.Errorf("OpenRouter TTS returned empty audio")
	}

	sampleRate := parseSampleRateFromMIME(resp.Header.Get("Content-Type"))
	if sampleRate <= 0 {
		sampleRate = defaultTTSSampleRate
	}
	return rawBody, sampleRate, nil
}

// synthesizeGeminiSpeechChunk 发出单次 Gemini generateContent AUDIO 请求并提取原始 PCM 字节与采样率。
func synthesizeGeminiSpeechChunk(ctx context.Context, client *http.Client, config Config, model, voice, text string) ([]byte, int, error) {
	endpoint := strings.TrimRight(config.BaseURL, "/") + "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
	payload := map[string]any{
		"contents": []map[string]any{{
			"role":  "user",
			"parts": []map[string]string{{"text": text}},
		}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{
				"voiceConfig": map[string]any{
					"prebuiltVoiceConfig": map[string]string{
						"voiceName": voice,
					},
				},
			},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal Gemini TTS request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("build Gemini TTS request: %w", err)
	}
	req.Header.Set("x-goog-api-key", config.APIKey)
	req.Header.Set("User-Agent", "aether")
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("request Gemini TTS: %w", err)
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTTSResponseBytes))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return nil, 0, fmt.Errorf("read Gemini TTS response: %w", readErr)
	}
	if closeErr != nil {
		return nil, 0, fmt.Errorf("close Gemini TTS response: %w", closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("Gemini TTS returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, 0, fmt.Errorf("decode Gemini TTS response: %w", err)
	}

	var pcm bytes.Buffer
	sampleRate := defaultTTSSampleRate
	for _, candidate := range parsed.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.InlineData == nil || part.InlineData.Data == "" {
				continue
			}
			decoded, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
			if err != nil {
				return nil, 0, fmt.Errorf("decode Gemini TTS audio base64: %w", err)
			}
			if rate := parseSampleRateFromMIME(part.InlineData.MIMEType); rate > 0 {
				sampleRate = rate
			}
			// 兼容上游若直接返回带 RIFF 头的 WAV 分片，剥离 44 字节标准头以便多段无缝拼接。
			if len(decoded) > 44 && string(decoded[:4]) == "RIFF" && string(decoded[8:12]) == "WAVE" {
				if rate := int(binary.LittleEndian.Uint32(decoded[24:28])); rate > 0 {
					sampleRate = rate
				}
				if dataOffset, dataLen, ok := findWAVDataChunk(decoded); ok {
					pcm.Write(decoded[dataOffset : dataOffset+dataLen])
					continue
				}
			}
			pcm.Write(decoded)
		}
	}
	if pcm.Len() == 0 {
		return nil, 0, fmt.Errorf("Gemini TTS response contained no audio parts")
	}
	return pcm.Bytes(), sampleRate, nil
}

// parseSampleRateFromMIME 从诸如 "audio/pcm;rate=24000;channels=1" 或 "audio/L16;codec=pcm;rate=24000" 的 MIME 参数里读取采样率。
func parseSampleRateFromMIME(mimeType string) int {
	for _, segment := range strings.Split(mimeType, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(segment), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "rate") {
			continue
		}
		if rate, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && rate > 0 {
			return rate
		}
	}
	return 0
}

// findWAVDataChunk 定位 RIFF WAV 文件中的 data 块起始偏移与字节长度。
func findWAVDataChunk(wav []byte) (int, int, bool) {
	offset := 12
	for offset+8 <= len(wav) {
		chunkID := string(wav[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(wav[offset+4 : offset+8]))
		dataStart := offset + 8
		if dataStart+chunkSize > len(wav) {
			return 0, 0, false
		}
		if chunkID == "data" {
			return dataStart, chunkSize, true
		}
		offset = dataStart + chunkSize
		if chunkSize%2 == 1 {
			offset++
		}
	}
	return 0, 0, false
}

// EncodePCM16MonoWAV 为 16-bit 小端单声道原始 PCM 数据补写标准 44 字节 WAV 文件头，零外部依赖即可在浏览器原生播放。
func EncodePCM16MonoWAV(pcm []byte, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = defaultTTSSampleRate
	}
	const (
		channels      = 1
		bitsPerSample = 16
	)
	byteRate := uint32(sampleRate * channels * bitsPerSample / 8)
	blockAlign := uint16(channels * bitsPerSample / 8)
	dataSize := uint32(len(pcm))

	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], 36+dataSize)
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16) // PCM fmt chunk 固定 16 字节
	binary.LittleEndian.PutUint16(wav[20:22], 1)  // AudioFormat = 1 (Linear PCM)
	binary.LittleEndian.PutUint16(wav[22:24], channels)
	binary.LittleEndian.PutUint32(wav[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(wav[28:32], byteRate)
	binary.LittleEndian.PutUint16(wav[32:34], blockAlign)
	binary.LittleEndian.PutUint16(wav[34:36], bitsPerSample)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], dataSize)
	copy(wav[44:], pcm)
	return wav
}
