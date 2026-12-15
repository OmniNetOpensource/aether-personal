// 本文件按用户恢复、启动或创建 FC 实例，并分别拉起无头沙箱（aiod）或持久化 Chrome 浏览器进程组；跨实例经 Redis 锁串行化创建，防止重复建机。

package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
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
	ensureLockTTL              = 4 * time.Minute
	ensureLockRetryInterval    = 500 * time.Millisecond
	sandboxStartCommandTimeout = 45 * time.Second
	sandboxStartRequestTimeout = 50 * time.Second
	browserStartCommandTimeout = 55 * time.Second
	browserStartRequestTimeout = 60 * time.Second
	workspaceProbeTimeout      = 15 * time.Second
	workspaceProbeReqTimeout   = 20 * time.Second
	evictSandboxKillTimeout    = 15 * time.Second
)

// releaseRedisLockLua 仅在值仍与本方持锁令牌一致时删键，避免误删后来者的锁。
const releaseRedisLockLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// Store 共享无状态依赖；跨后端容器使用 Redis 互斥锁保护实例创建与进程组启动，并在单进程内记录用户并发 Bash 计数以避免提前收缩空闲超时。
type Store struct {
	queries        *database.Queries
	redisClient    *redis.Client
	services       *services.Store
	storage        *storage.Store
	execTokens     *ExecTokenStore
	config         Config
	bashInFlightMu sync.Mutex
	bashInFlight   map[uuid.UUID]int
}

// New 组装沙箱存储依赖，供工具执行与首屏可用性判定共用。
func New(pool *pgxpool.Pool, redisClient *redis.Client, serviceStore *services.Store, objectStore *storage.Store, config Config) *Store {
	return &Store{
		queries:      database.New(pool),
		redisClient:  redisClient,
		services:     serviceStore,
		storage:      objectStore,
		execTokens:   NewExecTokenStore(redisClient),
		config:       config,
		bashInFlight: map[uuid.UUID]int{},
	}
}

// enterBashRun 登记用户在飞的一次 RunBash 调用，返回释放函数；返回 true 表示当前是最后一个在飞调用，可以归还沙箱空闲超时。
func (s *Store) enterBashRun(userID uuid.UUID) func() bool {
	s.bashInFlightMu.Lock()
	s.bashInFlight[userID]++
	s.bashInFlightMu.Unlock()
	return func() bool {
		s.bashInFlightMu.Lock()
		defer s.bashInFlightMu.Unlock()
		remaining := s.bashInFlight[userID] - 1
		if remaining <= 0 {
			delete(s.bashInFlight, userID)
			return true
		}
		s.bashInFlight[userID] = remaining
		return false
	}
}

// Available 判断当前部署是否已配置沙箱基础设施且允许该用户使用（开启自动开通，或用户已有绑定记录），供首屏放行非图片文件上传。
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

// ensureLockKey 生成单用户沙箱启动互斥锁的 Redis 键名。
func ensureLockKey(userID uuid.UUID) string {
	return "sandbox:ensure:" + userID.String()
}

// acquireEnsureLock 串行化同一用户的实例恢复、创建与服务启动，避免并发工具调用重复建机或双启浏览器。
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

// ensureSandboxLocked 在调用方已持有 sandbox:ensure:<user_id> 锁的前提下恢复/创建 FC 实例并确保无头沙箱（aiod）就绪。
func (s *Store) ensureSandboxLocked(ctx context.Context, userID uuid.UUID) (*e2b.Sandbox, string, error) {
	return s.ensureInstanceWithReadyLocked(ctx, userID, func(checkCtx context.Context, instance *e2b.Sandbox, aioToken string) error {
		return runStartService(checkCtx, instance, "sandbox", aioToken)
	})
}

