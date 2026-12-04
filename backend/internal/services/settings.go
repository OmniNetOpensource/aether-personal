// 本文件管理部署级第三方服务凭证与模型路由：静态凭证由启动环境变量注入内存，ChatGPT 订阅 OAuth 令牌与沙箱访问令牌仍使用 AES-GCM 密文存于数据库。

package services

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/llm"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 固定第三方服务标识与内置模型渠道根地址。
const (
	OpenRouter        = "openrouter"
	OpenRouterBaseURL = "https://openrouter.ai/api/v1"
	Gemini            = "gemini"
	GeminiBaseURL     = "https://generativelanguage.googleapis.com"
	Resend            = "resend"
	Serper            = "serper"
	Parallel          = "parallel"
	EveryInfra        = "everyinfra"
	AliyunFC          = "aliyun_fc"
)

// 固定错误让调用者区分未配置、解密失败、参数非法与上游请求失败，不把秘密带入日志或 HTTP 响应。
var (
	ErrNotConfigured = errors.New("service is not configured")
	ErrUnreadable    = errors.New("service credential cannot be decrypted; check SERVICE_ENCRYPTION_KEY")
	ErrInvalid       = errors.New("invalid service settings")
	ErrUpstream      = errors.New("upstream service request failed")
)

// StaticConfig 汇集启动时从环境变量加载的部署共用服务凭证，留空表示对应能力未开启。
type StaticConfig struct {
	OpenRouterAPIKey string
	GeminiAPIKey     string
	ResendAPIKey     string
	ResendEmailFrom  string
	SerperAPIKey     string
	ParallelAPIKey   string
	EveryInfraAPIKey string
	AliyunFCAPIKey   string
}

// ValidateStaticConfig 在后端启动时校验已填写的服务密钥与发件人格式，避免带空格或非法格式的配置留到运行时才报错。
func ValidateStaticConfig(cfg StaticConfig) error {
	keys := []struct {
		envName string
		value   string
	}{
		{"OPENROUTER_API_KEY", cfg.OpenRouterAPIKey},
		{"GEMINI_API_KEY", cfg.GeminiAPIKey},
		{"RESEND_API_KEY", cfg.ResendAPIKey},
		{"SERPER_API_KEY", cfg.SerperAPIKey},
		{"PARALLEL_API_KEY", cfg.ParallelAPIKey},
		{"EVERYINFRA_API_KEY", cfg.EveryInfraAPIKey},
		{"ALIYUN_FC_API_KEY", cfg.AliyunFCAPIKey},
	}
	for _, item := range keys {
		if item.value == "" {
			continue
		}
		if err := validateAPIKey(item.value); err != nil {
			return fmt.Errorf("%s: %w", item.envName, err)
		}
	}
	if len(cfg.ResendEmailFrom) > 320 {
		return fmt.Errorf("RESEND_EMAIL_FROM: %w: sender address is too long", ErrInvalid)
	}
	if cfg.ResendAPIKey != "" && cfg.ResendEmailFrom == "" {
		return fmt.Errorf("RESEND_EMAIL_FROM: %w: required when RESEND_API_KEY is set", ErrInvalid)
	}
	if cfg.ResendEmailFrom != "" {
		if _, err := mail.ParseAddress(cfg.ResendEmailFrom); err != nil {
			return fmt.Errorf("RESEND_EMAIL_FROM: %w: invalid sender address", ErrInvalid)
		}
	}
	return nil
}

// validateAPIKey 限制密钥为可见 ASCII 字符串，拦截意外混入换行或空白字符的环境变量值。
func validateAPIKey(key string) error {
	if key == "" || len(key) > 8192 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return fmt.Errorf("%w: API Key must contain visible ASCII characters", ErrInvalid)
	}
	return nil
}

// Settings 仅供后端发出请求使用，不提供 JSON 序列化出口。
type Settings struct {
	APIKey    string `json:"-"`
	BaseURL   string `json:"-"`
	EmailFrom string `json:"-"`
}

// Store 持有部署注入的静态服务凭证，并管理需要数据库持久化与 AES-GCM 加密的 ChatGPT 订阅令牌与沙箱令牌。
type Store struct {
	static     map[string]Settings
	pool       *pgxpool.Pool
	queries    *database.Queries
	cipher     cipher.AEAD
	httpClient *http.Client
}

