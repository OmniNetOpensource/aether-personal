// 本文件提供助手消息朗读（Read Aloud）HTTP 接口：以 R2 确定性 WAV 对象为唯一事实，按账号数据库配置通过 Redis 短锁与 Pub/Sub 跨容器去重调用 OpenRouter 或官方 Gemini TTS。

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/llm"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	speechLockTTL         = 90 * time.Second
	speechSynthTimeout    = 90 * time.Second
	speechWaitTimeout     = 90 * time.Second
	speechDoneOKPayload   = "ok"
	speechDoneFailPayload = "err"
)

// releaseSpeechLockLua 仅删除自己持有的 Redis 临时去重锁，防止超时后误删其他实例的新锁。
const releaseSpeechLockLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

type messageSpeechResponse struct {
	URL    string `json:"url"`
	Cached bool   `json:"cached"`
}

// messageSpeechHandler 处理 POST /api/messages/{id}/speech：校验归属并读取个人朗读模型配置后，优先命中 R2 缓存，未命中则去重调用 TTS 落盘再返回播放链接。
func (s *server) messageSpeechHandler(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	ctx := r.Context()
	messageID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || messageID == uuid.Nil {
		http.Error(w, "消息标识无效", http.StatusBadRequest)
		return
	}

	row, err := s.queries.GetChatMessage(ctx, database.GetChatMessageParams{UserID: userID, MessageID: messageID})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "找不到这条可朗读的助手消息", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, r, "load chat message for speech", err)
		return
	}

	rendered := chatMessagesFromRow(database.ListChatRowsAfterRow(row))
	if len(rendered) == 0 || rendered[0].Sender != "main" || rendered[0].Text == "" {
		http.Error(w, "找不到这条可朗读的助手消息", http.StatusNotFound)
		return
	}

	speechText := llm.PrepareSpeechText(rendered[0].Text)
	if speechText == "" {
		http.Error(w, "这条消息没有可供朗读的正文文字", http.StatusBadRequest)
		return
	}

	userSettings, err := modelsettings.LoadUser(ctx, s.queries, userID)
	if err != nil {
		internalError(w, r, "load user model settings for speech", err)
		return
	}

	sum := sha256.Sum256([]byte(speechText))
	textHash := hex.EncodeToString(sum[:8])
	objectKey := storage.SpeechObjectKey(userID, messageID, userSettings.TTSModel, userSettings.TTSVoice, textHash)

	audioURL, cached, err := s.resolveMessageSpeech(ctx, objectKey, userSettings.TTSModel, userSettings.TTSVoice, speechText)
	if err != nil {
		s.writeSpeechError(w, userID, messageID, userSettings.TTSModel, err)
		return
	}
	writeAdminJSON(w, messageSpeechResponse{URL: audioURL, Cached: cached})
}

// resolveMessageSpeech 先查 R2 缓存，未命中则按模型前缀解析渠道并用 Redis 短锁跨容器去重：抢到锁的请求生成并落盘，竞争者等待完成通知后直读 R2。
func (s *server) resolveMessageSpeech(ctx context.Context, objectKey, ttsModel, ttsVoice, speechText string) (string, bool, error) {
	if signedURL, exists, err := s.storage.SpeechURLIfExists(ctx, objectKey); err != nil {
		return "", false, err
	} else if exists {
		return signedURL, true, nil
	}

	// 提前校验所选 TTS 渠道凭证，避免未配置服务时抢锁空转或让并发等待者白等。
	var (
		ttsConfig     llm.Config
		upstreamModel string
		err           error
	)
	if geminiModel, ok := modelsettings.ParseGeminiModel(ttsModel); ok {
		ttsConfig, err = s.services.GeminiConfig()
		upstreamModel = geminiModel
	} else {
		ttsConfig, err = s.services.OpenRouterConfig()
		upstreamModel = ttsModel
	}
	if err != nil {
		return "", false, err
	}

	lockKey := "tts:lock:" + objectKey
	doneChannel := "tts:done:" + objectKey

	for attempt := 0; attempt < 2; attempt++ {
		lockToken := uuid.NewString()
		acquired, err := s.redisClient.SetNX(ctx, lockKey, lockToken, speechLockTTL).Result()
		if err != nil {
			return "", false, fmt.Errorf("acquire speech lock: %w", err)
		}
		if acquired {
			return s.synthesizeAndCacheSpeech(ctx, lockKey, lockToken, doneChannel, objectKey, ttsConfig, upstreamModel, ttsVoice, speechText)
		}

		signedURL, ready, err := s.waitForPeerSpeech(ctx, doneChannel, objectKey)
		if err != nil {
			return "", false, err
		}
		if ready {
			return signedURL, true, nil
		}
		// 对端生成失败释放了锁，循环进入下一轮尝试接力一次。
	}
	return "", false, fmt.Errorf("concurrent speech synthesis did not complete")
}

