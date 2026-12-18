// 本文件封装聊天视觉图片的 R2 预签名直传、服务端写入、魔数与 Range 探查，以及模型请求前的并发展开与进程内 LRU 缓存。

package storage

import (
	"bytes"
	"container/list"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

const (
	// MaxImageBytes 是单张内联图片的字节上限（20 MiB）；单条消息全部附件合计上限由 MaxFileBytes 控制。
	MaxImageBytes = 20 << 20
	// imageCacheMaxBytes 是单实例已编码视觉图片的进程内 LRU 缓存总上限（64 MiB）。
	imageCacheMaxBytes = 64 << 20
	// imageCacheMaxEntryBytes 是单条已编码图片进入缓存的字节上限（16 MiB），避免超大单图驱逐全部热点图片。
	imageCacheMaxEntryBytes = 16 << 20
)

// imageCacheEntry 保存单条不可变 oss:// 引用及其 base64 data URL 编码结果，作为 LRU 双向链表节点的值。
type imageCacheEntry struct {
	ref     string
	dataURL string
	size    int64
}

// imageCache 是按编码后字节数限容的进程内并发安全 LRU 缓存；R2 图片以随机对象名且禁止覆盖写入，内容不可变，无需失效逻辑。
type imageCache struct {
	mu            sync.Mutex
	maxBytes      int64
	maxEntryBytes int64
	usedBytes     int64
	order         *list.List
	entries       map[string]*list.Element
}

// newImageCache 创建按总字节数与单条字节上限限容的图片内存 LRU 缓存。
func newImageCache(maxBytes, maxEntryBytes int64) *imageCache {
	return &imageCache{
		maxBytes:      maxBytes,
		maxEntryBytes: maxEntryBytes,
		order:         list.New(),
		entries:       make(map[string]*list.Element),
	}
}

// get 按 oss:// 引用查找已编码的 data URL，命中时将节点移至队头标记为最近使用。
func (c *imageCache) get(ref string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[ref]
	if !ok {
		return "", false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(imageCacheEntry).dataURL, true
}

// put 写入一条已编码图片并在超出总字节上限时从队尾淘汰最久未用条目；单条超过单张上限时直接跳过。
func (c *imageCache) put(ref, dataURL string) {
	size := int64(len(dataURL))
	if size > c.maxEntryBytes || size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[ref]; ok {
		c.order.MoveToFront(elem)
		return
	}
	elem := c.order.PushFront(imageCacheEntry{ref: ref, dataURL: dataURL, size: size})
	c.entries[ref] = elem
	c.usedBytes += size
	for c.usedBytes > c.maxBytes {
		oldest := c.order.Back()
		entry := oldest.Value.(imageCacheEntry)
		c.order.Remove(oldest)
		delete(c.entries, entry.ref)
		c.usedBytes -= entry.size
	}
}

// Image 的 StorageURL 是持久引用，URL 只用于界面预览，不写入数据库。
type Image struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	StorageURL string `json:"storage_url"`
	Size       int    `json:"size"`
	MIMEType   string `json:"mime_type"`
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

// PresignImageUpload 为已登录用户签发视觉图片直传 R2 的预签名 PUT 地址。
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

// ValidateBytes 在图片上传和 R2 读取这两个外部边界核对真实字节，不信任浏览器的 MIME 声明。
func ValidateBytes(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxImageBytes {
		return "", fmt.Errorf("%w: 图片必须非空且不超过 20 MB", ErrInvalidImage)
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime, nil
	}
	return "", ErrInvalidImage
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
	return image, nil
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

// ResolveMessages 在渠道适配之前将消息中的 oss:// 引用替换为 base64 data URL：优先命中进程内 LRU 缓存，未命中项再去重并发回源 R2。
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

	// 优先命中进程内 LRU 缓存，只把未命中的唯一引用并发回源 R2，网络 IO 全程不持锁。
	encoded := make(map[string]string, len(refs))
	var missing []string
	for _, ref := range refs {
		if dataURL, ok := s.imageCache.get(ref); ok {
			encoded[ref] = dataURL
			continue
		}
		missing = append(missing, ref)
	}
	if len(missing) > 0 {
		// 按未命中引用并行从 R2 读取并编码，写入按索引隔离的结果切片以避免共享写入竞争。
		encodedMissing := make([]string, len(missing))
		group, loadCtx := errgroup.WithContext(ctx)
		group.SetLimit(8)
		for index, ref := range missing {
			group.Go(func() error {
				data, mime, err := s.loadImageBytes(loadCtx, ref)
				if err != nil {
					return err
				}
				encodedMissing[index] = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
		for index, ref := range missing {
			encoded[ref] = encodedMissing[index]
			s.imageCache.put(ref, encodedMissing[index])
		}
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
		var noSuchKey *s3types.NoSuchKey
		if errors.As(err, &noSuchKey) {
			return 0, "", ErrObjectNotFound
		}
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
		return 0, "", fmt.Errorf("%w: 图片必须非空且不超过 20 MB", ErrInvalidImage)
	}
	mime, err := ValidateBytes(header)
	if err != nil {
		return 0, "", err
	}
	return int(total), mime, nil
}
