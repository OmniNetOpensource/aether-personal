// 本文件封装聊天图片的 R2 存储、预签名直传与按需并发读取：启动时按部署环境变量初始化单一 S3 客户端，浏览器按预签名 PUT 直传私有 R2，发消息校验与模型请求直连 R2 读取并校验真实魔数。

package images

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

// ErrNotConfigured 表示服务端部署环境尚未配置 Cloudflare R2 凭证与存储桶。
var ErrNotConfigured = errors.New("cloudflare_r2: service is not configured")

var (
	r2AccessKeyIDPattern     = regexp.MustCompile(`^[a-zA-Z0-9]{8,128}$`)
	r2AccessKeySecretPattern = regexp.MustCompile(`^[a-zA-Z0-9+/=_-]{8,256}$`)
	r2BucketPattern          = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	r2AccountIDPattern       = regexp.MustCompile(`^[a-f0-9]{32}$`)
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

// MaxImageBytes 是单张内联图片的字节上限（20 MiB）；单条消息全部附件合计上限由 MaxFileBytes 控制。
const MaxImageBytes = 20 << 20

const (
	uploadPresignTTL    = 10 * time.Minute
	privateCacheControl = "private, max-age=86400"
)

// Image 的 StorageURL 是持久引用，URL 只用于短期预览，不写入数据库。
type Image struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	StorageURL string `json:"storage_url"`
	Size       int    `json:"size"`
	MIMEType   string `json:"mime_type"`
}

// PresignedUpload 保存浏览器直传私有 R2 所需的预签名 PUT 地址、必填请求头与预签名的附件展示描述。
type PresignedUpload struct {
	UploadURL     string            `json:"upload_url"`
	UploadHeaders map[string]string `json:"upload_headers"`
	Attachment    File              `json:"attachment"`
}

// Store 复用启动时初始化好的 R2 客户端与存储桶配置，承担聊天图片与工作区文件的存取、校验与预签名。
type Store struct {
	r2Client *s3.Client
	r2Bucket string
}

// NewStore 创建图片与文件存储：启动时按部署环境变量构造单一 R2 客户端。
func NewStore(r2 R2Config) *Store {
	return &Store{
		r2Client: newR2Client(r2),
		r2Bucket: r2.Bucket,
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

// ImageExtension 校验并返回受支持视觉图片 MIME 对应的文件扩展名，不信任任意扩展名。
func ImageExtension(mimeType string) (string, bool) {
	switch cleanMIMEType(mimeType) {
	case "image/png":
		return "png", true
	case "image/jpeg":
		return "jpg", true
	case "image/gif":
		return "gif", true
	case "image/webp":
		return "webp", true
	default:
		return "", false
	}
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
	}, func(o *s3.PresignOptions) { o.Expires = uploadPresignTTL })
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

// PresignImageUpload 为已登录用户签发视觉图片直传 R2 的预签名 PUT 地址，同时本地签发 24 小时预览链接。
func (s *Store) PresignImageUpload(ctx context.Context, userID uuid.UUID, name, mimeType string, size int64) (PresignedUpload, error) {
	if size <= 0 || size > MaxImageBytes {
		return PresignedUpload{}, fmt.Errorf("图片必须非空且不超过 20 MB")
	}
	cleanMIME := cleanMIMEType(mimeType)
	ext, ok := ImageExtension(cleanMIME)
	if !ok {
		return PresignedUpload{}, fmt.Errorf("仅支持 PNG、JPEG、GIF 和 WebP 图片")
	}
	client, bucket, err := s.client()
	if err != nil {
		return PresignedUpload{}, err
	}
	cleanName := CleanFileName(name)
	key := "aether-chat/" + userID.String() + "/" + uuid.NewString() + "." + ext
	uploadURL, uploadHeaders, err := presignPutObject(ctx, client, bucket, key, cleanMIME, size)
	if err != nil {
		return PresignedUpload{}, err
	}
	preview, err := s3.NewPresignClient(client).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}, func(o *s3.PresignOptions) { o.Expires = 24 * time.Hour })
	if err != nil {
		return PresignedUpload{}, fmt.Errorf("R2 图片链接生成失败")
	}
	return PresignedUpload{
		UploadURL:     uploadURL,
		UploadHeaders: uploadHeaders,
		Attachment: File{
			Name:       cleanName,
			URL:        preview.URL,
			StorageURL: "oss://" + bucket + "/" + key,
			Size:       size,
			MIMEType:   cleanMIME,
		},
	}, nil
}

