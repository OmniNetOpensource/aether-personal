// 本文件定义新账号的默认模型常量、按账号读取数据库中的个人模型配置，并解析官方 Gemini 与 ChatGPT 订阅渠道的模型前缀。

package modelsettings

import (
	"context"
	"fmt"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// 新账号创建时写入 user_model_settings 的默认主对话、备用与朗读模型配置。
const (
	DefaultMainModel   = "chatgpt:gpt-6.3-astra"
	DefaultBackupModel = "openrouter/free"
	DefaultTTSModel    = "google/gemini-3.8-flash-lite-tts"
	DefaultTTSVoice    = "Kore"
)

// chatGPTModelPrefix 标识绑定到 ChatGPT 订阅渠道的模型引用，格式为 chatgpt:<upstream_model>。
const chatGPTModelPrefix = "chatgpt:"

// geminiModelPrefix 标识绑定到官方 Google Gemini 渠道的模型引用，格式为 gemini:<upstream_model>。
const geminiModelPrefix = "gemini:"

// ParseGeminiModel 解析官方 Google Gemini 渠道的模型引用；未带 gemini: 前缀或缺少模型名时返回 ok=false。
func ParseGeminiModel(model string) (string, bool) {
	upstreamModel, found := strings.CutPrefix(model, geminiModelPrefix)
	if !found || upstreamModel == "" {
		return "", false
	}
	return upstreamModel, true
}

// ParseChatGPTModel 解析 ChatGPT 订阅渠道的模型引用；未带 chatgpt: 前缀或缺少模型名时返回 ok=false。
func ParseChatGPTModel(model string) (string, bool) {
	upstreamModel, found := strings.CutPrefix(model, chatGPTModelPrefix)
	if !found || upstreamModel == "" {
		return "", false
	}
	return upstreamModel, true
}

// UserSettings 是账号在数据库中的模型配置；BackupModel 为空字符串表示该账号关闭备用模型兜底。
type UserSettings struct {
	MainModel   string
	BackupModel string
	TTSModel    string
	TTSVoice    string
}

// LoadUser 从 user_model_settings 读取指定账号的模型配置；缺少记录时直接向上报错。
func LoadUser(ctx context.Context, queries *database.Queries, userID uuid.UUID) (UserSettings, error) {
	row, err := queries.GetUserModelSettings(ctx, userID)
	if err != nil {
		return UserSettings{}, fmt.Errorf("load user model settings: %w", err)
	}
	backupModel := ""
	if row.BackupModel != nil {
		backupModel = *row.BackupModel
	}
	return UserSettings{
		MainModel:   row.MainModel,
		BackupModel: backupModel,
		TTSModel:    row.TtsModel,
		TTSVoice:    row.TtsVoice,
	}, nil
}
