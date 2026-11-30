// 本文件管理跨实例共享的 Redis 图片缓存：直接以 oss:// 引用为键保存原始字节，按绝对 TTL 过期、按最近访问时间淘汰，并在上下文压缩后主动清理已摘要图片的缓存。

package images

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// 缓存淘汰索引统一放入同一哈希标签槽，与唤醒队列和用户租约完全隔离，避免全局内存淘汰误删协调信号。
const (
	imageCacheLRUKey   = "{image:cache}:lru"
	imageCacheSizesKey = "{image:cache}:sizes"
	imageCacheBytesKey = "{image:cache}:bytes"
)

// trackCachedImageLua 在同一哈希槽内原子登记新缓存图片的大小与访问时间，并在超出容量上限时弹出最久未访问的 oss:// 键。
const trackCachedImageLua = `
local oldSize = tonumber(redis.call("HGET", KEYS[2], ARGV[1]) or "0")
local newSize = tonumber(ARGV[2])
local maxBytes = tonumber(ARGV[3])
local nowMilli = tonumber(ARGV[4])

local totalBytes = tonumber(redis.call("GET", KEYS[3]) or "0")
if oldSize > 0 then
	redis.call("HDEL", KEYS[2], ARGV[1])
	redis.call("ZREM", KEYS[1], ARGV[1])
	totalBytes = totalBytes - oldSize
end

local evicted = {}
while totalBytes + newSize > maxBytes do
	local popped = redis.call("ZPOPMIN", KEYS[1], 1)
	if #popped == 0 then
		break
	end
	local victim = popped[1]
	local victimSize = tonumber(redis.call("HGET", KEYS[2], victim) or "0")
	redis.call("HDEL", KEYS[2], victim)
	totalBytes = totalBytes - victimSize
	evicted[#evicted + 1] = victim
end

redis.call("HSET", KEYS[2], ARGV[1], newSize)
redis.call("ZADD", KEYS[1], nowMilli, ARGV[1])
redis.call("SET", KEYS[3], totalBytes + newSize)
return evicted
`

// evictCachedImagesLua 在同一哈希槽内原子移除指定 oss:// 键的淘汰索引并扣减已占用字节数，保持容量统计准确。
const evictCachedImagesLua = `
local totalBytes = tonumber(redis.call("GET", KEYS[3]) or "0")
for i = 1, #ARGV do
	local key = ARGV[i]
	local oldSize = tonumber(redis.call("HGET", KEYS[2], key) or "0")
	if oldSize > 0 then
		redis.call("HDEL", KEYS[2], key)
		redis.call("ZREM", KEYS[1], key)
		totalBytes = totalBytes - oldSize
	end
end
if totalBytes < 0 then
	totalBytes = 0
end
redis.call("SET", KEYS[3], totalBytes)
return totalBytes
`

// NewStore 创建共享 Redis 图片缓存的图片与文件存储：启动时按部署环境变量构造单一 R2 客户端，键到期由 Redis 自动释放。
func NewStore(r2 R2Config, redisClient *redis.Client, maxBytes int64, ttl time.Duration) *Store {
	return &Store{
		r2Client:      newR2Client(r2),
		r2Bucket:      r2.Bucket,
		redisClient:   redisClient,
		cacheMaxBytes: maxBytes,
		cacheTTL:      ttl,
	}
}

// readCachedImage 直接以 oss:// 引用从 Redis 读取原始图片字节；仅将键不存在或已到期视为未命中，读取不延长绝对 TTL。
func (s *Store) readCachedImage(ctx context.Context, reference string) ([]byte, error) {
	data, err := s.redisClient.Get(ctx, reference).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read cached image %s: %w", reference, err)
	}
	// 仅在淘汰索引仍记录该引用时更新最近访问时间，避免刚被并发淘汰的键重新写回有序集合。
	if err := s.redisClient.ZAddXX(ctx, imageCacheLRUKey, redis.Z{
		Score:  float64(time.Now().UnixMilli()),
		Member: reference,
	}).Err(); err != nil {
		return nil, fmt.Errorf("touch cached image %s: %w", reference, err)
	}
	return data, nil
}

// writeCachedImage 以 oss:// 引用将原始图片字节写入 Redis：NX 保留并发未命中时先发布的副本与原有效期，超限时按 LRU 淘汰旧图片。
func (s *Store) writeCachedImage(ctx context.Context, reference string, data []byte) error {
	inserted, err := s.redisClient.SetNX(ctx, reference, data, s.cacheTTL).Result()
	if err != nil {
		return fmt.Errorf("write cached image %s: %w", reference, err)
	}
	if !inserted {
		return nil
	}
	evicted, err := s.redisClient.Eval(
		ctx,
		trackCachedImageLua,
		[]string{imageCacheLRUKey, imageCacheSizesKey, imageCacheBytesKey},
		reference,
		len(data),
		s.cacheMaxBytes,
		time.Now().UnixMilli(),
	).StringSlice()
	if err != nil {
		return fmt.Errorf("track cached image %s: %w", reference, err)
	}
	if len(evicted) > 0 {
		if err := s.redisClient.Del(ctx, evicted...).Err(); err != nil {
			return fmt.Errorf("evict cached images: %w", err)
		}
	}
	return nil
}

// ExtractImageReferences 从一批模型消息中提取去重后的 oss:// 图片引用，保持首次出现顺序，供上下文压缩后按消息范围精准清理缓存。
func ExtractImageReferences(messages []json.RawMessage) []string {
	var refs []string
	seen := map[string]struct{}{}
	for _, raw := range messages {
		if !bytes.Contains(raw, []byte("oss://")) {
			continue
		}
		var message map[string]json.RawMessage
		if json.Unmarshal(raw, &message) != nil {
			continue
		}
		var blocks []map[string]json.RawMessage
		if json.Unmarshal(message["content"], &blocks) != nil {
			continue
		}
		for _, block := range blocks {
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
			if _, exists := seen[image.URL]; exists {
				continue
			}
			seen[image.URL] = struct{}{}
			refs = append(refs, image.URL)
		}
	}
	return refs
}

// EvictMessages 清除指定一批消息引用的 Redis 图片缓存并同步扣减索引容量，不影响其他用户或尚未压缩的尾部消息。
func (s *Store) EvictMessages(ctx context.Context, messages []json.RawMessage) error {
	refs := ExtractImageReferences(messages)
	if len(refs) == 0 {
		return nil
	}
	args := make([]any, len(refs))
	for index, ref := range refs {
		args[index] = ref
	}
	if err := s.redisClient.Eval(
		ctx,
		evictCachedImagesLua,
		[]string{imageCacheLRUKey, imageCacheSizesKey, imageCacheBytesKey},
		args...,
	).Err(); err != nil {
		return fmt.Errorf("untrack compacted images: %w", err)
	}
	if err := s.redisClient.Del(ctx, refs...).Err(); err != nil {
		return fmt.Errorf("delete compacted images: %w", err)
	}
	return nil
}
