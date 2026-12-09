// 本文件读取 FC 的真实状态、打开已有只读桌面流，并维护跨实例的桌面活跃状态；观察路径不创建、恢复或续期实例。

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// releaseRedisLockLua 仅在值仍与本方令牌/实例 ID 一致时删键，避免误删后来者的锁或新实例活跃标记。
const releaseRedisLockLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// desktopActiveKey 生成单用户云电脑运行中状态的 Redis 键名，TTL 与 FC 空闲超时对齐。
func desktopActiveKey(userID uuid.UUID) string {
	return "sandbox:desktop:active:" + userID.String()
}

// markDesktopActive 标记云电脑处于可连接运行态并刷新 TTL；仅在从非活跃变为活跃或实例 ID 变更时广播通知前端。
func (s *Store) markDesktopActive(ctx context.Context, userID uuid.UUID, sandboxID string, ttl time.Duration) error {
	previous, err := s.redisClient.SetArgs(ctx, desktopActiveKey(userID), sandboxID, redis.SetArgs{TTL: ttl, Get: true}).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("mark desktop active: %w", err)
	}
	if previous != sandboxID && s.onDesktopChange != nil {
		s.onDesktopChange(ctx, userID)
	}
	return nil
}

// MarkDesktopInactive 在桌面流发现云端实例已停止或缺失时清除活跃标记并广播给前端；传入 sandboxID 时按值比对避免误删新实例。
func (s *Store) MarkDesktopInactive(ctx context.Context, userID uuid.UUID, sandboxID string) error {
	key := desktopActiveKey(userID)
	var deleted int64
	var err error
	if sandboxID != "" {
		deleted, err = s.redisClient.Eval(ctx, releaseRedisLockLua, []string{key}, sandboxID).Int64()
	} else {
		deleted, err = s.redisClient.Del(ctx, key).Result()
	}
	if err != nil {
		return fmt.Errorf("mark desktop inactive: %w", err)
	}
	if deleted > 0 && s.onDesktopChange != nil {
		s.onDesktopChange(ctx, userID)
	}
	return nil
}

// IsDesktopRunning 通过 Redis 活跃键判断该用户云电脑当前是否正在运行，供聊天首屏与实时推送驱动抽屉显隐。
func (s *Store) IsDesktopRunning(ctx context.Context, userID uuid.UUID) (bool, error) {
	count, err := s.redisClient.Exists(ctx, desktopActiveKey(userID)).Result()
	if err != nil {
		return false, fmt.Errorf("check desktop active state: %w", err)
	}
	return count > 0, nil
}

// Desktop 只公开观察到的状态和实例标识；流地址与解密后的凭证仅留在后端。
type Desktop struct {
	State        string
	ID           string
	streamURL    string
	aioToken     string
	trafficToken string
}

// Available 判断当前部署是否已配置沙箱基础设施且允许该用户使用（开启自动开通，或用户已有绑定记录），供首屏放行文件上传。
func (s *Store) Available(ctx context.Context, userID uuid.UUID) (bool, error) {
	if s.config.Validate() != nil {
		return false, nil
	}
	if s.config.ProvisionEnabled() {
		return true, nil
	}
	_, err := s.queries.GetSandboxWorkspace(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Desktop 查询已有绑定和控制面，供实时桌面流校验实例状态与解密连接凭证；缺少新流能力的旧实例返回 needs_update。
func (s *Store) Desktop(ctx context.Context, userID uuid.UUID) (Desktop, error) {
	workspace, err := s.queries.GetSandboxWorkspace(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		if s.config.ProvisionEnabled() {
			return Desktop{State: "unallocated"}, nil
		}
		return Desktop{State: "unconfigured"}, nil
	}
	if err != nil {
		return Desktop{}, err
	}
	if workspace.SandboxID == nil {
		return Desktop{State: "unallocated"}, nil
	}
	if err := s.config.Validate(); err != nil {
		return Desktop{}, err
	}
	client, err := s.client(ctx)
	if err != nil {
		return Desktop{}, err
	}
	info, err := client.GetSandboxInfo(ctx, *workspace.SandboxID)
	var missing *e2b.NotFoundError
	if errors.As(err, &missing) {
		return Desktop{State: "missing"}, nil
	}
	if err != nil {
		return Desktop{}, err
	}
	desktop := Desktop{State: string(info.State), ID: info.SandboxID}
	if desktop.State != "running" {
		return desktop, nil
	}
	// h264v2 要求沙箱内桌面流服务开启 Bearer 令牌鉴权；旧实例等待维护者重建模板后生效。
	if info.Metadata["aether.desktop_stream"] != desktopStreamMetadataVersion || len(workspace.TokenCiphertext) == 0 || len(workspace.TrafficTokenCiphertext) == 0 {
		desktop.State = "needs_update"
		return desktop, nil
	}
	desktop.aioToken, err = s.services.DecryptSecret("sandbox:"+userID.String(), workspace.TokenCiphertext)
	if err != nil {
		return Desktop{}, err
	}
	desktop.trafficToken, err = s.services.DecryptSecret("sandbox-traffic:"+userID.String(), workspace.TrafficTokenCiphertext)
	if err != nil {
		return Desktop{}, err
	}
	domain := info.SandboxDomain
	if domain == "" {
		domain = s.config.Region + ".e2b.fc.aliyuncs.com"
	}
	desktop.streamURL = fmt.Sprintf("wss://18092-%s.%s/", desktop.ID, domain)
	return desktop, nil
}

// Open 建立受 FC 流量令牌与实例内 AIO 令牌双重鉴权保护的 WebSocket；凭证仅留在后端。
func (d Desktop) Open(ctx context.Context) (*websocket.Conn, error) {
	dialContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	connection, response, err := websocket.Dial(dialContext, d.streamURL, &websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		HTTPHeader: http.Header{
			"Authorization":            {"Bearer " + d.aioToken},
			"E2b-Traffic-Access-Token": {d.trafficToken},
		},
	})
	if err != nil {
		if response != nil && response.Body != nil {
			err = errors.Join(err, response.Body.Close())
		}
		return nil, err
	}
	connection.SetReadLimit(16 << 20)
	return connection, nil
}
