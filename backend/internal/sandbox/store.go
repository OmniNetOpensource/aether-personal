// 本文件按用户恢复、启动或创建 FC 实例，并把实例挂到已有长期工作区；跨实例经 Redis 锁串行化创建，防止重复建机。

package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	ensureLockTTL                = 3 * time.Minute
	ensureLockRetryInterval      = 500 * time.Millisecond
	desktopStreamMetadataVersion = "h264v2"
)

// Store 共享无状态依赖；跨后端容器使用 Redis 互斥锁保护实例创建、运行活跃态和桌面接管状态。
type Store struct {
	queries         *database.Queries
	redisClient     *redis.Client
	services        *services.Store
	storage         *storage.Store
	config          Config
	onDesktopChange func(context.Context, uuid.UUID)
}

// New 组装沙箱存储依赖；onDesktopChange 在云电脑状态变更时通知聊天实时推送通道。
func New(pool *pgxpool.Pool, redisClient *redis.Client, serviceStore *services.Store, objectStore *storage.Store, config Config, onDesktopChange func(context.Context, uuid.UUID)) *Store {
	return &Store{
		queries:         database.New(pool),
		redisClient:     redisClient,
		services:        serviceStore,
		storage:         objectStore,
		config:          config,
		onDesktopChange: onDesktopChange,
	}
}

// ensureLockKey 生成单用户沙箱启动互斥锁的 Redis 键名。
func ensureLockKey(userID uuid.UUID) string {
	return "sandbox:ensure:" + userID.String()
}

