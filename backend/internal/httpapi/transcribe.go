// 本文件提供实时听写分段语音转文字 HTTP 接口：校验已登录用户的 WAV 音频并经 OpenRouter ASR 返回识别文本。

package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/llm"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
)

const transcribeAudioTimeout = 30 * time.Second

type transcribeAudioResponse struct {
	Text string `json:"text"`
}

// isValidWAV 检查最小 44 字节 RIFF/WAVE 头，拦截空包或非 WAV 载荷。
func isValidWAV(data []byte) bool {
	return len(data) >= 44 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE"))
}

// transcribeAudioHandler 处理 POST /api/audio/transcribe：读取前端 VAD 切出的 WAV 语音片段并调用 OpenRouter ASR 返回纯文本。
func (s *server) transcribeAudioHandler(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	openRouterConfig, err := s.services.OpenRouterConfig()
	if errors.Is(err, services.ErrNotConfigured) {
		http.Error(w, "服务端尚未配置 OpenRouter 服务凭证", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		internalError(w, r, "load openrouter config for transcribe", err)
		return
	}

	audio, err := io.ReadAll(http.MaxBytesReader(w, r.Body, llm.MaxOpenRouterASRBytes))
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			http.Error(w, "单段语音超出 10 MB 大小限制", http.StatusRequestEntityTooLarge)
			return
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		http.Error(w, "读取语音数据失败", http.StatusBadRequest)
		return
	}
	if !isValidWAV(audio) {
		http.Error(w, "仅支持有效的 WAV 语音数据", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), transcribeAudioTimeout)
	defer cancel()

	text, err := llm.TranscribeOpenRouterAudio(ctx, s.speechHTTPClient, openRouterConfig, llm.OpenRouterASRModel, "wav", audio)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		slog.Error("transcribe audio failed", "user_id", userID, "bytes", len(audio), "error", err)
		http.Error(w, "语音识别失败，请稍后重试", http.StatusBadGateway)
		return
	}
	writeAdminJSON(w, transcribeAudioResponse{Text: text})
}