// ensureInstanceWithReadyLocked 在已持锁前提下恢复或创建 FC 实例并运行 readyCheck；复用实例失联时淘汰旧机并重建一次。
func (s *Store) ensureInstanceWithReadyLocked(ctx context.Context, userID uuid.UUID, readyCheck func(context.Context, *e2b.Sandbox, string) error) (*e2b.Sandbox, string, error) {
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
	// 工具可能持续四分钟，执行期间不能按空闲策略销毁；调用结束后再交回配置的空闲时长。
	seconds := int(max(s.config.Timeout, 5*time.Minute).Seconds())
	if workspace.SandboxID != nil {
		instance, err := client.ConnectSandbox(ctx, *workspace.SandboxID, seconds)
		// ConnectSandbox 把控制面 404 返回为 NotFoundError；这里只将实例不存在视为重建条件。
		var missing *e2b.NotFoundError
		if err != nil && !errors.As(err, &missing) {
			return nil, "", err
		}
		if err == nil {
			token, err := s.services.DecryptSecret("sandbox:"+userID.String(), workspace.TokenCiphertext)
			if err != nil {
				return nil, "", err
			}
			id := instance.SandboxID()
			if err := s.queries.SaveSandboxInstance(ctx, database.SaveSandboxInstanceParams{
				UserID: userID, SandboxID: &id, TokenCiphertext: s.services.EncryptSecret("sandbox:"+userID.String(), token),
				TrafficTokenCiphertext: s.services.EncryptSecret("sandbox-traffic:"+userID.String(), instance.TrafficAccessToken()),
			}); err != nil {
				return nil, "", err
			}
			if err := readyCheck(ctx, instance, token); err == nil {
				return instance, token, nil
			} else if ctx.Err() != nil || !shouldEvictReusedSandbox(err) {
				return nil, "", err
			} else {
				// 仅在确认实例失联或挂载失效时淘汰旧机；淘汰失败且非 404 时直接报错，严禁双机同时挂载同一工作区。
				slog.Warn("evicting unresponsive reused sandbox", "user_id", userID, "sandbox_id", id, "error", err)
				killCtx, cancel := context.WithTimeout(ctx, evictSandboxKillTimeout)
				_, killErr := client.KillSandbox(killCtx, id)
				cancel()
				if killErr != nil && !isSandboxMissing(killErr) {
					return nil, "", errors.Join(err, fmt.Errorf("kill unresponsive sandbox %s: %w", id, killErr))
				}
			}
		}
	}

	// 计算实例可以丢弃，AP 与角色绑定保持不变；新实例仍使用 UID 1000 读写同一个挂载。
	token := rand.Text()
	storage, err := json.Marshal(map[string]any{"userID": 1000, "groupID": 1000, "mountPoints": []map[string]string{{"serverAddr": workspace.ServerAddr, "mountDir": "/mnt/workspace"}}})
	if err != nil {
		return nil, "", err
	}
	network, err := json.Marshal(map[string]any{"vpcId": s.config.VPCID, "securityGroupId": s.config.SecurityGroupID, "vSwitchIds": s.config.VSwitchIDs})
	if err != nil {
		return nil, "", err
	}
	public := false
	networkOpts := e2b.SandboxNetworkOpts{
		AllowPublicTraffic: &public,
		Rules:              egressCredentialRules(s.services),
	}
	// 首次自动开通后，新建的 RAM 角色与挂载策略在云端存在数秒最终一致性传播窗口，遇到错误短退避重试。
	retryDelays := []time.Duration{0}
	if provisioned {
		retryDelays = []time.Duration{0, 2 * time.Second, 3 * time.Second, 5 * time.Second}
	}
	var instance *e2b.Sandbox
	for _, delay := range retryDelays {
		if delay > 0 {
			if waitErr := sleepWithContext(ctx, delay); waitErr != nil {
				return nil, "", waitErr
			}
		}
		instance, err = client.CreateSandbox(ctx, e2b.WithTemplate(s.config.Template), e2b.WithTimeout(seconds), e2b.WithSecure(true),
			e2b.WithLifecycle(e2b.SandboxLifecycle{OnTimeout: "kill", AutoResume: false}),
			e2b.WithNetwork(networkOpts),
			e2b.WithMetadata(map[string]string{"aether.user_id": userID.String(), "fc.sandbox.storage.agenticfs": string(storage), "fc.sandbox.network.vpc": string(network), "fc.sandbox.auth.role": workspace.RoleArn}))
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, "", err
	}
	id := instance.SandboxID()
	if err := s.queries.SaveSandboxInstance(ctx, database.SaveSandboxInstanceParams{
		UserID: userID, SandboxID: &id, TokenCiphertext: s.services.EncryptSecret("sandbox:"+userID.String(), token),
		TrafficTokenCiphertext: s.services.EncryptSecret("sandbox-traffic:"+userID.String(), instance.TrafficAccessToken()),
	}); err != nil {
		// 尚未登记的实例不能被下一次调用找到，保存失败时立即释放，清理错误一并向上传递。
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, killErr := client.KillSandbox(cleanup, id)
		return nil, "", errors.Join(err, killErr)
	}
	if err := readyCheck(ctx, instance, token); err != nil {
		return nil, "", err
	}
	return instance, token, nil
}

// isSandboxMissing 判断错误是否表示目标沙箱实例在控制面已不存在。
func isSandboxMissing(err error) bool {
	var notFound *e2b.NotFoundError
	var sandboxNotFound *e2b.SandboxNotFoundError
	return errors.As(err, &notFound) || errors.As(err, &sandboxNotFound)
}

// shouldEvictReusedSandbox 仅对可确认的实例失联、启动或挂载失败允许淘汰重建，避免限流与鉴权错误误杀正常实例。
func shouldEvictReusedSandbox(err error) bool {
	if isSandboxMissing(err) {
		return true
	}
	var timeoutErr *e2b.TimeoutError
	var exitErr *e2b.CommandExitError
	var sandboxErr *e2b.SandboxError
	return errors.As(err, &timeoutErr) || errors.As(err, &exitErr) || errors.As(err, &sandboxErr)
}

