// 本文件封装 Cloudflare R2 配置校验、单一 S3 客户端初始化与通用预签名上传底座，供图片、工作区文件与朗读语音缓存共用。

package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// R2 存储契约错误，区分未配置、对象不存在、引用非法与无效图片格式，避免上层误判基础设施故障。
var (
	ErrNotConfigured    = errors.New("cloudflare_r2: service is not configured")
	ErrObjectNotFound   = errors.New("cloudflare_r2: object not found")
	ErrInvalidReference = errors.New("cloudflare_r2: invalid object reference")
	ErrInvalidImage     = errors.New("仅支持 PNG、JPEG、GIF 和 WebP 图片")
)

var (
	r2AccessKeyIDPattern     = regexp.MustCompile(`^[a-zA-Z0-9]{8,128}$`)
	r2AccessKeySecretPattern = regexp.MustCompile(`^[a-zA-Z0-9+/=_-]{8,256}$`)
	r2BucketPattern          = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	r2AccountIDPattern       = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

const (
	// UploadPresignTTL 导出一次 R2 预签名 PUT 上传链接的有效期，供 HTTP 响应与 Redis 待完成窗口共用同一真相源。
	UploadPresignTTL    = 10 * time.Minute
	privateCacheControl = "private, max-age=86400"
)

// R2Config 保存从部署环境变量读取的 Cloudflare R2 访问凭证与目标存储桶。
type R2Config struct {
	AccessKeyID     string
	AccessKeySecret string
	Bucket          string
	AccountID       string
}

// ValidateR2Config 校验部署环境中的 R2 配置：全部留空表示未启用，部分填写或格式不合法时在启动期报错。
func ValidateR2Config(cfg R2Config) (bool, error) {
	if cfg.AccessKeyID == "" && cfg.AccessKeySecret == "" && cfg.Bucket == "" && cfg.AccountID == "" {
		return false, nil
	}
	if !r2AccessKeyIDPattern.MatchString(cfg.AccessKeyID) ||
		!r2AccessKeySecretPattern.MatchString(cfg.AccessKeySecret) ||
		!r2BucketPattern.MatchString(cfg.Bucket) ||
		!r2AccountIDPattern.MatchString(cfg.AccountID) {
		return false, errors.New("invalid R2_ACCOUNT_ID, R2_BUCKET, R2_ACCESS_KEY_ID or R2_ACCESS_KEY_SECRET")
	}
	return true, nil
}

// PresignedUpload 保存浏览器直传私有 R2 所需的预签名 PUT 地址、必填请求头与预签名的附件展示描述。
type PresignedUpload struct {
	UploadURL     string            `json:"upload_url"`
	UploadHeaders map[string]string `json:"upload_headers"`
	Attachment    File              `json:"attachment"`
}

// Store 复用启动时初始化好的 R2 客户端、存储桶配置与图片内存缓存，承担聊天图片、工作区文件与朗读语音的存取、校验与预签名。
type Store struct {
	r2Client   *s3.Client
	r2Bucket   string
	imageCache *imageCache
}

// NewStore 创建对象存储：启动时按部署环境变量构造单一 R2 客户端与进程内图片 LRU 缓存。
func NewStore(r2 R2Config) *Store {
	return &Store{
		r2Client:   newR2Client(r2),
		r2Bucket:   r2.Bucket,
		imageCache: newImageCache(imageCacheMaxBytes, imageCacheMaxEntryBytes),
	}
}

// newR2Client 将部署配置的 R2 凭证转换成单一可复用的官方 S3 客户端，仅使用固定的 R2 HTTPS 端点。
func newR2Client(cfg R2Config) *s3.Client {
	if configured, err := ValidateR2Config(cfg); err != nil || !configured {
		return nil
	}
	awsConfig := aws.Config{
		Region: "auto", Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.AccessKeySecret, ""),
		BaseEndpoint:               aws.String("https://" + cfg.AccountID + ".r2.cloudflarestorage.com"),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		HTTPClient: &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	return s3.NewFromConfig(awsConfig, func(o *s3.Options) { o.UsePathStyle = true })
}

// client 返回已初始化的 R2 客户端与存储桶名称；部署未配置 R2 时返回 ErrNotConfigured。
func (s *Store) client() (*s3.Client, string, error) {
	if s.r2Client == nil || s.r2Bucket == "" {
		return nil, "", ErrNotConfigured
	}
	return s.r2Client, s.r2Bucket, nil
}

// presignPutObject 生成 10 分钟有效的一次性 PutObject 预签名链接，锁定精确字节长度、内容类型与禁止覆盖头。
func presignPutObject(ctx context.Context, client *s3.Client, bucket, key, contentType string, size int64) (string, map[string]string, error) {
	result, err := s3.NewPresignClient(client).PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(size),
		CacheControl:  aws.String(privateCacheControl),
		IfNoneMatch:   aws.String("*"),
	}, func(o *s3.PresignOptions) { o.Expires = UploadPresignTTL })
	if err != nil {
		return "", nil, fmt.Errorf("R2 上传签名生成失败: %w", err)
	}
	// Content-Length 已编入 V4 签名以防伪造体积，但浏览器 Fetch 禁止脚本手动设置该头并会自动按 File 大小填充，因此不返回给前端。
	headers := make(map[string]string, len(result.SignedHeader))
	for name, value := range result.SignedHeader {
		if strings.EqualFold(name, "Host") || strings.EqualFold(name, "Content-Length") {
			continue
		}
		headers[name] = strings.Join(value, ",")
	}
	return result.URL, headers, nil
}
