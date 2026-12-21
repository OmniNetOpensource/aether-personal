// 本文件管理聊天工作区文件的 R2 预签名直传、短时效直读签名、纯文本直读、视频魔数识别与范围流式读取：文件保存在用户专属子目录，下载链接按原文件名返回。

package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
)

const (
	// MaxFileBytes 是单个工作区附件与单条消息全部附件合计的字节上限（50 MiB）。
	MaxFileBytes = 50 << 20
	// textSniffBytes 是读取 R2 文件前先嗅探二进制特征的头部字节数，避免把大二进制文件整块拉入内存。
	textSniffBytes = 4096
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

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

// PresignFileUpload 为已登录用户签发工作区文件直传 R2 的预签名 PUT 地址。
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
	return PresignedUpload{
		UploadURL:     uploadURL,
		UploadHeaders: uploadHeaders,
		Attachment: File{
			Name:       cleanName,
			StorageURL: "oss://" + bucket + "/" + key,
			Size:       size,
			MIMEType:   cleanMIME,
		},
	}, nil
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

// OpenObject 按当前 Bucket 下已核验归属的 oss:// 引用流式打开图片或文件对象，供后端直接透传给沙箱。
func (s *Store) OpenObject(ctx context.Context, reference string) (io.ReadCloser, int64, string, error) {
	client, bucket, err := s.client()
	if err != nil {
		return nil, 0, "", err
	}
	key, err := fileObjectKey(reference, bucket)
	if err != nil {
		key, err = objectKey(reference, bucket)
		if err != nil {
			return nil, 0, "", fmt.Errorf("%w: %v", ErrInvalidReference, err)
		}
	}
	result, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		var noSuchKey *s3types.NoSuchKey
		var notFound *s3types.NotFound
		if errors.As(err, &noSuchKey) || errors.As(err, &notFound) {
			return nil, 0, "", ErrObjectNotFound
		}
		return nil, 0, "", fmt.Errorf("读取 R2 附件失败: %w", err)
	}
	mimeType := "application/octet-stream"
	if result.ContentType != nil && *result.ContentType != "" {
		mimeType = cleanMIMEType(*result.ContentType)
	}
	return result.Body, aws.ToInt64(result.ContentLength), mimeType, nil
}

// PutObjectStream 将沙箱上传的临时文件流直接写入 R2：图片落用户图片前缀，其余落 files 子目录。
func (s *Store) PutObjectStream(ctx context.Context, userID uuid.UUID, name, mimeType string, size int64, body io.ReadSeeker, isImage bool) (File, error) {
	cleanName := CleanFileName(name)
	cleanMIME := cleanMIMEType(mimeType)
	var key string
	var cacheControl *string
	if isImage {
		if size <= 0 || size > MaxImageBytes {
			return File{}, fmt.Errorf("图片必须非空且不超过 20 MB")
		}
		ext, ok := ImageExtension(cleanMIME)
		if !ok {
			return File{}, fmt.Errorf("仅支持 PNG、JPEG、GIF 和 WebP 图片")
		}
		key = "aether-chat/" + userID.String() + "/" + uuid.NewString() + "." + ext
		cacheControl = aws.String("private, max-age=86400")
	} else {
		if size <= 0 || size > MaxFileBytes {
			return File{}, fmt.Errorf("文件必须非空且不超过 50 MB")
		}
		key = "aether-chat/" + userID.String() + "/files/" + uuid.NewString()
	}

	client, bucket, err := s.client()
	if err != nil {
		return File{}, err
	}
	if _, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(cleanMIME),
		CacheControl:  cacheControl,
		IfNoneMatch:   aws.String("*"),
	}); err != nil {
		return File{}, fmt.Errorf("R2 上传失败: %w", err)
	}
	return File{
		Name:       cleanName,
		StorageURL: "oss://" + bucket + "/" + key,
		Size:       size,
		MIMEType:   cleanMIME,
	}, nil
}

// isBinaryPrefix 快速判断头部字节是否属于明显二进制或 PDF 载荷，用于提前中止下载大文件。
func isBinaryPrefix(prefix []byte) bool {
	if bytes.IndexByte(prefix, 0) >= 0 {
		return true
	}
	// 纯 ASCII 头的未压缩 PDF 也可能满足 UTF-8，按魔数直接排除，避免把 PDF 原码当纯文本读出。
	return bytes.HasPrefix(bytes.TrimPrefix(prefix, utf8BOM), []byte("%PDF-"))
}

