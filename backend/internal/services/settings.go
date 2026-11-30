// 本文件管理部署共用的服务凭证：OpenRouter 由部署环境提供，其余第三方服务凭证保存在数据库的 AES-GCM 密文中。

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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 支持的非自定义服务有固定边界；模型供应商由 model_providers 表独立管理。
const (
	OpenRouter        = "openrouter"
	OpenRouterBaseURL = "https://openrouter.ai/api/v1"
	Gemini            = "gemini"
	GeminiBaseURL     = "https://generativelanguage.googleapis.com"
	Resend            = "resend"
	Serper            = "serper"
	Parallel          = "parallel"
	EveryInfra        = "everyinfra"
	CloudflareR2      = "cloudflare_r2"
	AliyunFC          = "aliyun_fc"
)

// Definition 提供看板展示用的服务标识与名称。
type Definition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var Definitions = []Definition{
	{OpenRouter, "OpenRouter"},
	{Gemini, "Google Gemini"},
	{Resend, "Resend"},
	{Serper, "Serper"},
	{Parallel, "Parallel"},
	{EveryInfra, "EveryInfra"},
	{CloudflareR2, "Cloudflare R2"},
	{AliyunFC, "阿里云 FC 沙箱"},
}

// 固定错误让调用者区分未配置、解密失败、输入错误、资源不存在与名称冲突，不把秘密带入日志或 HTTP 响应。
var (
	ErrNotConfigured = errors.New("service is not configured")
	ErrUnreadable    = errors.New("service credential cannot be decrypted; check SERVICE_ENCRYPTION_KEY")
	ErrInvalid       = errors.New("invalid service settings")
	ErrNotFound      = errors.New("resource not found")
	ErrConflict      = errors.New("resource already exists")
	ErrUpstream      = errors.New("upstream service request failed")
)

// Settings 仅供后端发出请求使用，不提供 JSON 序列化出口。
type Settings struct {
	APIKey    string `json:"-"`
	BaseURL   string `json:"-"`
	EmailFrom string `json:"-"`
}