// ValidateBytes 在图片上传和 R2 读取这两个外部边界核对真实字节，不信任浏览器的 MIME 声明。
func ValidateBytes(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxImageBytes {
		return "", fmt.Errorf("图片必须非空且不超过 20 MB")
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime, nil
	}
	return "", fmt.Errorf("仅支持 PNG、JPEG、GIF 和 WebP 图片")
}

// Put 将图片写入当前用户专属前缀，随机对象名避免同名文件覆盖。
func (s *Store) Put(ctx context.Context, userID uuid.UUID, name string, data []byte) (Image, error) {
	mime, err := ValidateBytes(data)
	if err != nil {
		return Image{}, err
	}
	client, bucket, err := s.client()
	if err != nil {
		return Image{}, err
	}
	ext := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}[mime]
	key := "aether-chat/" + userID.String() + "/" + uuid.NewString() + "." + ext
	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader(data), ContentType: aws.String(mime), CacheControl: aws.String("private, max-age=86400"), IfNoneMatch: aws.String("*")})
	if err != nil {
		return Image{}, fmt.Errorf("R2 图片上传失败")
	}
	image := Image{Name: name, StorageURL: "oss://" + bucket + "/" + key, Size: len(data), MIMEType: mime}
	image.URL, err = s.Preview(ctx, image.StorageURL)
	return image, err
}

// OwnedReference 在用户消息的入口检查对象归属，禁止把其他用户的图片放入自己的上下文。
func OwnedReference(reference string, userID uuid.UUID) bool {
	parsed, err := url.Parse(reference)
	if err != nil || parsed.Scheme != "oss" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	prefix := "/aether-chat/" + userID.String() + "/"
	return strings.HasPrefix(parsed.Path, prefix) && !strings.Contains(strings.TrimPrefix(parsed.Path, prefix), "/") && !strings.Contains(parsed.Path, "..")
}

// objectKey 只接受当前配置 Bucket 的内部对象，不对用户输入的 HTTP URL 发起抓取。
func objectKey(reference, bucket string) (string, error) {
	parsed, err := url.Parse(reference)
	if err != nil || parsed.Scheme != "oss" || parsed.Host != bucket || !strings.HasPrefix(parsed.Path, "/aether-chat/") || strings.Contains(parsed.Path, "..") || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", fmt.Errorf("无效的 R2 图片引用")
	}
	return strings.TrimPrefix(parsed.Path, "/"), nil
}

// Preview 生成一天有效的私有对象链接；每次历史读取重新签名，签名不作为持久引用保存。
func (s *Store) Preview(ctx context.Context, reference string) (string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return "", err
	}
	key, err := objectKey(reference, bucket)
	if err != nil {
		return "", err
	}
	result, err := s3.NewPresignClient(client).PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, func(o *s3.PresignOptions) { o.Expires = 24 * time.Hour })
	if err != nil {
		return "", fmt.Errorf("R2 图片链接生成失败")
	}
	return result.URL, nil
}

// loadImageBytes 按 oss:// 引用直接从 R2 下载图片并校验真实魔数与大小。
func (s *Store) loadImageBytes(ctx context.Context, reference string) ([]byte, string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return nil, "", err
	}
	key, err := objectKey(reference, bucket)
	if err != nil {
		return nil, "", err
	}
	result, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return nil, "", fmt.Errorf("R2 图片读取失败（获取 %s）: %w", reference, err)
	}
	data, err := io.ReadAll(io.LimitReader(result.Body, MaxImageBytes+1))
	if err := errors.Join(err, result.Body.Close()); err != nil {
		return nil, "", fmt.Errorf("R2 图片读取失败（读取 %s）: %w", reference, err)
	}
	mime, err := ValidateBytes(data)
	if err != nil {
		return nil, "", err
	}
	return data, mime, nil
}

