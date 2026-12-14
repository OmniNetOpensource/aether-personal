// 本文件通过阿里云 FC e2b-go-sdk 原生进程与文件系统通道执行单次 Bash 命令：负责隔离式 $DISPLAY_DIR 创建/安全收集/清理、单次短期令牌签发与撤销、流式受限输出及超时强杀。

package sandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/google/uuid"
)

const (
	defaultBashTimeout       = 120 * time.Second
	minBashTimeout           = time.Second
	maxBashTimeout           = 240 * time.Second
	bashEnsureTimeout        = 4 * time.Minute
	bashKillTimeout          = 5 * time.Second
	bashDisplayCollectBudget = 45 * time.Second
	bashDisplayOpTimeout     = 20 * time.Second
	bashDisplayCleanupBudget = 10 * time.Second
	execTokenTTLBuffer       = time.Minute

	maxBashStreamBytes = 1 << 20
	maxDisplayItems    = 4
	displayDirPrefix   = "/tmp/aether-display-"
)

// ErrInvalidBashRequest 表示模型或调用方传入了非法 Bash 参数（空命令、越界 cwd 或非法超时），无需唤醒沙箱。
var ErrInvalidBashRequest = errors.New("invalid bash request")

// DisplayCapabilities 声明当前模型与接入渠道允许从 $DISPLAY_DIR 直接喂回的多模态类型。
type DisplayCapabilities struct {
	Image bool
}

// BashRequest 描述单次 SDK 原生 Bash 执行参数。
type BashRequest struct {
	Command string
	Cwd     string
	Timeout time.Duration
	CallID  string
	Display DisplayCapabilities
}

// DisplayArtifact 表示单次 Bash 从 $DISPLAY_DIR 收集并转存至当前用户私有 R2 的预览图引用。
type DisplayArtifact struct {
	Name       string
	Path       string
	MIMEType   string
	Size       int
	StorageURL string
}

// BashResult 承载单次 Bash 命令的退出状态、受限输出以及成功退出后从 $DISPLAY_DIR 收集的预览图与跳过提示。
type BashResult struct {
	ExitCode        int
	TimedOut        bool
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
	Display         []DisplayArtifact
	DisplayNotes    []string
}

// boundedTextBuffer 将流式输出的单个通道限制在固定字节上限内，截断时保持完整 UTF-8 字符边界。
type boundedTextBuffer struct {
	limit     int
	buf       strings.Builder
	truncated bool
}

// write 追加流式文本片段，超出上限后只记录截断标记而不再增长内存。
func (b *boundedTextBuffer) write(chunk string) {
	if chunk == "" || b.truncated {
		return
	}
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return
	}
	if len(chunk) <= remaining {
		b.buf.WriteString(chunk)
		return
	}
	cut := remaining
	for cut > 0 && !utf8.RuneStart(chunk[cut]) {
		cut--
	}
	b.buf.WriteString(chunk[:cut])
	b.truncated = true
}

// cleanWorkspaceDir 校验 Bash 工作目录位于 /mnt/workspace（允许根目录本身），拒绝路径穿越。
func cleanWorkspaceDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return workspaceRoot, nil
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: cwd must be an absolute path inside /mnt/workspace", ErrInvalidBashRequest)
	}
	cleaned := path.Clean(trimmed)
	if cleaned != workspaceRoot && !strings.HasPrefix(cleaned, workspaceRoot+"/") {
		return "", fmt.Errorf("%w: cwd must stay inside /mnt/workspace", ErrInvalidBashRequest)
	}
	return cleaned, nil
}

// normalizeBashTimeout 校验并补齐单次 Bash 超时，空值默认 120s，允许范围为 1s–240s。
func normalizeBashTimeout(raw time.Duration) (time.Duration, error) {
	if raw == 0 {
		return defaultBashTimeout, nil
	}
	if raw < minBashTimeout || raw > maxBashTimeout {
		return 0, fmt.Errorf("%w: timeout must be between %s and %s", ErrInvalidBashRequest, minBashTimeout, maxBashTimeout)
	}
	return raw, nil
}

