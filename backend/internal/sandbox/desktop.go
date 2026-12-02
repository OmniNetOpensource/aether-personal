// 本文件读取 FC 的真实状态、打开已有桌面流并维护跨实例的桌面接管控制锁；只读观察路径不创建、恢复或续期实例。

package sandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const desktopControlTTL = 30 * time.Second

// ErrDesktopControlled 在用户主动接管桌面期间返回给 Agent，阻止模型同时操作电脑与用户争抢键鼠或工作区。
var ErrDesktopControlled = errors.New("the user currently has control of the desktop; pause computer actions and wait until the user releases control or tells you to continue")

// renewRedisLockLua 仅在值仍与本连接令牌一致时续期，避免覆盖新接管窗口的锁。
const renewRedisLockLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0
`

// releaseRedisLockLua 仅在值仍与本连接令牌一致时删锁，避免误删后来者的锁。
const releaseRedisLockLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// desktopControlKey 生成单用户桌面接管锁的 Redis 键名。
func desktopControlKey(userID uuid.UUID) string {
	return "sandbox:desktop:control:" + userID.String()
}

// AcquireDesktopControl 声明当前连接接管用户桌面；同一用户的新控制连接直接抢占旧锁，避免孤儿半开连接卡死 30 秒。
func (s *Store) AcquireDesktopControl(ctx context.Context, userID uuid.UUID) (string, error) {
	holder := rand.Text()
	if err := s.redisClient.Set(ctx, desktopControlKey(userID), holder, desktopControlTTL).Err(); err != nil {
		return "", fmt.Errorf("acquire desktop control lock: %w", err)
	}
	return holder, nil
}

// RenewDesktopControl 续期当前连接的接管锁；返回 false 说明已被同一用户的其他窗口接管或锁已过期。
func (s *Store) RenewDesktopControl(ctx context.Context, userID uuid.UUID, holder string) (bool, error) {
	renewed, err := s.redisClient.Eval(ctx, renewRedisLockLua, []string{desktopControlKey(userID)}, holder, desktopControlTTL.Milliseconds()).Int64()
	if err != nil {
		return false, fmt.Errorf("renew desktop control lock: %w", err)
	}
	return renewed == 1, nil
}

// ReleaseDesktopControl 在控制连接结束时安全释放当前连接持有的接管锁。
func (s *Store) ReleaseDesktopControl(ctx context.Context, userID uuid.UUID, holder string) error {
	return s.redisClient.Eval(ctx, releaseRedisLockLua, []string{desktopControlKey(userID)}, holder).Err()
}

// IsDesktopControlled 判断当前用户是否正在人工接管电脑桌面。
func (s *Store) IsDesktopControlled(ctx context.Context, userID uuid.UUID) (bool, error) {
	count, err := s.redisClient.Exists(ctx, desktopControlKey(userID)).Result()
	if err != nil {
		return false, fmt.Errorf("check desktop control lock: %w", err)
	}
	return count > 0, nil
}

// requireNotControlled 在 Agent 执行任何沙箱电脑工具前检查接管锁，避免在用户操作期间唤醒或抢占桌面。
func (s *Store) requireNotControlled(ctx context.Context, userID uuid.UUID) error {
	controlled, err := s.IsDesktopControlled(ctx, userID)
	if err != nil {
		return err
	}
	if controlled {
		return ErrDesktopControlled
	}
	return nil
}

// Desktop 只公开观察到的状态和实例标识；流地址与解密后的凭证仅留在后端。
type Desktop struct {
	State        string
	ID           string
	streamURL    string
	trafficToken string
}

// Available 判断当前部署是否已配置沙箱基础设施且该用户已绑定工作区，供聊天首屏决定是否展示“查看电脑”入口。
func (s *Store) Available(ctx context.Context, userID uuid.UUID) (bool, error) {
	if s.config.Validate() != nil {
		return false, nil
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

// Desktop 查询已有绑定和控制面；缺少流能力的旧实例等待维护者更新，不自动替换用户电脑。
func (s *Store) Desktop(ctx context.Context, userID uuid.UUID) (Desktop, error) {
	workspace, err := s.queries.GetSandboxWorkspace(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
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
	// vnc1 由关闭流量自动唤醒的新实例写入；旧实例只能由维护者显式迁移。
	if info.Metadata["aether.desktop_stream"] != "vnc1" || len(workspace.TrafficTokenCiphertext) == 0 {
		desktop.State = "needs_update"
		return desktop, nil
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

// Open 只建立受 FC 流量鉴权保护的 WebSocket；VNC 端口与令牌不交给浏览器。
func (d Desktop) Open(ctx context.Context) (net.Conn, error) {
	dialContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	connection, response, err := websocket.Dial(dialContext, d.streamURL, &websocket.DialOptions{
		HTTPClient:   &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		HTTPHeader:   http.Header{"E2b-Traffic-Access-Token": {d.trafficToken}},
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		if response != nil && response.Body != nil {
			err = errors.Join(err, response.Body.Close())
		}
		return nil, err
	}
	stream := websocket.NetConn(ctx, connection, websocket.MessageBinary)
	connection.SetReadLimit(16 << 20)
	return stream, nil
}