// New 装配内存中的静态服务凭证、AES-GCM 密码器与 OAuth HTTP 客户端，不依赖启动时数据库已就绪。
func New(pool *pgxpool.Pool, key []byte, cfg StaticConfig) (*Store, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	static := map[string]Settings{}
	if cfg.OpenRouterAPIKey != "" {
		static[OpenRouter] = Settings{APIKey: cfg.OpenRouterAPIKey, BaseURL: OpenRouterBaseURL}
	}
	if cfg.GeminiAPIKey != "" {
		static[Gemini] = Settings{APIKey: cfg.GeminiAPIKey, BaseURL: GeminiBaseURL}
	}
	if cfg.ResendAPIKey != "" {
		static[Resend] = Settings{APIKey: cfg.ResendAPIKey, EmailFrom: cfg.ResendEmailFrom}
	}
	if cfg.SerperAPIKey != "" {
		static[Serper] = Settings{APIKey: cfg.SerperAPIKey}
	}
	if cfg.ParallelAPIKey != "" {
		static[Parallel] = Settings{APIKey: cfg.ParallelAPIKey}
	}
	if cfg.EveryInfraAPIKey != "" {
		static[EveryInfra] = Settings{APIKey: cfg.EveryInfraAPIKey}
	}
	if cfg.AliyunFCAPIKey != "" {
		static[AliyunFC] = Settings{APIKey: cfg.AliyunFCAPIKey}
	}
	return &Store{
		static:     static,
		pool:       pool,
		queries:    database.New(pool),
		cipher:     aead,
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}, nil
}

// Load 直接从内存读取启动时加载的第三方服务凭证；未配置对应环境变量时返回 ErrNotConfigured。
func (s *Store) Load(service string) (Settings, error) {
	settings, ok := s.static[service]
	if !ok || settings.APIKey == "" {
		return Settings{}, fmt.Errorf("%s: %w", service, ErrNotConfigured)
	}
	return settings, nil
}

// OpenRouterConfig 构造内置 OpenRouter 渠道的 llm.Config。
func (s *Store) OpenRouterConfig() (llm.Config, error) {
	settings, err := s.Load(OpenRouter)
	if err != nil {
		return llm.Config{}, err
	}
	return llm.Config{
		Protocol:        llm.ProtocolOpenAI,
		BaseURL:         settings.BaseURL,
		APIKey:          settings.APIKey,
		SendSessionID:   true,
		EnableReasoning: true,
	}, nil
}

// GeminiConfig 构造官方 Google Gemini 渠道的 llm.Config。
func (s *Store) GeminiConfig() (llm.Config, error) {
	settings, err := s.Load(Gemini)
	if err != nil {
		return llm.Config{}, err
	}
	return llm.Config{
		Protocol: llm.ProtocolGemini,
		BaseURL:  settings.BaseURL,
		APIKey:   settings.APIKey,
	}, nil
}

// ResolveModelConfig 将用户保存的模型标识解析为协议配置与上游真实模型名，仅支持 ChatGPT 订阅、官方 Gemini 与内置 OpenRouter。
func (s *Store) ResolveModelConfig(ctx context.Context, selectedModel string) (llm.Config, string, error) {
	if upstreamModel, ok := modelsettings.ParseChatGPTModel(selectedModel); ok {
		config, err := s.ChatGPTConfig(ctx)
		if err != nil {
			return llm.Config{}, "", err
		}
		return config, upstreamModel, nil
	}
	if upstreamModel, ok := modelsettings.ParseGeminiModel(selectedModel); ok {
		config, err := s.GeminiConfig()
		if err != nil {
			return llm.Config{}, "", err
		}
		return config, upstreamModel, nil
	}
	config, err := s.OpenRouterConfig()
	if err != nil {
		return llm.Config{}, "", err
	}
	return config, selectedModel, nil
}

// EncryptSecret 使用独立用途作为认证数据，防止工作区令牌与其他密文互相替换。
func (s *Store) EncryptSecret(purpose, secret string) []byte {
	return s.cipher.Seal(nil, nil, []byte(secret), []byte(purpose))
}

// DecryptSecret 只在后端使用秘密前解密，主密钥错误时直接向调用方返回错误。
func (s *Store) DecryptSecret(purpose string, ciphertext []byte) (string, error) {
	secret, err := s.cipher.Open(nil, nil, ciphertext, []byte(purpose))
	if err != nil {
		return "", ErrUnreadable
	}
	return string(secret), nil
}

// CredentialSecretPurpose 生成绑定用户与单条凭据主键的 AES-GCM AAD，防止不同用户或不同记录的密文互相替换。
func CredentialSecretPurpose(userID, credentialID uuid.UUID) string {
	return "credential:" + userID.String() + ":" + credentialID.String()
}

// NormalizeCredentialSite 将网站地址或域名统一为小写主机名并去掉前导 www.，便于跨子路径准确匹配已保存凭据。
func NormalizeCredentialSite(raw string) string {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	if trimmed == "" {
		return ""
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	if parsed, err := url.Parse(candidate); err == nil {
		host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
		if host != "" {
			return host
		}
	}
	return strings.TrimPrefix(trimmed, "www.")
}