// RunBash 通过阿里云 FC SDK 原生通道在用户持久工作区执行单条 Bash 命令，自动处理短期执行令牌、超时强杀与 $DISPLAY_DIR 预览图收集。
func (s *Store) RunBash(ctx context.Context, userID uuid.UUID, req BashRequest) (BashResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return BashResult{}, fmt.Errorf("%w: command must not be empty", ErrInvalidBashRequest)
	}
	cwd, err := cleanWorkspaceDir(req.Cwd)
	if err != nil {
		return BashResult{}, err
	}
	timeout, err := normalizeBashTimeout(req.Timeout)
	if err != nil {
		return BashResult{}, err
	}

	// 1. 恢复或新建 FC 实例并确认 /mnt/workspace 挂载就绪（不依赖 aiod）。
	ensureCtx, ensureCancel := context.WithTimeout(ctx, bashEnsureTimeout)
	instance, err := s.ensureInstance(ensureCtx, userID)
	ensureCancel()
	if err != nil {
		return BashResult{}, err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, instance); timeoutErr != nil {
			slog.Warn("reset sandbox idle timeout after bash failed", "user_id", userID, "call_id", req.CallID, "error", timeoutErr)
		}
	}()

	// 2. 创建本次调用独占的 $DISPLAY_DIR，并按配置签发作用域隔离的短期执行令牌。
	displayDir := displayDirPrefix + rand.Text()
	if _, err := instance.Files.MakeDir(ctx, displayDir,
		e2b.WithFileUser("user"),
		e2b.WithFileRequestTimeout(bashDisplayOpTimeout),
	); err != nil {
		return BashResult{}, fmt.Errorf("create display directory: %w", err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), bashDisplayCleanupBudget)
		defer cleanupCancel()
		if rmErr := instance.Files.Remove(cleanupCtx, displayDir,
			e2b.WithFileUser("user"),
			e2b.WithFileRequestTimeout(bashDisplayCleanupBudget),
		); rmErr != nil {
			var notFound *e2b.FileNotFoundError
			if !errors.As(rmErr, &notFound) {
				slog.Warn("remove display directory failed", "user_id", userID, "call_id", req.CallID, "error", rmErr)
			}
		}
	}()

	envs := map[string]string{
		"DISPLAY_DIR":              displayDir,
		"AGENT_BROWSER_CONFIG":     "/opt/aether/agent-browser.json",
		"AGENT_BROWSER_SKILLS_DIR": "/opt/aether/agent-browser-skills",
	}
	tokenTTL := timeout + execTokenTTLBuffer
	if s.config.APIBaseURL != "" {
		envs["AETHER_API_URL"] = s.config.APIBaseURL
		agentToken, revokeAgent, err := s.execTokens.Issue(ctx, ExecGrant{
			Scope:  ScopeAgent,
			UserID: userID,
			CallID: req.CallID,
		}, tokenTTL)
		if err != nil {
			return BashResult{}, fmt.Errorf("issue agent execution token: %w", err)
		}
		defer func() {
			if revokeErr := revokeAgent(); revokeErr != nil {
				slog.Warn("revoke agent execution token failed", "user_id", userID, "call_id", req.CallID, "error", revokeErr)
			}
		}()
		envs["AETHER_EXEC_TOKEN"] = agentToken

		if _, amapErr := s.services.Load(services.Amap); amapErr == nil {
			amapToken, revokeAmap, err := s.execTokens.Issue(ctx, ExecGrant{
				Scope:  ScopeAmap,
				UserID: userID,
				CallID: req.CallID,
			}, tokenTTL)
			if err != nil {
				return BashResult{}, fmt.Errorf("issue amap execution token: %w", err)
			}
			defer func() {
				if revokeErr := revokeAmap(); revokeErr != nil {
					slog.Warn("revoke amap execution token failed", "user_id", userID, "call_id", req.CallID, "error", revokeErr)
				}
			}()
			envs["AMAP_TOKEN"] = amapToken
		}
	}

	// 3. 以 Start + Wait 执行命令，便于流式限流采集输出并在超时或取消时立即 Kill 远端进程。
	cmdCtx, cmdCancel := context.WithTimeout(ctx, timeout)
	defer cmdCancel()

	handle, err := instance.Commands.Start(cmdCtx, req.Command,
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(cwd),
		e2b.WithCommandEnvs(envs),
		e2b.WithCommandStdin(false),
		e2b.WithCommandTimeout(timeout),
		e2b.WithCommandRequestTimeout(timeout+15*time.Second),
	)
	if err != nil {
		return BashResult{}, fmt.Errorf("start bash command: %w", err)
	}

	stdoutBuf := &boundedTextBuffer{limit: maxBashStreamBytes}
	stderrBuf := &boundedTextBuffer{limit: maxBashStreamBytes}
	_, waitErr := handle.Wait(cmdCtx,
		e2b.WithWaitStdout(stdoutBuf.write),
		e2b.WithWaitStderr(stderrBuf.write),
	)

	if waitErr != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(waitErr, &exitErr) {
			return BashResult{
				ExitCode:        exitErr.Result.ExitCode,
				Stdout:          stdoutBuf.buf.String(),
				Stderr:          stderrBuf.buf.String(),
				StdoutTruncated: stdoutBuf.truncated,
				StderrTruncated: stderrBuf.truncated,
			}, nil
		}

		// 超时、上层取消或流异常时均主动终止远端进程，防止孤儿脚本继续消耗资源。
		killCtx, killCancel := context.WithTimeout(context.WithoutCancel(ctx), bashKillTimeout)
		if _, killErr := handle.Kill(killCtx); killErr != nil {
			slog.Warn("kill interrupted bash command failed", "user_id", userID, "call_id", req.CallID, "pid", handle.PID(), "error", killErr)
		}
		killCancel()

		if ctx.Err() != nil {
			return BashResult{}, ctx.Err()
		}
		var timeoutErr *e2b.TimeoutError
		if errors.Is(waitErr, context.DeadlineExceeded) || errors.As(waitErr, &timeoutErr) {
			return BashResult{
				ExitCode:        -1,
				TimedOut:        true,
				Stdout:          stdoutBuf.buf.String(),
				Stderr:          stderrBuf.buf.String(),
				StdoutTruncated: stdoutBuf.truncated,
				StderrTruncated: stderrBuf.truncated,
			}, nil
		}
		return BashResult{}, fmt.Errorf("wait bash command: %w", waitErr)
	}

	// 4. 仅在命令成功退出（ExitCode == 0）后收集 $DISPLAY_DIR 顶层安全预览图并写入当前用户私有 R2。
	collectCtx, collectCancel := context.WithTimeout(ctx, bashDisplayCollectBudget)
	defer collectCancel()
	artifacts, notes, err := s.collectDisplayDir(collectCtx, instance, userID, displayDir, req.Display)
	if err != nil {
		return BashResult{}, err
	}

	return BashResult{
		ExitCode:        0,
		Stdout:          stdoutBuf.buf.String(),
		Stderr:          stderrBuf.buf.String(),
		StdoutTruncated: stdoutBuf.truncated,
		StderrTruncated: stderrBuf.truncated,
		Display:         artifacts,
		DisplayNotes:    notes,
	}, nil
}

