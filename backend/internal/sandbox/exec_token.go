// 本文件管理沙箱单次 Bash 调用的短期执行令牌：将明文令牌的 SHA-256 哈希与权限范围存于 Redis，支持跨实例核验并在命令结束时立即撤销。

package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	// ScopeAmap 仅授权访问高德地图透明转发接口，与未来的通用 aether 业务令牌严格隔离。
	ScopeAmap = "amap"

	execTokenKeyPrefix     = "exec_token:"
	execTokenRevokeTimeout = 5 * time.Second
)

// 短期执行令牌校验错误，用于区分凭证无效/过期与权限范围不匹配。
var (
	ErrExecTokenInvalid   = errors.New("invalid or expired execution token")
	ErrExecTokenForbidden = errors.New("execution token scope mismatch")
)

// ExecGrant 记录单张短期执行令牌的权限范围、归属用户与关联工具调用标识。
type ExecGrant struct {
	Scope  string    `json:"scope"`
	UserID uuid.UUID `json:"user_id"`
	CallID string    `json:"call_id"`
}

// ExecTokenStore 通过共享 Redis 在多后端实例间签发、核验并撤销沙箱短期执行令牌。
type ExecTokenStore struct {
	redisClient *redis.Client
}

// NewExecTokenStore 创建基于共享 Redis 的短期执行令牌存储。
func NewExecTokenStore(redisClient *redis.Client) *ExecTokenStore {
	return &ExecTokenStore{redisClient: redisClient}
}

// execTokenKey 对明文令牌计算 SHA-256 十六进制指纹并拼接命名空间前缀，确保 Redis 不保存明文令牌。
func execTokenKey(rawToken string) string {
	digest := sha256.Sum256([]byte(rawToken))
	return execTokenKeyPrefix + hex.EncodeToString(digest[:])
}

// Issue 为单次 Bash 调用签发带 TTL 的随机令牌，并返回命令结束时调用的即时撤销函数。
func (s *ExecTokenStore) Issue(ctx context.Context, grant ExecGrant, ttl time.Duration) (string, func(), error) {
	if grant.Scope == "" || grant.UserID == uuid.Nil || ttl <= 0 {
		return "", nil, errors.New("invalid execution token grant or ttl")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("generate execution token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	payload, err := json.Marshal(grant)
	if err != nil {
		return "", nil, fmt.Errorf("marshal execution grant: %w", err)
	}

	key := execTokenKey(token)
	if err := s.redisClient.Set(ctx, key, payload, ttl).Err(); err != nil {
		return "", nil, fmt.Errorf("store execution token: %w", err)
	}

	// revoke 脱离外层取消上下文，防止命令超时或中断时漏删 Redis 键；偶发删除失败仍有 TTL 兜底过期。
	revoke := func() {
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execTokenRevokeTimeout)
		defer cancel()
		if err := s.redisClient.Del(revokeCtx, key).Err(); err != nil {
			slog.Warn("revoke execution token failed", "scope", grant.Scope, "user_id", grant.UserID, "error", err)
		}
	}
	return token, revoke, nil
}

// Verify 校验明文令牌是否有效且具备指定权限范围；Redis 故障直接向上抛错而不降级放行。
func (s *ExecTokenStore) Verify(ctx context.Context, rawToken, requiredScope string) (ExecGrant, error) {
	if rawToken == "" {
		return ExecGrant{}, ErrExecTokenInvalid
	}
	payload, err := s.redisClient.Get(ctx, execTokenKey(rawToken)).Bytes()
	if errors.Is(err, redis.Nil) {
		return ExecGrant{}, ErrExecTokenInvalid
	}
	if err != nil {
		return ExecGrant{}, fmt.Errorf("load execution token: %w", err)
	}

	var grant ExecGrant
	if err := json.Unmarshal(payload, &grant); err != nil {
		return ExecGrant{}, fmt.Errorf("decode execution grant: %w", err)
	}
	if grant.Scope != requiredScope {
		return ExecGrant{}, ErrExecTokenForbidden
	}
	return grant, nil
}