// ReadTextFile 读取不超过 maxBytes 的 UTF-8 纯文本附件：先核对大小并嗅探头部，超限或二进制文件直接返回 isText=false 且不继续下载。
func (s *Store) ReadTextFile(ctx context.Context, reference string, maxBytes int64) (int64, string, bool, error) {
	client, bucket, err := s.client()
	if err != nil {
		return 0, "", false, err
	}
	key, err := fileObjectKey(reference, bucket)
	if err != nil {
		return 0, "", false, err
	}
	result, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return 0, "", false, fmt.Errorf("读取 R2 附件失败: %w", err)
	}
	defer result.Body.Close()

	size := aws.ToInt64(result.ContentLength)
	if size <= 0 || size > MaxFileBytes {
		return 0, "", false, fmt.Errorf("R2 文件不存在或超出大小限制")
	}
	if size > maxBytes {
		return size, "", false, nil
	}

	// 先读前 4 KiB 检测 NUL 字节与 PDF 魔数，命中时直接关闭连接，避免把数 MB 二进制完整读入内存。
	var sniff [textSniffBytes]byte
	n, readErr := io.ReadFull(io.LimitReader(result.Body, maxBytes+1), sniff[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return 0, "", false, fmt.Errorf("读取 R2 附件失败: %w", readErr)
	}
	prefix := sniff[:n]
	if isBinaryPrefix(prefix) {
		return size, "", false, nil
	}

	var buf bytes.Buffer
	buf.Grow(int(size))
	buf.Write(prefix)
	if readErr == nil {
		if _, copyErr := io.Copy(&buf, io.LimitReader(result.Body, maxBytes+1-int64(n))); copyErr != nil {
			return 0, "", false, fmt.Errorf("读取 R2 附件失败: %w", copyErr)
		}
	}
	data := buf.Bytes()
	if len(data) == 0 || int64(len(data)) > maxBytes || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return size, "", false, nil
	}
	return size, string(bytes.TrimPrefix(data, utf8BOM)), true, nil
}

// PlayableVideoMIME 判断媒体类型是否属于浏览器可安全内联播放的视频格式白名单。
func PlayableVideoMIME(mimeType string) bool {
	switch cleanMIMEType(mimeType) {
	case "video/mp4", "video/webm", "video/quicktime":
		return true
	default:
		return false
	}
}

// parseEBMLVint 读取 EBML 变长无符号整数，返回解码值、消耗字节数及是否合法。
func parseEBMLVint(data []byte, keepMarker bool) (uint64, int, bool) {
	if len(data) == 0 || data[0] == 0 {
		return 0, 0, false
	}
	width := 1
	mask := byte(0x80)
	for width <= 8 && (data[0]&mask) == 0 {
		mask >>= 1
		width++
	}
	if width > 8 || width > len(data) {
		return 0, 0, false
	}
	value := uint64(data[0])
	if !keepMarker {
		value &= uint64(mask - 1)
	}
	for i := 1; i < width; i++ {
		value = (value << 8) | uint64(data[i])
	}
	return value, width, true
}