// collectDisplayDir 扫描 $DISPLAY_DIR 顶层普通非空图片并存入私有 R2；拒绝软链与子目录，超限或不支持格式以提示返回而不中断。
func (s *Store) collectDisplayDir(ctx context.Context, instance *e2b.Sandbox, userID uuid.UUID, displayDir string, caps DisplayCapabilities) ([]DisplayArtifact, []string, error) {
	entries, err := instance.Files.List(ctx, displayDir,
		e2b.WithFileUser("user"),
		e2b.WithListDepth(1),
		e2b.WithFileRequestTimeout(bashDisplayOpTimeout),
	)
	if err != nil {
		var notFound *e2b.FileNotFoundError
		if errors.As(err, &notFound) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("list display directory: %w", err)
	}
	if len(entries) == 0 {
		return nil, nil, nil
	}

	slices.SortFunc(entries, func(a, b e2b.EntryInfo) int {
		return strings.Compare(a.Name, b.Name)
	})

	var artifacts []DisplayArtifact
	var notes []string
	extraFiles := 0

	for _, entry := range entries {
		if entry.SymlinkTarget != nil && *entry.SymlinkTarget != "" {
			notes = append(notes, fmt.Sprintf("skipped %s: symbolic links are not allowed in $DISPLAY_DIR", entry.Name))
			continue
		}
		if entry.Type != e2b.FileTypeFile {
			notes = append(notes, fmt.Sprintf("skipped %s: subdirectories are not allowed in $DISPLAY_DIR", entry.Name))
			continue
		}
		if entry.Size <= 0 {
			notes = append(notes, fmt.Sprintf("skipped %s: file is empty", entry.Name))
			continue
		}
		if !caps.Image {
			notes = append(notes, fmt.Sprintf("skipped %s: current model/channel does not support inline image display", entry.Name))
			continue
		}
		if len(artifacts) >= maxDisplayItems {
			extraFiles++
			continue
		}
		if entry.Size > storage.MaxImageBytes {
			notes = append(notes, fmt.Sprintf("skipped %s: %d bytes exceeds the 20 MiB image limit", entry.Name, entry.Size))
			continue
		}

		data, readErr := readDisplayFileBytes(ctx, instance, entry.Path)
		if readErr != nil {
			return nil, nil, fmt.Errorf("read display file %s: %w", entry.Name, readErr)
		}
		if len(data) == 0 {
			notes = append(notes, fmt.Sprintf("skipped %s: file is empty", entry.Name))
			continue
		}
		if int64(len(data)) > storage.MaxImageBytes {
			notes = append(notes, fmt.Sprintf("skipped %s: exceeds the 20 MiB image limit", entry.Name))
			continue
		}

		sniffed := http.DetectContentType(data)
		if _, ok := storage.ImageExtension(sniffed); !ok {
			notes = append(notes, fmt.Sprintf("skipped %s: unsupported display format (%s); only PNG, JPEG, GIF, and WebP images are supported", entry.Name, sniffed))
			continue
		}

		stored, putErr := s.storage.Put(ctx, userID, storage.CleanFileName(entry.Name), data)
		if putErr != nil {
			return nil, nil, fmt.Errorf("store display image %s: %w", entry.Name, putErr)
		}
		artifacts = append(artifacts, DisplayArtifact{
			Name:       stored.Name,
			Path:       entry.Path,
			MIMEType:   stored.MIMEType,
			Size:       stored.Size,
			StorageURL: stored.StorageURL,
		})
	}
	if extraFiles > 0 {
		notes = append(notes, fmt.Sprintf("skipped %d additional file(s): max %d display items per bash call; inspect remaining files in a follow-up call or combine into a contact sheet", extraFiles, maxDisplayItems))
	}
	return artifacts, notes, nil
}

// readDisplayFileBytes 以流式受限方式读取单个预览文件，避免异常大文件撑爆后端内存。
func readDisplayFileBytes(ctx context.Context, instance *e2b.Sandbox, filePath string) ([]byte, error) {
	stream, err := instance.Files.ReadStream(ctx, filePath,
		e2b.WithFileUser("user"),
		e2b.WithFileRequestTimeout(bashDisplayOpTimeout),
	)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	return io.ReadAll(io.LimitReader(stream, storage.MaxImageBytes+1))
}