// synthesizeAndCacheSpeech 脱离客户端取消完成本次语音合成与 R2 落盘（仍遵循停机排空与 90s 上限），避免用户刷新浪费上游调用。
func (s *server) synthesizeAndCacheSpeech(
	reqCtx context.Context,
	lockKey, lockToken, doneChannel, objectKey string,
	ttsConfig llm.Config,
	upstreamModel, voice, speechText string,
) (string, bool, error) {
	baseCtx := context.WithoutCancel(reqCtx)
	workCtx, cancel := context.WithTimeout(baseCtx, speechSynthTimeout)
	defer cancel()

	// 停机排空触发时同步取消尚未完成的合成，防止拖慢容器优雅退出。
	if s.drainCtx != nil {
		stopDrain := context.AfterFunc(s.drainCtx, cancel)
		defer stopDrain()
	}

	publishPayload := speechDoneFailPayload
	defer func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelCleanup()
		_ = s.redisClient.Eval(cleanupCtx, releaseSpeechLockLua, []string{lockKey}, lockToken).Err()
		_ = s.redisClient.Publish(cleanupCtx, doneChannel, publishPayload).Err()
	}()

	// 拿到锁后先复查一次 R2，防止前一个持锁者刚写完释放锁造成二次合成。
	if signedURL, exists, err := s.storage.SpeechURLIfExists(workCtx, objectKey); err != nil {
		return "", false, err
	} else if exists {
		publishPayload = speechDoneOKPayload
		return signedURL, true, nil
	}

	wavBytes, err := llm.SynthesizeSpeech(workCtx, s.speechHTTPClient, ttsConfig, upstreamModel, voice, speechText)
	if err != nil {
		return "", false, err
	}
	signedURL, err := s.storage.PutSpeech(workCtx, objectKey, wavBytes)
	if err != nil {
		return "", false, err
	}
	publishPayload = speechDoneOKPayload
	return signedURL, false, nil
}

// waitForPeerSpeech 先订阅完成通知频道再复查一次 R2，消除“检查后、订阅前完成”的丢失唤醒窗口。
func (s *server) waitForPeerSpeech(ctx context.Context, doneChannel, objectKey string) (string, bool, error) {
	pubsub := s.redisClient.Subscribe(ctx, doneChannel)
	defer pubsub.Close()
	if _, err := pubsub.Receive(ctx); err != nil {
		return "", false, fmt.Errorf("subscribe speech done channel: %w", err)
	}

	if signedURL, exists, err := s.storage.SpeechURLIfExists(ctx, objectKey); err != nil {
		return "", false, err
	} else if exists {
		return signedURL, true, nil
	}

	timer := time.NewTimer(speechWaitTimeout)
	defer timer.Stop()

	msgCh := pubsub.Channel()
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case <-timer.C:
		if signedURL, exists, err := s.storage.SpeechURLIfExists(ctx, objectKey); err != nil {
			return "", false, err
		} else if exists {
			return signedURL, true, nil
		}
		return "", false, fmt.Errorf("timed out waiting for peer speech generation")
	case msg, ok := <-msgCh:
		if !ok || msg.Payload != speechDoneOKPayload {
			return "", false, nil
		}
		signedURL, exists, err := s.storage.SpeechURLIfExists(ctx, objectKey)
		if err != nil {
			return "", false, err
		}
		return signedURL, exists, nil
	}
}

// writeSpeechError 将服务未配置与上游合成失败翻译成清晰的 HTTP 状态码与面向用户的中文提示。
func (s *server) writeSpeechError(w http.ResponseWriter, userID, messageID uuid.UUID, ttsModel string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if errors.Is(err, storage.ErrNotConfigured) {
		http.Error(w, "服务端尚未配置 Cloudflare R2，无法缓存朗读音频", http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, services.ErrNotConfigured) {
		http.Error(w, "服务端尚未配置语音合成服务凭证", http.StatusServiceUnavailable)
		return
	}
	slog.Error("generate message speech failed", "user_id", userID, "message_id", messageID, "tts_model", ttsModel, "error", err)
	http.Error(w, "朗读语音生成失败，请稍后重试", http.StatusBadGateway)
}
