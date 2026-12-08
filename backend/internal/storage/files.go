// 本文件管理聊天工作区文件的 R2 预签名直传、服务端流式读写与下载签名：文件保存在用户专属子目录，下载链接按原文件名返回。

package storage

import (
	"context"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

// MaxFileBytes 是单个工作区附件与单条消息全部附件合计的字节上限（50 MiB）。
const MaxFileBytes = 50 << 20

// File 保存工作区文件在消息中的持久对象引用与展示信息；URL 只在读取聊天记录时临时签名。
type File struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	StorageURL string `json:"storage_url"`
	Size       int64  `json:"size"`
	MIMEType   string `json:"mime_type"`
}

// CleanFileName 提取安全的单层文件名，去掉路径分隔符与控制字符，供下载头与工作区落盘共用。
func CleanFileName(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	base := strings.TrimSpace(filepath.Base(trimmed))
	var cleaned strings.Builder
	for _, r := range base {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			continue
		}
		cleaned.WriteRune(r)
	}
	result := strings.Trim(cleaned.String(), " ")
	if result == "" || result == "." || result == ".." {
		return "attachment.bin"
	}
	if utf8.RuneCountInString(result) > 200 {
		runes := []rune(result)
		ext := []rune(filepath.Ext(result))
		if len(ext) > 0 && len(ext) < 20 {
			result = string(runes[:200-len(ext)]) + string(ext)
		} else {
			result = string(runes[:200])
		}
	}
	return result
}

// cleanMIMEType 规范化客户端或系统上报的媒体类型，缺失或含非法字符时统一回退为二进制流。
func cleanMIMEType(raw string) string {
	mediaType, _, _ := strings.Cut(strings.TrimSpace(raw), ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" || len(mediaType) > 128 || !strings.Contains(mediaType, "/") || strings.ContainsAny(mediaType, " \t\r\n\"'\\") {
		return "application/octet-stream"
	}
	return mediaType
}

// PresignFileUpload 为已登录用户签发工作区文件直传 R2 的预签名 PUT 地址，同时本地签发带原文件名的 24 小时下载链接。
func (s *Store) PresignFileUpload(ctx context.Context, userID uuid.UUID, name, mimeType string, size int64) (PresignedUpload, error) {
	if size <= 0 {
		return PresignedUpload{}, fmt.Errorf("文件不能为空")
	}
	if size > MaxFileBytes {
		return PresignedUpload{}, fmt.Errorf("单个文件不能超过 50 MB")
	}
	client, bucket, err := s.client()
	if err != nil {
		return PresignedUpload{}, err
	}
	cleanName := CleanFileName(name)
	cleanMIME := cleanMIMEType(mimeType)
	key := "aether-chat/" + userID.String() + "/files/" + uuid.NewString()
	uploadURL, uploadHeaders, err := presignPutObject(ctx, client, bucket, key, cleanMIME, size)
	if err != nil {
		return PresignedUpload{}, err
	}
	downloadURL, err := presignDownload(ctx, client, bucket, key, cleanName)
	if err != nil {
		return PresignedUpload{}, err
	}
	return PresignedUpload{
		UploadURL:     uploadURL,
		UploadHeaders: uploadHeaders,
		Attachment: File{
			Name:       cleanName,
			URL:        downloadURL,
			StorageURL: "oss://" + bucket + "/" + key,
			Size:       size,
			MIMEType:   cleanMIME,
		},
	}, nil
}

// PutFile 按已知长度流式上传工作区文件，避免为计算载荷哈希而缓存整个文件。
func (s *Store) PutFile(ctx context.Context, userID uuid.UUID, name, mimeType string, body io.Reader, size int64) (File, error) {
	if size <= 0 || size > MaxFileBytes {
		return File{}, fmt.Errorf("文件大小必须在 1 字节到 50 MiB 之间")
	}
	client, bucket, err := s.client()
	if err != nil {
		return File{}, err
	}
	cleanName := CleanFileName(name)
	cleanMIME := cleanMIMEType(mimeType)
	key := "aether-chat/" + userID.String() + "/files/" + uuid.NewString()
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(cleanMIME),
		CacheControl:  aws.String("private, max-age=86400"),
		IfNoneMatch:   aws.String("*"),
	}, func(o *s3.Options) {
		o.APIOptions = append(o.APIOptions, v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware)
	})
	if err != nil {
		return File{}, fmt.Errorf("R2 文件上传失败: %w", err)
	}
	storageURL := "oss://" + bucket + "/" + key
	downloadURL, err := s.DownloadURL(ctx, storageURL, cleanName)
	if err != nil {
		return File{}, err
	}
	return File{Name: cleanName, URL: downloadURL, StorageURL: storageURL, Size: size, MIMEType: cleanMIME}, nil
}

