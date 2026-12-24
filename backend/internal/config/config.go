// 本文件读取基础设施、第三方服务凭证与加密主密钥等部署环境变量，供后端启动时统一装配。

package config

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// SMSConfig 保存阿里云号码认证（短信认证 API）凭据与系统赠送签名/模板；四项全空时关闭手机验证码认证。
type SMSConfig struct {
	AccessKeyID     string
	AccessKeySecret string
	SignName        string
	TemplateCode    string
}

// Enabled 返回是否已完整配置阿里云短信认证能力。
func (c SMSConfig) Enabled() bool {
	return c.AccessKeyID != "" && c.AccessKeySecret != "" && c.SignName != "" && c.TemplateCode != ""
}

// Validate 要求阿里云短信认证四项环境变量同时配置或全部留空。
func (c SMSConfig) Validate() error {
	anySet := c.AccessKeyID != "" || c.AccessKeySecret != "" || c.SignName != "" || c.TemplateCode != ""
	if anySet && !c.Enabled() {
		return fmt.Errorf("configure all of SMS_ALIYUN_ACCESS_KEY_ID, SMS_ALIYUN_ACCESS_KEY_SECRET, SMS_ALIYUN_SIGN_NAME and SMS_ALIYUN_TEMPLATE_CODE, or leave all empty")
	}
	return nil
}

type Config struct {
	Sandbox              sandbox.Config
	R2                   storage.R2Config
	Push                 push.Config
	SMS                  SMSConfig
	Services             services.StaticConfig
	CFAccessTeamDomain   string
	CFAccessAUD          string
	ServiceEncryptionKey []byte
	TurnstileSiteKey     string
	TurnstileSecretKey   string
	TurnstileHostname    string
	PublicOrigin         string
	AppEnv               string
	Port                 string
	DatabaseURL          string
	RedisURL             string
	DatabaseMaxConns     int32
	AgentCapacity        int32
	FrontendDir          string
	ErrorCollectorUserID *uuid.UUID
}

