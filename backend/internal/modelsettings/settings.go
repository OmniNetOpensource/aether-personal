// 本文件读取账号个人模型选择并在首次设置前提供默认值，同时编码与解析官方 Gemini 和 ChatGPT 订阅渠道的模型标识。

package modelsettings

import (
	"context"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// DefaultModel 由 OpenRouter 按请求能力从免费模型中路由。
const DefaultModel = "openrouter/free"

// chatGPTModelPrefix 标识绑定到 ChatGPT 订阅渠道的模型引用，格式为 chatgpt:<upstream_model>。
const chatGPTModelPrefix = "chatgpt:"

// geminiModelPrefix 标识绑定到官方 Google Gemini 渠道的模型引用，格式为 gemini:<upstream_model>。
const geminiModelPrefix = "gemini:"

// EncodeGeminiModel 将官方 Google Gemini 渠道的上游模型名编码为稳定的选择标识。
func EncodeGeminiModel(upstreamModel string) string {
	return geminiModelPrefix + upstreamModel
}

// ParseGeminiModel 解析官方 Google Gemini 渠道的模型引用；未带 gemini: 前缀或缺少模型名时返回 ok=false。
func ParseGeminiModel(model string) (string, bool) {
	upstreamModel, found := strings.CutPrefix(model, geminiModelPrefix)
	if !found || upstreamModel == "" {
		return "", false
	}
	return upstreamModel, true
}

// EncodeChatGPTModel 将 ChatGPT 订阅渠道的上游模型名编码为稳定的选择标识。
func EncodeChatGPTModel(upstreamModel string) string {
	return chatGPTModelPrefix + upstreamModel
}

// ParseChatGPTModel 解析 ChatGPT 订阅渠道的模型引用；未带 chatgpt: 前缀或缺少模型名时返回 ok=false。
func ParseChatGPTModel(model string) (string, bool) {
	upstreamModel, found := strings.CutPrefix(model, chatGPTModelPrefix)
	if !found || upstreamModel == "" {
		return "", false
	}
	return upstreamModel, true
}

// Selection 是账号选择的模型 ID 和写入版本。Subagent 留空跟随 Main。
type Selection struct {
	MainModel     string `json:"main_model"`
	SubagentModel string `json:"subagent_model"`
	Version       int64  `json:"version"`
}

// UserSettings 携带账号模型选择及目录中的输入容量。
type UserSettings struct {
	Selection
	MainContextLength     int64
	SubagentContextLength int64
}

// LoadUser 只读取指定账号；尚无个人记录时使用免费路由及跟随规则。
func LoadUser(ctx context.Context, queries *database.Queries, userID uuid.UUID) (UserSettings, error) {
	row, err := queries.GetUserModelSettings(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserSettings{Selection: Selection{MainModel: DefaultModel}}, nil
	}
	if err != nil {
		return UserSettings{}, err
	}
	var settings UserSettings
	settings.MainModel, settings.Version = row.MainModel, row.Version
	if row.MainContextLength != nil {
		settings.MainContextLength = *row.MainContextLength
	}
	if row.SubagentModel != nil {
		settings.SubagentModel = *row.SubagentModel
	}
	if row.SubagentContextLength != nil {
		settings.SubagentContextLength = *row.SubagentContextLength
	}
	return settings, nil
}