// Info 是管理接口唯一返回的服务状态，不含完整 Key 或密文，也不声称供应商已验证通过。
type Info struct {
	R2        *R2Info    `json:"r2,omitempty"`
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Status    string     `json:"status"`
	KeySuffix string     `json:"key_suffix"`
	BaseURL   string     `json:"base_url"`
	EmailFrom string     `json:"email_from"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// Store 保存部署注入的 OpenRouter Key，并为每次调用读取数据库中的服务凭证、ChatGPT 订阅凭证与自定义模型供应商配置。
type Store struct {
	openRouterAPIKey string
	pool             *pgxpool.Pool
	queries          *database.Queries
	cipher           cipher.AEAD
	httpClient       *http.Client
	appEnv           string
}

// New 只组装本地密码算法与 HTTP 客户端，不依赖启动时数据库已就绪。
func New(pool *pgxpool.Pool, key []byte, appEnv, openRouterAPIKey string) (*Store, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Store{
		pool:             pool,
		queries:          database.New(pool),
		cipher:           aead,
		httpClient:       &http.Client{Timeout: 15 * time.Second},
		appEnv:           appEnv,
		openRouterAPIKey: openRouterAPIKey,
	}, nil
}

// Load 取出请求使用的凭证。OpenRouter 固定使用启动时读取的环境变量，其他服务按需从数据库解密。
func (s *Store) Load(ctx context.Context, service string) (Settings, error) {
	if service == OpenRouter {
		if s.openRouterAPIKey == "" {
			return Settings{}, fmt.Errorf("%s: %w", service, ErrNotConfigured)
		}
		return Settings{APIKey: s.openRouterAPIKey, BaseURL: OpenRouterBaseURL}, nil
	}
	row, err := s.queries.GetServiceSettings(ctx, service)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, fmt.Errorf("%s: %w", service, ErrNotConfigured)
	}
	if err != nil {
		return Settings{}, err
	}
	if row.ApiKeyCiphertext == nil {
		return Settings{}, fmt.Errorf("%s: %w", service, ErrNotConfigured)
	}
	key, err := s.cipher.Open(nil, nil, row.ApiKeyCiphertext, []byte(service))
	if err != nil {
		return Settings{}, fmt.Errorf("%s: %w", service, ErrUnreadable)
	}
	return Settings{APIKey: string(key), BaseURL: row.BaseUrl, EmailFrom: row.EmailFrom}, nil
}

// List 仅生成脱敏信息；单条凭证无法解密时仍允许管理员在看板替换或清除它。
func (s *Store) List(ctx context.Context) ([]Info, error) {
	rows, err := s.queries.ListServiceSettings(ctx)
	if err != nil {
		return nil, err
	}
	byService := map[string]database.ServiceSetting{}
	for _, row := range rows {
		byService[row.Service] = row
	}
	items := make([]Info, 0, len(Definitions))
	for _, definition := range Definitions {
		info := Info{ID: definition.ID, Name: definition.Name, Status: "not_configured"}
		if definition.ID == OpenRouter {
			if s.openRouterAPIKey != "" {
				info.Status = "configured"
			}
			items = append(items, info)
			continue
		}
		if row, exists := byService[definition.ID]; exists {
			info.BaseURL, info.EmailFrom, info.UpdatedAt = row.BaseUrl, row.EmailFrom, &row.UpdatedAt
			if row.ApiKeyCiphertext != nil {
				info.Status, info.KeySuffix = "saved", row.KeySuffix
				if row.Service == CloudflareR2 {
					if decoded, err := s.cipher.Open(nil, nil, row.ApiKeyCiphertext, []byte(row.Service)); err == nil {
						if config, err := parseR2Settings(string(decoded)); err == nil {
							info.R2 = &R2Info{Bucket: config.Bucket, AccountID: config.AccountID}
						}
					}
				}
				if _, err := s.cipher.Open(nil, nil, row.ApiKeyCiphertext, []byte(row.Service)); err != nil {
					info.Status = "unreadable"
				}
			}
		}
		items = append(items, info)
	}
	return items, nil
}

// Update 处理单管理员的一次修改：nil Key 保留，空 Key 清除，非空 Key 替换。
// 清除保留空行以记录更新时间，后续使用该服务时报未配置。
func (s *Store) Update(ctx context.Context, service string, key, baseURL, emailFrom *string) error {
	row, err := s.queries.GetServiceSettings(ctx, service)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	settings := database.SaveServiceSettingsParams{Service: service, ApiKeyCiphertext: row.ApiKeyCiphertext, KeySuffix: row.KeySuffix, BaseUrl: row.BaseUrl, EmailFrom: row.EmailFrom}
	if key != nil {
		settings.ApiKeyCiphertext, settings.KeySuffix = nil, ""
		if *key != "" {
			if err := validateAPIKey(*key); err != nil {
				return err
			}
			if service == CloudflareR2 {
				if _, err := parseR2Settings(*key); err != nil {
					return err
				}
			}
			settings.ApiKeyCiphertext = s.cipher.Seal(nil, nil, []byte(*key), []byte(service))
			settings.KeySuffix = keySuffix(*key)
			if service == CloudflareR2 {
				config, _ := parseR2Settings(*key)
				settings.KeySuffix = keySuffix(config.AccessKeySecret)
			}
		}
	}
	if baseURL != nil {
		settings.BaseUrl = strings.TrimRight(strings.TrimSpace(*baseURL), "/")
	}
	if emailFrom != nil {
		settings.EmailFrom = strings.TrimSpace(*emailFrom)
	}
	if err := validate(service, settings.ApiKeyCiphertext != nil, settings.BaseUrl, settings.EmailFrom); err != nil {
		return err
	}
	return s.queries.SaveServiceSettings(ctx, settings)
}

// validateAPIKey 限制密钥为可见 ASCII 字符串，供服务凭证与自定义模型供应商共用。
func validateAPIKey(key string) error {
	if key == "" || len(key) > 8192 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return fmt.Errorf("%w: API Key must contain visible ASCII characters", ErrInvalid)
	}
	return nil
}

// keySuffix 只在密钥超过四位时保留末尾四位用于看板脱敏展示。
func keySuffix(key string) string {
	if len(key) > 4 {
		return key[len(key)-4:]
	}
	return ""
}

// validateBaseURL 校验外部接口根地址：生产仅允许 HTTPS，dev 额外允许指向本机回环的 HTTP。
func validateBaseURL(baseURL, appEnv string) error {
	if baseURL == "" || len(baseURL) > 2048 {
		return fmt.Errorf("%w: base URL must be between 1 and 2048 characters", ErrInvalid)
	}
	parsed, err := url.Parse(baseURL)
	isLocalDev := appEnv == "dev" && parsed != nil && parsed.Scheme == "http" &&
		(parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1")
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && !isLocalDev) {
		return fmt.Errorf("%w: use an HTTPS base URL without credentials, query or fragment", ErrInvalid)
	}
	return nil
}

// validate 是服务配置写入边界：只接受固定服务及其配套字段，密钥不出现在错误文本中。
func validate(service string, configured bool, baseURL, emailFrom string) error {
	if len(baseURL) > 2048 || len(emailFrom) > 320 {
		return fmt.Errorf("%w: service fields are too long", ErrInvalid)
	}
	switch service {
	case Resend:
		if baseURL != "" || (configured && emailFrom == "") {
			return fmt.Errorf("%w: Resend requires a sender address", ErrInvalid)
		}
		if emailFrom != "" {
			if _, err := mail.ParseAddress(emailFrom); err != nil {
				return fmt.Errorf("%w: invalid sender address", ErrInvalid)
			}
		}
	case Gemini, Serper, Parallel, EveryInfra, CloudflareR2, AliyunFC:
		if baseURL != "" || emailFrom != "" {
			return fmt.Errorf("%w: unsupported service fields", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unknown service", ErrInvalid)
	}
	return nil
}

// EncryptSecret 使用独立用途作为认证数据，工作区令牌与供应商 Key 不能互相替换。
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