// isWebMHeader 按 EBML 规范解析头部的 DocType 元素（ID 0x4282），仅在精确声明 "webm" 时返回 true。
func isWebMHeader(head []byte) bool {
	if len(head) < 5 || !bytes.Equal(head[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return false
	}
	headerSize, sizeWidth, ok := parseEBMLVint(head[4:], false)
	if !ok {
		return false
	}
	pos := 4 + sizeWidth
	end := len(head)
	if headerSize < uint64(end-pos) {
		end = pos + int(headerSize)
	}
	for pos < end {
		elemID, idWidth, ok := parseEBMLVint(head[pos:end], true)
		if !ok {
			return false
		}
		pos += idWidth
		elemSize, elemSizeWidth, ok := parseEBMLVint(head[pos:end], false)
		if !ok {
			return false
		}
		pos += elemSizeWidth
		if elemSize > uint64(end-pos) {
			return false
		}
		payload := head[pos : pos+int(elemSize)]
		if elemID == 0x4282 {
			return string(bytes.TrimRight(payload, "\x00")) == "webm"
		}
		pos += int(elemSize)
	}
	return false
}

// DetectVideoMIME 基于容器头部魔数识别浏览器可播视频格式（MP4、WebM、QuickTime MOV），严格排除 MKV、纯音频 M4A 及图片容器。
func DetectVideoMIME(head []byte) (string, bool) {
	if isWebMHeader(head) {
		return "video/webm", true
	}
	// ISO BMFF ftyp 盒最小结构为 16 字节（size[4] + "ftyp"[4] + major_brand[4] + minor_version[4]），且总长按 4 字节对齐。
	if len(head) < 16 || !bytes.Equal(head[4:8], []byte("ftyp")) {
		return "", false
	}
	boxSize := binary.BigEndian.Uint32(head[:4])
	if boxSize < 16 || boxSize%4 != 0 {
		return "", false
	}
	limit := len(head)
	if uint64(boxSize) < uint64(limit) {
		limit = int(boxSize)
	}
	major := string(head[8:12])
	// 明确拒绝主品牌为纯音频或静态/动态图片的 ISO BMFF 容器（如 FFmpeg 生成的 M4A 常携带 isom/iso2 兼容品牌）。
	switch major {
	case "M4A ", "M4B ", "M4P ", "avif", "avis", "heic", "heix", "hevc", "mif1", "msf1", "jp2 ", "jpx ":
		return "", false
	case "qt  ":
		return "video/quicktime", true
	}
	isMP4Brand := func(brand string) bool {
		switch brand {
		case "mp41", "mp42", "isom", "iso2", "iso5", "iso6", "avc1", "M4V ", "dash":
			return true
		default:
			return false
		}
	}
	if isMP4Brand(major) {
		return "video/mp4", true
	}
	for offset := 16; offset+4 <= limit; offset += 4 {
		brand := string(head[offset : offset+4])
		if isMP4Brand(brand) {
			return "video/mp4", true
		}
		if brand == "qt  " {
			return "video/quicktime", true
		}
	}
	return "", false
}

// MediaStream 描述开发模式下从 R2 流式读取的媒体响应，兼容整包 200 与范围传输 206 / 416。
type MediaStream struct {
	Body          io.ReadCloser
	StatusCode    int
	ContentLength int64
	ContentRange  string
}

// OpenMedia 为开发模式下直连 Go 的浏览器流式读取已通过归属检查的附件。
func (s *Store) OpenMedia(ctx context.Context, key string) (io.ReadCloser, error) {
	client, bucket, err := s.client()
	if err != nil {
		return nil, err
	}
	obj, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	return obj.Body, nil
}

// OpenMediaRange 为开发模式下直连 Go 的浏览器流式读取视频对象，透传单个字节范围请求以支持进度拖动与 Safari 探测。
func (s *Store) OpenMediaRange(ctx context.Context, key, rangeHeader string) (MediaStream, error) {
	client, bucket, err := s.client()
	if err != nil {
		return MediaStream{}, err
	}
	input := &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	trimmedRange := strings.TrimSpace(rangeHeader)
	if strings.HasPrefix(trimmedRange, "bytes=") && !strings.Contains(trimmedRange, ",") {
		input.Range = aws.String(trimmedRange)
	}
	obj, err := client.GetObject(ctx, input)
	if err != nil {
		var noSuchKey *s3types.NoSuchKey
		var notFound *s3types.NotFound
		if errors.As(err, &noSuchKey) || errors.As(err, &notFound) {
			return MediaStream{}, ErrObjectNotFound
		}
		var respErr *smithyhttp.ResponseError
		if input.Range != nil && errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusRequestedRangeNotSatisfiable {
			head, headErr := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
			if headErr != nil {
				var headNoSuchKey *s3types.NoSuchKey
				var headNotFound *s3types.NotFound
				if errors.As(headErr, &headNoSuchKey) || errors.As(headErr, &headNotFound) {
					return MediaStream{}, ErrObjectNotFound
				}
				return MediaStream{}, headErr
			}
			contentRange := ""
			if head.ContentLength != nil {
				contentRange = fmt.Sprintf("bytes */%d", *head.ContentLength)
			}
			return MediaStream{StatusCode: http.StatusRequestedRangeNotSatisfiable, ContentRange: contentRange}, nil
		}
		return MediaStream{}, err
	}
	status := http.StatusOK
	contentRange := aws.ToString(obj.ContentRange)
	if contentRange != "" {
		status = http.StatusPartialContent
	}
	return MediaStream{
		Body:          obj.Body,
		StatusCode:    status,
		ContentLength: aws.ToInt64(obj.ContentLength),
		ContentRange:  contentRange,
	}, nil
}