// OwnedFileReference 检查文件对象引用属于当前用户的 files 子目录，与视觉图片引用严格隔离。
func OwnedFileReference(reference string, userID uuid.UUID) bool {
	parsed, err := url.Parse(reference)
	if err != nil || parsed.Scheme != "oss" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	prefix := "/aether-chat/" + userID.String() + "/files/"
	return strings.HasPrefix(parsed.Path, prefix) && !strings.Contains(strings.TrimPrefix(parsed.Path, prefix), "/") && !strings.Contains(parsed.Path, "..")
}

// fileObjectKey 只接受当前配置 Bucket 下 aether-chat/*/files/* 的内部文件对象。
func fileObjectKey(reference, bucket string) (string, error) {
	parsed, err := url.Parse(reference)
	if err != nil || parsed.Scheme != "oss" || parsed.Host != bucket || !strings.HasPrefix(parsed.Path, "/aether-chat/") || !strings.Contains(parsed.Path, "/files/") || strings.Contains(parsed.Path, "..") || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", fmt.Errorf("无效的 R2 文件引用")
	}
	return strings.TrimPrefix(parsed.Path, "/"), nil
}

// presignDownload 统一签发带 RFC 5987 原始文件名的 24 小时私有附件下载链接。
func presignDownload(ctx context.Context, client *s3.Client, bucket, key, fileName string) (string, error) {
	cleanName := CleanFileName(fileName)
	disposition := "attachment; filename*=UTF-8''" + url.PathEscape(cleanName)
	result, err := s3.NewPresignClient(client).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket:                     aws.String(bucket),
		Key:                        aws.String(key),
		ResponseContentDisposition: aws.String(disposition),
	}, func(o *s3.PresignOptions) { o.Expires = 24 * time.Hour })
	if err != nil {
		return "", fmt.Errorf("R2 文件下载链接生成失败")
	}
	return result.URL, nil
}

// DownloadURL 签发一天有效的私有文件下载链接，并通过 RFC 5987 Content-Disposition 还原原始中英文文件名。
func (s *Store) DownloadURL(ctx context.Context, reference, fileName string) (string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return "", err
	}
	key, err := fileObjectKey(reference, bucket)
	if err != nil {
		return "", err
	}
	return presignDownload(ctx, client, bucket, key, fileName)
}

// DownloadImageURL 签发一天有效的私有图片下载链接，强制浏览器按原文件名下载而非跨域预览打开。
func (s *Store) DownloadImageURL(ctx context.Context, reference, fileName string) (string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return "", err
	}
	key, err := objectKey(reference, bucket)
	if err != nil {
		return "", err
	}
	return presignDownload(ctx, client, bucket, key, fileName)
}

// InspectFile 向 R2 读取文件真实大小与媒体类型，发消息入口据此校验总体积。
func (s *Store) InspectFile(ctx context.Context, reference string) (int64, string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return 0, "", err
	}
	key, err := fileObjectKey(reference, bucket)
	if err != nil {
		return 0, "", err
	}
	result, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil || aws.ToInt64(result.ContentLength) <= 0 || aws.ToInt64(result.ContentLength) > MaxFileBytes {
		return 0, "", fmt.Errorf("R2 文件不存在或超出大小限制")
	}
	mimeType := "application/octet-stream"
	if result.ContentType != nil && *result.ContentType != "" {
		mimeType = cleanMIMEType(*result.ContentType)
	}
	return aws.ToInt64(result.ContentLength), mimeType, nil
}

// OpenObject 打开当前 Bucket 下任意聊天图片或文件的读取流，供 sandbox_import_file 按需流式写入 /mnt/workspace。
func (s *Store) OpenObject(ctx context.Context, reference string) (io.ReadCloser, error) {
	client, bucket, err := s.client()
	if err != nil {
		return nil, err
	}
	key, err := fileObjectKey(reference, bucket)
	if err != nil {
		key, err = objectKey(reference, bucket)
		if err != nil {
			return nil, err
		}
	}
	result, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return nil, fmt.Errorf("读取 R2 附件失败: %w", err)
	}
	return result.Body, nil
}