// checkWorkspaceMounted 通过 SDK 原生 envd 校验 /mnt/workspace 已挂载且可访问，不依赖 aiod 守护进程。
func checkWorkspaceMounted(ctx context.Context, instance *e2b.Sandbox, _ string) error {
	_, err := instance.Commands.Run(ctx, "mountpoint -q /mnt/workspace",
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(workspaceRoot),
		e2b.WithCommandTimeout(workspaceProbeTimeout),
		e2b.WithCommandRequestTimeout(workspaceProbeReqTimeout),
	)
	if err != nil {
		return fmt.Errorf("verify workspace mount: %w", err)
	}
	return nil
}

// ensureInstance 串行化恢复或新建 FC 实例并校验工作区挂载就绪，供 SDK 原生 RunBash 直接使用，不启动 aiod。
func (s *Store) ensureInstance(ctx context.Context, userID uuid.UUID) (*e2b.Sandbox, error) {
	if err := s.config.Validate(); err != nil {
		return nil, err
	}
	releaseLock, err := s.acquireEnsureLock(ctx, userID)
	if err != nil {
		return nil, err
	}
	defer releaseLock()
	instance, _, err := s.ensureInstanceWithReadyLocked(ctx, userID, checkWorkspaceMounted)
	return instance, err
}

// runStartService 在沙箱内以 UID 1000 执行 start.sh 的指定子命令（sandbox 或 browser），整理非零退出诊断。
func runStartService(ctx context.Context, instance *e2b.Sandbox, service, aioToken string) error {
	commandTimeout := sandboxStartCommandTimeout
	requestTimeout := sandboxStartRequestTimeout
	if service == "browser" {
		commandTimeout = browserStartCommandTimeout
		requestTimeout = browserStartRequestTimeout
	}
	opts := []e2b.CommandOption{
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd("/mnt/workspace"),
		e2b.WithCommandTimeout(commandTimeout),
		e2b.WithCommandRequestTimeout(requestTimeout),
	}
	if aioToken != "" {
		opts = append(opts, e2b.WithCommandEnv("AIO_API_KEY", aioToken))
	}
	result, err := instance.Commands.Run(ctx, "/opt/aether/start.sh "+service, opts...)
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("start %s service: %s: %w", service, formatCommandExit(exitErr.Result), err)
		}
		return fmt.Errorf("start %s service: %w", service, err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("start %s service: %s", service, formatCommandExit(result))
	}
	return nil
}

// ensureSandbox 串行化恢复/建机并只启动无头沙箱（aiod），供 bash、文件编辑与双向文件传输复用。
func (s *Store) ensureSandbox(ctx context.Context, userID uuid.UUID) (*e2b.Sandbox, string, error) {
	if err := s.config.Validate(); err != nil {
		return nil, "", err
	}
	releaseLock, err := s.acquireEnsureLock(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	defer releaseLock()
	return s.ensureSandboxLocked(ctx, userID)
}

// ensureBrowser 在同一把 ensure 锁内先确保无头沙箱就绪，再按需拉起持久化 Chrome 浏览器进程组。
func (s *Store) ensureBrowser(ctx context.Context, userID uuid.UUID) (*e2b.Sandbox, string, error) {
	if err := s.config.Validate(); err != nil {
		return nil, "", err
	}
	releaseLock, err := s.acquireEnsureLock(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	defer releaseLock()
	instance, token, err := s.ensureSandboxLocked(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	if err := runStartService(ctx, instance, "browser", ""); err != nil {
		return nil, "", err
	}
	return instance, token, nil
}

// formatCommandExit 整理沙箱命令非零退出时的诊断信息，优先保留 stderr、stdout 与 SDK 错误文本的尾部片段。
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

// resetIdleTimeout 将实例交回配置的空闲超时策略，供所有 Agent 沙箱与浏览器工具收尾共用。
func (s *Store) resetIdleTimeout(ctx context.Context, instance *e2b.Sandbox) error {
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer stop()
	return instance.SetTimeout(cleanup, int(s.config.Timeout.Seconds()))
}

// LaunchSandbox 启动或复用无头 Linux 沙箱（仅 aiod），完成后归还配置的空闲超时策略。
func (s *Store) LaunchSandbox(ctx context.Context, userID uuid.UUID) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, _, err := s.ensureSandbox(ctx, userID)
	if err != nil {
		return err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after launch: %w", timeoutErr))
		}
	}()
	return nil
}

// LaunchBrowser 启动或复用沙箱及持久化 Chrome 浏览器，完成后归还配置的空闲超时策略。
func (s *Store) LaunchBrowser(ctx context.Context, userID uuid.UUID) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, _, err := s.ensureBrowser(ctx, userID)
	if err != nil {
		return err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after browser launch: %w", timeoutErr))
		}
	}()
	return nil
}

// client 创建同地域 FC 客户端；凭证由启动环境变量注入。
// 不设置 http.Client.Timeout，避免标准库整包超时强行截断流式长命令（普通控制面请求由 WithRequestTimeout 约束，流式命令由各自超时与上层 ctx 约束）。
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
		e2b.WithRequestTimeout(90*time.Second))
}