// ResolveMessages 在渠道适配之前将消息中的 oss:// 引用并发从 R2 读取并替换为 base64 data URL；同一张图在单次请求内只拉取一次。
func (s *Store) ResolveMessages(ctx context.Context, messages []json.RawMessage) ([]json.RawMessage, error) {
	resolved := make([]json.RawMessage, len(messages))
	copy(resolved, messages)

	// 先扫描含 oss:// 的消息并收集去重后的引用，便于统一并发回源 R2，避免多图串行等待。
	type parsedMessage struct {
		index   int
		message map[string]json.RawMessage
		blocks  []map[string]json.RawMessage
		urls    map[int]string
	}
	var pending []parsedMessage
	var refs []string
	seen := map[string]struct{}{}
	for index, raw := range messages {
		if !bytes.Contains(raw, []byte("oss://")) {
			continue
		}
		var message map[string]json.RawMessage
		if err := json.Unmarshal(raw, &message); err != nil {
			return nil, err
		}
		var blocks []map[string]json.RawMessage
		if json.Unmarshal(message["content"], &blocks) != nil {
			continue
		}
		urls := map[int]string{}
		for blockIndex, block := range blocks {
			var kind string
			_ = json.Unmarshal(block["type"], &kind)
			if kind != "image_url" {
				continue
			}
			var image struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(block["image_url"], &image)
			if !strings.HasPrefix(image.URL, "oss://") {
				continue
			}
			urls[blockIndex] = image.URL
			if _, exists := seen[image.URL]; !exists {
				seen[image.URL] = struct{}{}
				refs = append(refs, image.URL)
			}
		}
		if len(urls) > 0 {
			pending = append(pending, parsedMessage{index: index, message: message, blocks: blocks, urls: urls})
		}
	}
	if len(refs) == 0 {
		return resolved, nil
	}

	// 按唯一引用并行从 R2 读取并编码，写入按索引隔离的结果切片以避免共享写入竞争。
	encodedByRef := make([]string, len(refs))
	group, loadCtx := errgroup.WithContext(ctx)
	group.SetLimit(8)
	for index, ref := range refs {
		group.Go(func() error {
			data, mime, err := s.loadImageBytes(loadCtx, ref)
			if err != nil {
				return err
			}
			encodedByRef[index] = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}

	encoded := make(map[string]string, len(refs))
	for index, ref := range refs {
		encoded[ref] = encodedByRef[index]
	}
	for _, item := range pending {
		for blockIndex, ref := range item.urls {
			item.blocks[blockIndex]["image_url"], _ = json.Marshal(map[string]string{"url": encoded[ref]})
		}
		item.message["content"], _ = json.Marshal(item.blocks)
		resolved[item.index], _ = json.Marshal(item.message)
	}
	return resolved, nil
}

// parseContentRangeTotal 解析 S3 Range 响应中的 Content-Range 总字节数（格式如 "bytes 0-511/20971520"）。
func parseContentRangeTotal(contentRange string) (int64, bool) {
	if !strings.HasPrefix(contentRange, "bytes ") {
		return 0, false
	}
	_, totalText, ok := strings.Cut(contentRange, "/")
	if !ok {
		return 0, false
	}
	total, err := strconv.ParseInt(strings.TrimSpace(totalText), 10, 64)
	if err != nil || total <= 0 {
		return 0, false
	}
	return total, true
}

// Inspect 通过 Range 请求仅拉取 R2 图片的前 512 字节校验魔数，并从 Content-Range 读取真实总大小，避免发消息校验时把整张大图读入内存。
func (s *Store) Inspect(ctx context.Context, reference string) (int, string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return 0, "", err
	}
	key, err := objectKey(reference, bucket)
	if err != nil {
		return 0, "", err
	}
	result, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Range:  aws.String("bytes=0-511"),
	})
	if err != nil {
		return 0, "", fmt.Errorf("R2 图片读取失败（获取 %s）: %w", reference, err)
	}
	header, err := io.ReadAll(io.LimitReader(result.Body, 512))
	if err := errors.Join(err, result.Body.Close()); err != nil {
		return 0, "", fmt.Errorf("R2 图片读取失败（读取 %s）: %w", reference, err)
	}
	var total int64
	if result.ContentRange != nil && *result.ContentRange != "" {
		parsedTotal, ok := parseContentRangeTotal(*result.ContentRange)
		if !ok {
			return 0, "", fmt.Errorf("R2 图片大小元数据无效")
		}
		total = parsedTotal
	} else {
		total = aws.ToInt64(result.ContentLength)
	}
	if total <= 0 || total > MaxImageBytes || len(header) == 0 {
		return 0, "", fmt.Errorf("图片必须非空且不超过 20 MB")
	}
	mime, err := ValidateBytes(header)
	if err != nil {
		return 0, "", err
	}
	return int(total), mime, nil
}