// acquireEnsureLock 串行化同一用户的实例恢复与创建，避免多个 Agent 工具并发创建两台云电脑。
func (s *Store) acquireEnsureLock(ctx context.Context, userID uuid.UUID) (func(), error) {
	key := ensureLockKey(userID)
	holder := rand.Text()
	for {
		acquired, err := s.redisClient.SetNX(ctx, key, holder, ensureLockTTL).Result()
		if err != nil {
			return nil, fmt.Errorf("acquire sandbox startup lock: %w", err)
		}
		if acquired {
			return func() {
				releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				_ = s.redisClient.Eval(releaseCtx, releaseRedisLockLua, []string{key}, holder).Err()
			}, nil
		}
		timer := time.NewTimer(ensureLockRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// ensure 先恢复现有实例，再启动挂载后的用户进程；启动失败也保留映射，下一次调用继续同一个实例。
func (s *Store) ensure(ctx context.Context, userID uuid.UUID) (*e2b.Sandbox, string, error) {
	if err := s.config.Validate(); err != nil {
		return nil, "", err
	}
	releaseLock, err := s.acquireEnsureLock(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	defer releaseLock()
	workspace, err := s.queries.GetSandboxWorkspace(ctx, userID)
	provisioned := false
	if errors.Is(err, pgx.ErrNoRows) {
		if !s.config.ProvisionEnabled() {
			return nil, "", errors.New("sandbox workspace is not configured")
		}
		workspace, err = s.provisionWorkspace(ctx, userID)
		if err != nil {
			return nil, "", err
		}
		provisioned = true
	} else if err != nil {
		return nil, "", err
	}
	if err := ValidateBinding(s.config.Region, workspace.ServerAddr, workspace.RoleArn); err != nil {
		return nil, "", err
	}
	client, err := s.client(ctx)
	if err != nil {
		return nil, "", err
	}
	// 工具可能持续四分钟，执行期间不能按空闲策略销毁；回执处理结束后再设置空闲时长。
	seconds := int(max(s.config.Timeout, 5*time.Minute).Seconds())
	var instance *e2b.Sandbox
	var token string
	if workspace.SandboxID != nil {
		instance, err = client.ConnectSandbox(ctx, *workspace.SandboxID, seconds)
		// ConnectSandbox 把控制面 404 返回为 NotFoundError；这里只将实例不存在视为重建条件。
		var missing *e2b.NotFoundError
		if err != nil && !errors.As(err, &missing) {
			return nil, "", err
		}
		if err == nil {
			token, err = s.services.DecryptSecret("sandbox:"+userID.String(), workspace.TokenCiphertext)
			if err != nil {
				return nil, "", err
			}
		}
	}
	// 计算实例可以丢弃，AP 与角色绑定保持不变；新实例仍使用 UID 1000 读写同一个挂载。
	created := instance == nil
	if created {
		token = rand.Text()
		storage, err := json.Marshal(map[string]any{"userID": 1000, "groupID": 1000, "mountPoints": []map[string]string{{"serverAddr": workspace.ServerAddr, "mountDir": "/mnt/workspace"}}})
		if err != nil {
			return nil, "", err
		}
		network, err := json.Marshal(map[string]any{"vpcId": s.config.VPCID, "securityGroupId": s.config.SecurityGroupID, "vSwitchIds": s.config.VSwitchIDs})
		if err != nil {
			return nil, "", err
		}
		public := false
		// 首次自动开通后，新建的 RAM 角色与挂载策略在云端存在数秒最终一致性传播窗口，遇到错误短退避重试。
		retryDelays := []time.Duration{0}
		if provisioned {
			retryDelays = []time.Duration{0, 2 * time.Second, 3 * time.Second, 5 * time.Second}
		}
		for _, delay := range retryDelays {
			if delay > 0 {
				if waitErr := sleepWithContext(ctx, delay); waitErr != nil {
					return nil, "", waitErr
				}
			}
			instance, err = client.CreateSandbox(ctx, e2b.WithTemplate(s.config.Template), e2b.WithTimeout(seconds), e2b.WithSecure(true),
				e2b.WithLifecycle(e2b.SandboxLifecycle{OnTimeout: "kill", AutoResume: false}),
				e2b.WithNetwork(e2b.SandboxNetworkOpts{AllowPublicTraffic: &public}),
				e2b.WithMetadata(map[string]string{"aether.user_id": userID.String(), "aether.desktop_stream": desktopStreamMetadataVersion, "fc.sandbox.storage.agenticfs": string(storage), "fc.sandbox.network.vpc": string(network), "fc.sandbox.auth.role": workspace.RoleArn}))
			if err == nil {
				break
			}
		}
		if err != nil {
			return nil, "", err
		}
	}
	// 令牌只由正常的创建／连接路径更新；监控端读取密文，不调用会恢复实例的 ConnectSandbox。
	id := instance.SandboxID()
	if err := s.queries.SaveSandboxInstance(ctx, database.SaveSandboxInstanceParams{
		UserID: userID, SandboxID: &id, TokenCiphertext: s.services.EncryptSecret("sandbox:"+userID.String(), token),
		TrafficTokenCiphertext: s.services.EncryptSecret("sandbox-traffic:"+userID.String(), instance.TrafficAccessToken()),
	}); err != nil {
		if !created {
			return nil, "", err
		}
		// 尚未登记的实例不能被下一次调用找到，保存失败时立即释放，清理错误一并向上传递。
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, killErr := client.KillSandbox(cleanup, id)
		return nil, "", errors.Join(err, killErr)
	}
	result, err := instance.Commands.Run(ctx, "/opt/aether/start.sh", e2b.WithCommandUser("user"),
		e2b.WithCommandCwd("/mnt/workspace"), e2b.WithCommandEnv("AIO_API_KEY", token),
		e2b.WithCommandTimeout(75*time.Second), e2b.WithCommandRequestTimeout(80*time.Second))
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) {
			return nil, "", fmt.Errorf("start workspace services: %s", formatCommandExit(exitErr.Result))
		}
		return nil, "", fmt.Errorf("start workspace services: %w", err)
	}
	if result.ExitCode != 0 {
		return nil, "", fmt.Errorf("start workspace services: %s", formatCommandExit(result))
	}
	if err := s.markDesktopActive(ctx, userID, id, time.Duration(seconds)*time.Second); err != nil {
		return nil, "", err
	}
	return instance, token, nil
}

// formatCommandExit 整理沙箱启动命令非零退出时的诊断信息，优先保留 stderr、stdout 与 SDK 错误文本的尾部片段。
func formatCommandExit(result e2b.CommandResult) string {
	const maxDetailRunes = 2000
	tail := func(value string) string {
		runes := []rune(strings.TrimSpace(value))
		if len(runes) > maxDetailRunes {
			return "..." + string(runes[len(runes)-maxDetailRunes:])
		}
		return string(runes)
	}
	parts := []string{fmt.Sprintf("exited with code %d", result.ExitCode)}
	if text := tail(result.Error); text != "" {
		parts = append(parts, "error: "+text)
	}
	if text := tail(result.Stderr); text != "" {
		parts = append(parts, "stderr: "+text)
	}
	if text := tail(result.Stdout); text != "" {
		parts = append(parts, "stdout: "+text)
	}
	return strings.Join(parts, "; ")
}

// resetIdleTimeout 将实例交回配置的空闲超时策略并同步更新 Redis 活跃键 TTL，供所有 Agent 沙箱工具收尾共用。
func (s *Store) resetIdleTimeout(ctx context.Context, userID uuid.UUID, instance *e2b.Sandbox) error {
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer stop()
	if err := instance.SetTimeout(cleanup, int(s.config.Timeout.Seconds())); err != nil {
		return err
	}
	return s.markDesktopActive(cleanup, userID, instance.SandboxID(), s.config.Timeout)
}

// Launch 在 Agent 需要操作个人电脑时校验桌面接管状态并启动工作区实例，完成后归还配置的空闲超时策略。
func (s *Store) Launch(ctx context.Context, userID uuid.UUID) (err error) {
	if err := s.requireNotControlled(ctx, userID); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, _, err := s.ensure(ctx, userID)
	if err != nil {
		return err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after launch: %w", timeoutErr))
		}
	}()
	return nil
}

// KeepAlive 在用户接管桌面期间刷新 FC 实例与 Redis 活跃键的空闲超时，防止操作途中被自动销毁；仅控制连接调用。
func (s *Store) KeepAlive(ctx context.Context, userID uuid.UUID, sandboxID string) error {
	if err := s.config.Validate(); err != nil {
		return err
	}
	client, err := s.client(ctx)
	if err != nil {
		return err
	}
	if err := client.SetSandboxTimeout(ctx, sandboxID, int(s.config.Timeout.Seconds())); err != nil {
		return err
	}
	return s.markDesktopActive(ctx, userID, sandboxID, s.config.Timeout)
}

// KeepAliveInterval 返回控制连接刷新实例超时的周期，确保始终显著短于配置的空闲超时时间。
func (s *Store) KeepAliveInterval() time.Duration {
	half := s.config.Timeout / 2
	if half < 30*time.Second {
		return 30 * time.Second
	}
	if half > 2*time.Minute {
		return 2 * time.Minute
	}
	return half
}

// client 为工具执行和桌面监控创建同地域客户端；凭证由启动环境变量注入。
func (s *Store) client(ctx context.Context) (*e2b.Client, error) {
	settings, err := s.services.Load(services.AliyunFC)
	if err != nil {
		return nil, err
	}
	// 旧数据面调试地址不能悄悄改变生产访问目标。
	if os.Getenv("E2B_SANDBOX_URL") != "" {
		return nil, errors.New("remove E2B_SANDBOX_URL; sandbox endpoints are assigned by FC")
	}
	domain := s.config.Region + ".e2b.fc.aliyuncs.com"
	return e2b.NewClient(e2b.WithAPIKey(settings.APIKey), e2b.WithValidateAPIKey(true), e2b.WithDomain(domain),
		e2b.WithAPIURL("https://api."+domain), e2b.WithDebug(false), e2b.WithAccessToken(""),
		e2b.WithRequestTimeout(90*time.Second), e2b.WithHTTPClient(&http.Client{Timeout: 90 * time.Second}))
}