func Load() (Config, error) {
	appEnv := os.Getenv("APP_ENV")
	if appEnv != "dev" && appEnv != "prod" {

		return Config{}, fmt.Errorf("APP_ENV must be dev or prod, got %q", appEnv)
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}

	// 服务进程必须配置 REDIS_URL；导入命令不涉及跨实例信号，留空时跳过解析。
	redisURL := strings.TrimSpace(os.Getenv("REDIS_URL"))
	if redisURL != "" {
		if _, err := redis.ParseURL(redisURL); err != nil {
			return Config{}, fmt.Errorf("invalid REDIS_URL: %w", err)
		}
	}

	databaseMaxConns := int32(20)
	if value := os.Getenv("DATABASE_MAX_CONNS"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed < 5 {
			return Config{}, fmt.Errorf("DATABASE_MAX_CONNS must be at least 5, got %q", value)
		}
		databaseMaxConns = int32(parsed)
	}

	// 单实例并行用户数采用保守的连接预算；Runner 仅在短查询和事务期间使用连接。
	agentCapacity := databaseMaxConns - 4
	if value := os.Getenv("AGENT_CAPACITY"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed < 1 || parsed > int64(databaseMaxConns-4) {
			return Config{}, fmt.Errorf("AGENT_CAPACITY must be between 1 and DATABASE_MAX_CONNS - 4, got %q", value)
		}
		agentCapacity = int32(parsed)
	}

	// Cloudflare R2 作为部署级私有附件存储由环境变量提供；全部留空时允许启动，调用附件接口再报未配置。
	r2Config := storage.R2Config{
		AccountID:       strings.TrimSpace(os.Getenv("R2_ACCOUNT_ID")),
		Bucket:          strings.TrimSpace(os.Getenv("R2_BUCKET")),
		AccessKeyID:     strings.TrimSpace(os.Getenv("R2_ACCESS_KEY_ID")),
		AccessKeySecret: strings.TrimSpace(os.Getenv("R2_ACCESS_KEY_SECRET")),
	}
	if _, err := storage.ValidateR2Config(r2Config); err != nil {
		return Config{}, err
	}

	// 沙箱可暂不配置；一旦调用工具，运行时检查地域、模板和 VPC 是否完整。
	sandboxTimeout := 10 * time.Minute
	if value := os.Getenv("SANDBOX_TIMEOUT"); value != "" {
		parsed, err := time.ParseDuration(value)
		if err != nil || parsed < time.Minute || parsed > time.Hour {
			return Config{}, fmt.Errorf("SANDBOX_TIMEOUT must be between 1m and 1h")
		}
		sandboxTimeout = parsed
	}
	var switches []string
	for _, value := range strings.Split(os.Getenv("SANDBOX_VSWITCH_IDS"), ",") {
		if value = strings.TrimSpace(value); value != "" {
			switches = append(switches, value)
		}
	}
	quotaGiB := sandbox.DefaultWorkspaceQuotaGiB
	if value := strings.TrimSpace(os.Getenv("SANDBOX_NAS_QUOTA_GIB")); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("SANDBOX_NAS_QUOTA_GIB must be an integer, got %q", value)
		}
		quotaGiB = parsed
	}
	quotaFiles := sandbox.DefaultWorkspaceQuotaFiles
	if value := strings.TrimSpace(os.Getenv("SANDBOX_NAS_QUOTA_FILES")); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("SANDBOX_NAS_QUOTA_FILES must be an integer, got %q", value)
		}
		quotaFiles = parsed
	}
	provisionConfig := sandbox.ProvisionConfig{
		AccessKeyID:     strings.TrimSpace(os.Getenv("SANDBOX_ALIYUN_ACCESS_KEY_ID")),
		AccessKeySecret: strings.TrimSpace(os.Getenv("SANDBOX_ALIYUN_ACCESS_KEY_SECRET")),
		AccountID:       strings.TrimSpace(os.Getenv("SANDBOX_ALIYUN_ACCOUNT_ID")),
		FileSystemID:    strings.TrimSpace(os.Getenv("SANDBOX_NAS_FILE_SYSTEM_ID")),
		ZoneID:          strings.TrimSpace(os.Getenv("SANDBOX_NAS_AZONE")),
		QuotaGiB:        quotaGiB,
		QuotaFiles:      quotaFiles,
	}
	if _, err := provisionConfig.ValidateProvision(); err != nil {
		return Config{}, err
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// 对外公开访问源地址，供 Web Push VAPID 主体与沙箱 CLI 默认回调使用；dev 默认使用本机端口，prod 留空时不阻断主服务启动。
	publicOrigin := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_ORIGIN")), "/")
	if publicOrigin == "" && appEnv == "dev" {
		publicOrigin = "http://localhost:" + port
	}
	if publicOrigin != "" {
		if err := validateOriginURL(publicOrigin, appEnv == "dev"); err != nil {
			return Config{}, fmt.Errorf("invalid PUBLIC_ORIGIN: %w", err)
		}
	}

	// 沙箱内平台 HTTP API 与高德代理回调地址：允许通过 SANDBOX_API_BASE_URL 单独覆盖，未配置时回退至 PUBLIC_ORIGIN。
	sandboxAPIBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("SANDBOX_API_BASE_URL")), "/")
	if sandboxAPIBaseURL != "" {
		if err := validateOriginURL(sandboxAPIBaseURL, appEnv == "dev"); err != nil {
			return Config{}, fmt.Errorf("invalid SANDBOX_API_BASE_URL: %w", err)
		}
	} else {
		sandboxAPIBaseURL = publicOrigin
	}

	sandboxConfig := sandbox.Config{
		Region:          strings.TrimSpace(os.Getenv("SANDBOX_REGION")),
		Template:        strings.TrimSpace(os.Getenv("SANDBOX_TEMPLATE")),
		VPCID:           strings.TrimSpace(os.Getenv("SANDBOX_VPC_ID")),
		SecurityGroupID: strings.TrimSpace(os.Getenv("SANDBOX_SECURITY_GROUP_ID")),
		VSwitchIDs:      switches,
		Timeout:         sandboxTimeout,
		APIBaseURL:      sandboxAPIBaseURL,
		Provision:       provisionConfig,
	}

	// 第三方服务凭证统一由部署环境变量提供；留空不阻止启动，调用对应能力时报未配置。
	serviceConfig := services.StaticConfig{
		OpenRouterAPIKey: strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")),
		GeminiAPIKey:     strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		SerperAPIKey:     strings.TrimSpace(os.Getenv("SERPER_API_KEY")),
		ParallelAPIKey:   strings.TrimSpace(os.Getenv("PARALLEL_API_KEY")),
		EveryInfraAPIKey: strings.TrimSpace(os.Getenv("EVERYINFRA_API_KEY")),
		AliyunFCAPIKey:   strings.TrimSpace(os.Getenv("ALIYUN_FC_API_KEY")),
		AmapAPIKey:       strings.TrimSpace(os.Getenv("AMAP_API_KEY")),
	}
	if err := services.ValidateStaticConfig(serviceConfig); err != nil {
		return Config{}, err
	}

	// 沙箱令牌与 ChatGPT OAuth 令牌使用部署主密钥做 AES-GCM 加解密。
	serviceEncryptionKey, err := base64.StdEncoding.DecodeString(os.Getenv("SERVICE_ENCRYPTION_KEY"))
	if err != nil || len(serviceEncryptionKey) != 32 {
		return Config{}, fmt.Errorf("SERVICE_ENCRYPTION_KEY must be a base64-encoded 32-byte key")
	}

	// 管理接口统一通过 Cloudflare Access JWT 鉴权；prod 留空则关闭管理入口，dev 留空则允许本机直连。
	cfAccessTeamDomain := strings.TrimSpace(os.Getenv("CF_ACCESS_TEAM_DOMAIN"))
	cfAccessAUD := strings.TrimSpace(os.Getenv("CF_ACCESS_AUD"))
	if cfAccessTeamDomain != "" {
		normalized := cfAccessTeamDomain
		if !strings.Contains(normalized, "://") {
			normalized = "https://" + normalized
		}
		parsed, err := url.Parse(normalized)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
			return Config{}, fmt.Errorf("invalid CF_ACCESS_TEAM_DOMAIN %q", cfAccessTeamDomain)
		}
		cfAccessTeamDomain = strings.ToLower(parsed.Host)
	}
	if (cfAccessTeamDomain == "") != (cfAccessAUD == "") {
		return Config{}, fmt.Errorf("CF_ACCESS_TEAM_DOMAIN and CF_ACCESS_AUD must both be set or both be empty")
	}

	// 可选的服务端错误采集接收人：留空关闭，填错格式时在启动阶段立即失败。
	var errorCollectorUserID *uuid.UUID
	if raw := strings.TrimSpace(os.Getenv("ERROR_COLLECTOR_USER_ID")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil || parsed == uuid.Nil {
			return Config{}, fmt.Errorf("invalid ERROR_COLLECTOR_USER_ID %q", raw)
		}
		errorCollectorUserID = &parsed
	}

	// Web Push（VAPID）由部署环境变量提供；公私钥全留空时不阻断启动并关闭设备通知能力。
	vapidPublicKey := strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY"))
	vapidPrivateKey := strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY"))
	vapidSubject := strings.TrimSpace(os.Getenv("VAPID_SUBJECT"))
	if (vapidPublicKey != "" || vapidPrivateKey != "") && vapidSubject == "" {
		if strings.HasPrefix(publicOrigin, "https://") {
			vapidSubject = publicOrigin
		} else if appEnv == "dev" {
			vapidSubject = "mailto:noreply@localhost"
		}
	}
	pushConfig := push.Config{
		PublicKey:  vapidPublicKey,
		PrivateKey: vapidPrivateKey,
		Subject:    vapidSubject,
	}
	if _, err := push.ValidateConfig(pushConfig); err != nil {
		return Config{}, err
	}

	// 阿里云号码认证（短信认证）配置；四项全空时不阻塞启动并关闭生产手机验证码登录。
	smsConfig := SMSConfig{
		AccessKeyID:     strings.TrimSpace(os.Getenv("SMS_ALIYUN_ACCESS_KEY_ID")),
		AccessKeySecret: strings.TrimSpace(os.Getenv("SMS_ALIYUN_ACCESS_KEY_SECRET")),
		SignName:        strings.TrimSpace(os.Getenv("SMS_ALIYUN_SIGN_NAME")),
		TemplateCode:    strings.TrimSpace(os.Getenv("SMS_ALIYUN_TEMPLATE_CODE")),
	}
	if err := smsConfig.Validate(); err != nil {
		return Config{}, err
	}

	return Config{
		Sandbox:              sandboxConfig,
		R2:                   r2Config,
		Push:                 pushConfig,
		SMS:                  smsConfig,
		Services:             serviceConfig,
		AppEnv:               appEnv,
		CFAccessTeamDomain:   cfAccessTeamDomain,
		CFAccessAUD:          cfAccessAUD,
		ServiceEncryptionKey: serviceEncryptionKey,
		TurnstileSiteKey:     strings.TrimSpace(os.Getenv("TURNSTILE_SITE_KEY")),
		TurnstileSecretKey:   strings.TrimSpace(os.Getenv("TURNSTILE_SECRET_KEY")),
		TurnstileHostname:    strings.ToLower(strings.TrimSpace(os.Getenv("TURNSTILE_HOSTNAME"))),
		PublicOrigin:         publicOrigin,
		Port:                 port,
		DatabaseURL:          databaseURL,
		RedisURL:             redisURL,
		DatabaseMaxConns:     databaseMaxConns,
		AgentCapacity:        agentCapacity,
		FrontendDir:          os.Getenv("FRONTEND_DIR"),
		ErrorCollectorUserID: errorCollectorUserID,
	}, nil
}

// validateOriginURL 校验纯 origin 格式的源地址（无用户信息、无路径、无查询或片段标识），prod 下强制要求 https。
func validateOriginURL(raw string, allowHTTP bool) error {
	if strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("must not contain query or fragment")
	}
	parsed, err := url.Parse(raw)
	validScheme := parsed != nil && (parsed.Scheme == "https" || (allowHTTP && parsed.Scheme == "http"))
	if err != nil || !validScheme || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("must be a plain origin URL")
	}
	return nil
}
