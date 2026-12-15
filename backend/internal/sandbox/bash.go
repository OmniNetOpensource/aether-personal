// 本文件通过阿里云 FC e2b-go-sdk 原生通道执行单次 Bash 命令：在沙箱端限制输出并自动落盘与头尾截断、按进程组强制超时清理、命令结束后立即撤销短期令牌，并用 O_NOFOLLOW 原子校验并收集 $DISPLAY_DIR 预览图。

package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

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
	bashTimeoutGrace         = 10 * time.Second
	bashKillTimeout          = 5 * time.Second
	bashDisplayCollectBudget = 45 * time.Second
	bashDisplayOpTimeout     = 20 * time.Second
	bashDisplayCleanupBudget = 10 * time.Second
	execTokenTTLBuffer       = time.Minute

	displayDirPrefix   = "/tmp/aether-display-"
	displayStagePrefix = "/tmp/aether-stage-"
	bashSpillPrefix    = "/tmp/aether-bash-"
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

// BashResult 承载单次 Bash 命令的退出状态、受限头尾输出、溢出日志路径以及成功退出后收集的预览图与跳过汇总。
type BashResult struct {
	ExitCode        int
	TimedOut        bool
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
	StdoutSpillPath string
	StderrSpillPath string
	Display         []DisplayArtifact
	DisplayNotes    []string
}

// bashRunnerScript 在沙箱内以独立进程组运行 bash -lc：单流 ≤ 64 KiB 直接回传，超出后落盘（上限 16 MiB 并排空管道防 SIGPIPE）且仅经 gRPC 回传 32 KiB 头 + 32 KiB 尾，从源头杜绝 SDK 内部缓冲 OOM；超时时按进程组 SIGKILL 清理整棵子进程树。
const bashRunnerScript = `python3 - <<'PY'
import json, os, signal, subprocess, sys, threading

INLINE_LIMIT = 65536
HEAD_BYTES = 32768
TAIL_BYTES = 32768
SPILL_MAX_BYTES = 16 * 1024 * 1024

cmd = os.environ.pop("AETHER_BASH_CMD")
timeout_sec = float(os.environ.pop("AETHER_BASH_TIMEOUT_SEC"))
spill_prefix = os.environ.pop("AETHER_BASH_SPILL_PREFIX")


def trim_utf8_right(data: bytes) -> str:
    n = len(data)
    cut = n
    while cut > 0 and cut > n - 4 and (data[cut - 1] & 0xC0) == 0x80:
        cut -= 1
    if cut > 0:
        lead = data[cut - 1]
        if lead >= 0xF0 and (n - (cut - 1)) < 4:
            cut -= 1
        elif 0xE0 <= lead < 0xF0 and (n - (cut - 1)) < 3:
            cut -= 1
        elif 0xC0 <= lead < 0xE0 and (n - (cut - 1)) < 2:
            cut -= 1
    return data[:cut].decode("utf-8", errors="replace")


def trim_utf8_left(data: bytes) -> str:
    start = 0
    while start < len(data) and start < 4 and (data[start] & 0xC0) == 0x80:
        start += 1
    return data[start:].decode("utf-8", errors="replace")


class StreamCollector:
    def __init__(self, stream, spill_path: str):
        self.stream = stream
        self.spill_path = spill_path
        self.total = 0
        self.inline = bytearray()
        self.spilled = False
        self.spill_fd = None
        self.spill_written = 0
        self.spill_capped = False
        self.head = bytearray()
        self.tail = bytearray()

    def _open_spill(self) -> None:
        self.spilled = True
        self.head = bytearray(self.inline[:HEAD_BYTES])
        self.tail = bytearray(self.inline[-TAIL_BYTES:])
        try:
            fd = os.open(self.spill_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            self.spill_fd = os.fdopen(fd, "wb")
            self._write_spill(bytes(self.inline))
        except OSError:
            self.spill_path = ""
            self.spill_fd = None
        self.inline.clear()

    def _write_spill(self, data: bytes) -> None:
        if self.spill_fd is None or not data:
            return
        remaining = SPILL_MAX_BYTES - self.spill_written
        if remaining <= 0:
            self.spill_capped = True
            return
        chunk = data[:remaining]
        try:
            self.spill_fd.write(chunk)
            self.spill_written += len(chunk)
        except OSError:
            try:
                self.spill_fd.close()
            except OSError:
                pass
            self.spill_fd = None
            return
        if len(data) > remaining:
            self.spill_capped = True

    def run(self) -> None:
        try:
            while True:
                chunk = self.stream.read(8192)
                if not chunk:
                    break
                self.total += len(chunk)
                if not self.spilled:
                    if len(self.inline) + len(chunk) <= INLINE_LIMIT:
                        self.inline.extend(chunk)
                        continue
                    self._open_spill()
                if len(self.head) < HEAD_BYTES:
                    need = HEAD_BYTES - len(self.head)
                    self.head.extend(chunk[:need])
                if len(chunk) >= TAIL_BYTES:
                    self.tail = bytearray(chunk[-TAIL_BYTES:])
                else:
                    self.tail.extend(chunk)
                    if len(self.tail) > TAIL_BYTES:
                        del self.tail[:-TAIL_BYTES]
                self._write_spill(chunk)
        finally:
            if self.spill_fd is not None:
                try:
                    self.spill_fd.close()
                except OSError:
                    pass
            try:
                self.stream.close()
            except OSError:
                pass

    def finish(self) -> tuple[str, bool, str]:
        if not self.spilled:
            return self.inline.decode("utf-8", errors="replace"), False, ""
        head_text = trim_utf8_right(bytes(self.head))
        tail_text = trim_utf8_left(bytes(self.tail))
        if self.spill_path:
            cap_note = " (log capped at 16 MiB)" if self.spill_capped else ""
            marker = f"\n... [truncated: {self.total} bytes total; full output saved to {self.spill_path}{cap_note}] ...\n"
        else:
            marker = f"\n... [truncated: {self.total} bytes total] ...\n"
        return head_text + marker + tail_text, True, self.spill_path


proc = subprocess.Popen(
    ["/bin/bash", "-lc", cmd],
    stdin=subprocess.DEVNULL,
    stdout=subprocess.PIPE,
    stderr=subprocess.PIPE,
    start_new_session=True,
)
out_col = StreamCollector(proc.stdout, spill_prefix + ".stdout.log")
err_col = StreamCollector(proc.stderr, spill_prefix + ".stderr.log")
t_out = threading.Thread(target=out_col.run, daemon=True)
t_err = threading.Thread(target=err_col.run, daemon=True)
t_out.start()
t_err.start()

timed_out = False
exit_code = -1
try:
    exit_code = proc.wait(timeout=timeout_sec)
except subprocess.TimeoutExpired:
    timed_out = True
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        pass

t_out.join(timeout=2)
t_err.join(timeout=2)

stdout_text, stdout_trunc, stdout_spill = out_col.finish()
stderr_text, stderr_trunc, stderr_spill = err_col.finish()
sys.stdout.write(json.dumps({
    "exit_code": exit_code,
    "timed_out": timed_out,
    "stdout": stdout_text,
    "stderr": stderr_text,
    "stdout_truncated": stdout_trunc,
    "stderr_truncated": stderr_trunc,
    "stdout_spill_path": stdout_spill,
    "stderr_spill_path": stderr_spill,
}, ensure_ascii=False))
PY`

// displayProbeScript 在沙箱内通过 O_NOFOLLOW 固定目录与文件描述符原子校验 $DISPLAY_DIR 顶层文件，最多扫描 64 项并筛选出最多 4 张 ≤ 20 MiB 的真实图片复制到独立暂存目录，同时按原因汇总跳过计数。
const displayProbeScript = `python3 - <<'PY'
import errno, json, os, stat, sys

MAX_SCAN_ENTRIES = 64
MAX_DISPLAY_ITEMS = 4
MAX_IMAGE_BYTES = 20 * 1024 * 1024

display_dir = os.environ["AETHER_DISPLAY_DIR"]
stage_dir = os.environ["AETHER_DISPLAY_STAGE"]
allow_image = os.environ.get("AETHER_ALLOW_IMAGE") == "1"


def is_supported_image(head: bytes) -> bool:
    if head.startswith(b"\x89PNG\r\n\x1a\n"):
        return True
    if head.startswith(b"\xff\xd8\xff"):
        return True
    if head.startswith((b"GIF87a", b"GIF89a")):
        return True
    if len(head) >= 12 and head[:4] == b"RIFF" and head[8:12] == b"WEBP":
        return True
    return False


counts = {
    "symlink": 0,
    "subdir": 0,
    "empty": 0,
    "oversize": 0,
    "unsupported_format": 0,
    "model_unsupported": 0,
    "extra_valid": 0,
    "scan_overflow": 0,
}
picked = []
stage_created = False

try:
    dir_fd = os.open(display_dir, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
except OSError as err:
    if err.errno in (errno.ENOENT, errno.ENOTDIR, errno.ELOOP):
        sys.stdout.write(json.dumps({"files": [], "notes": []}))
        sys.exit(0)
    raise

try:
    names = []
    with os.scandir(dir_fd) as it:
        for entry in it:
            if len(names) < MAX_SCAN_ENTRIES:
                names.append(entry.name)
            else:
                counts["scan_overflow"] += 1
    names.sort()

    for idx, name in enumerate(names):
        try:
            fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW, dir_fd=dir_fd)
        except OSError as err:
            if err.errno == errno.ELOOP:
                counts["symlink"] += 1
            elif err.errno == errno.EISDIR:
                counts["subdir"] += 1
            continue
        try:
            st = os.fstat(fd)
            if stat.S_ISDIR(st.st_mode):
                counts["subdir"] += 1
                continue
            if not stat.S_ISREG(st.st_mode):
                counts["unsupported_format"] += 1
                continue
            if st.st_size <= 0:
                counts["empty"] += 1
                continue
            if not allow_image:
                counts["model_unsupported"] += 1
                continue
            if st.st_size > MAX_IMAGE_BYTES:
                counts["oversize"] += 1
                continue
            head = os.pread(fd, 512, 0)
            if not is_supported_image(head):
                counts["unsupported_format"] += 1
                continue
            if len(picked) >= MAX_DISPLAY_ITEMS:
                counts["extra_valid"] += 1
                continue
            if not stage_created:
                os.mkdir(stage_dir, 0o700)
                stage_created = True
            stage_path = os.path.join(stage_dir, f"img_{idx}")
            dst_fd = os.open(stage_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            try:
                copied = 0
                with os.fdopen(dst_fd, "wb") as dst:
                    offset = 0
                    while True:
                        buf = os.pread(fd, 65536, offset)
                        if not buf:
                            break
                        copied += len(buf)
                        if copied > MAX_IMAGE_BYTES:
                            counts["oversize"] += 1
                            copied = -1
                            break
                        dst.write(buf)
                        offset += len(buf)
            except BaseException:
                try:
                    os.unlink(stage_path)
                except OSError:
                    pass
                raise
            if copied <= 0:
                try:
                    os.unlink(stage_path)
                except OSError:
                    pass
                if copied == 0:
                    counts["empty"] += 1
                continue
            picked.append({
                "name": name,
                "path": os.path.join(display_dir, name),
                "stage_path": stage_path,
                "size": copied,
            })
        finally:
            os.close(fd)
finally:
    os.close(dir_fd)

notes = []
if counts["symlink"]:
    notes.append(f"skipped {counts['symlink']} symbolic link(s): symbolic links are not allowed in $DISPLAY_DIR")
if counts["subdir"]:
    notes.append(f"skipped {counts['subdir']} subdirectory(ies): subdirectories are not allowed in $DISPLAY_DIR")
if counts["empty"]:
    notes.append(f"skipped {counts['empty']} empty file(s) in $DISPLAY_DIR")
if counts["model_unsupported"]:
    notes.append(f"skipped {counts['model_unsupported']} file(s): current model/channel does not support inline image display")
if counts["oversize"]:
    notes.append(f"skipped {counts['oversize']} file(s): exceeds 20 MiB image limit")
if counts["unsupported_format"]:
    notes.append(f"skipped {counts['unsupported_format']} unsupported file(s): only PNG, JPEG, GIF, and WebP images are supported")
if counts["extra_valid"]:
    notes.append(f"skipped {counts['extra_valid']} additional image(s): max {MAX_DISPLAY_ITEMS} display images per bash call")
if counts["scan_overflow"]:
    notes.append(f"skipped {counts['scan_overflow']} extra entry(ies): exceeded {MAX_SCAN_ENTRIES}-entry $DISPLAY_DIR scan limit")

sys.stdout.write(json.dumps({"files": picked, "notes": notes}, ensure_ascii=False))
PY`

// bashWrapperEnvelope 对应 bashRunnerScript 写回 stdout 的受限执行结果 JSON。
type bashWrapperEnvelope struct {
	ExitCode        int    `json:"exit_code"`
	TimedOut        bool   `json:"timed_out"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	StdoutSpillPath string `json:"stdout_spill_path"`
	StderrSpillPath string `json:"stderr_spill_path"`
}

// RunBash 通过阿里云 FC SDK 原生通道在用户持久工作区执行单条 Bash 命令，自动处理短期执行令牌、沙箱端限流落盘、超时按进程组强杀与 $DISPLAY_DIR 预览图安全收集。
func (s *Store) RunBash(ctx context.Context, userID uuid.UUID, req BashRequest) (res BashResult, retErr error) {
	if strings.TrimSpace(req.Command) == "" {
		return BashResult{}, fmt.Errorf("%w: command must not be empty", ErrInvalidBashRequest)
	}
	cwd := workspaceRoot
	if trimmedCwd := strings.TrimSpace(req.Cwd); trimmedCwd != "" {
		if !strings.HasPrefix(trimmedCwd, "/") {
			return BashResult{}, fmt.Errorf("%w: cwd must be an absolute path inside /mnt/workspace", ErrInvalidBashRequest)
		}
		cleaned := path.Clean(trimmedCwd)
		if cleaned != workspaceRoot && !strings.HasPrefix(cleaned, workspaceRoot+"/") {
			return BashResult{}, fmt.Errorf("%w: cwd must stay inside /mnt/workspace", ErrInvalidBashRequest)
		}
		cwd = cleaned
	}
	timeout := defaultBashTimeout
	if req.Timeout != 0 {
		if req.Timeout < minBashTimeout || req.Timeout > maxBashTimeout {
			return BashResult{}, fmt.Errorf("%w: timeout must be between %s and %s", ErrInvalidBashRequest, minBashTimeout, maxBashTimeout)
		}
		timeout = req.Timeout
	}

	// 1. 登记同用户并发 Bash 引用计数，再恢复或新建 FC 实例并确认 /mnt/workspace 挂载就绪（不依赖 aiod）；仅最后一个在飞调用结束时归还空闲超时。
	leaveBash := s.enterBashRun(userID)
	var instance *e2b.Sandbox
	defer func() {
		if !leaveBash() || instance == nil {
			return
		}
		if timeoutErr := s.resetIdleTimeout(ctx, instance); timeoutErr != nil {
			res = BashResult{}
			retErr = errors.Join(retErr, fmt.Errorf("reset sandbox idle timeout after bash: %w", timeoutErr))
		}
	}()
	ensureCtx, ensureCancel := context.WithTimeout(ctx, bashEnsureTimeout)
	var err error
	instance, err = s.ensureInstance(ensureCtx, userID)
	ensureCancel()
	if err != nil {
		return BashResult{}, err
	}

	// 2. 独占创建本次调用的 $DISPLAY_DIR，并在结束时通过独立上下文清理。
	runID := rand.Text()
	displayDir := displayDirPrefix + runID
	created, err := instance.Files.MakeDir(ctx, displayDir,
		e2b.WithFileUser("user"),
		e2b.WithFileRequestTimeout(bashDisplayOpTimeout),
	)
	if err != nil {
		return BashResult{}, fmt.Errorf("create display directory: %w", err)
	}
	if !created {
		return BashResult{}, fmt.Errorf("display directory already exists: %s", displayDir)
	}
	defer func() {
		if rmErr := removeSandboxPath(ctx, instance, displayDir); rmErr != nil {
			res = BashResult{}
			retErr = errors.Join(retErr, fmt.Errorf("remove display directory: %w", rmErr))
		}
	}()

	// 3. 按配置签发作用域隔离的短期令牌；在命令结束瞬间立即撤销，不延后至预览图上传之后。
	envs := map[string]string{
		"DISPLAY_DIR":              displayDir,
		"AGENT_BROWSER_CONFIG":     "/opt/aether/agent-browser.json",
		"AGENT_BROWSER_SKILLS_DIR": "/opt/aether/agent-browser-skills",
		"AETHER_BASH_CMD":          req.Command,
		"AETHER_BASH_TIMEOUT_SEC":  strconv.FormatInt(int64(timeout/time.Second), 10),
		"AETHER_BASH_SPILL_PREFIX": bashSpillPrefix + runID,
	}
	tokenTTL := timeout + execTokenTTLBuffer
	var revokeAgent, revokeAmap func() error
	tokensRevoked := false
	revokeTokens := func() error {
		if tokensRevoked {
			return nil
		}
		tokensRevoked = true
		var revokeErr error
		if revokeAmap != nil {
			if err := revokeAmap(); err != nil {
				revokeErr = errors.Join(revokeErr, fmt.Errorf("revoke amap execution token: %w", err))
			}
		}
		if revokeAgent != nil {
			if err := revokeAgent(); err != nil {
				revokeErr = errors.Join(revokeErr, fmt.Errorf("revoke agent execution token: %w", err))
			}
		}
		return revokeErr
	}
	defer func() {
		if revokeErr := revokeTokens(); revokeErr != nil {
			res = BashResult{}
			retErr = errors.Join(retErr, revokeErr)
		}
	}()

	if s.config.APIBaseURL != "" {
		envs["AETHER_API_URL"] = s.config.APIBaseURL
		var agentToken string
		agentToken, revokeAgent, err = s.execTokens.Issue(ctx, ExecGrant{
			Scope:  ScopeAgent,
			UserID: userID,
			CallID: req.CallID,
		}, tokenTTL)
		if err != nil {
			return BashResult{}, fmt.Errorf("issue agent execution token: %w", err)
		}
		envs["AETHER_EXEC_TOKEN"] = agentToken

		if _, amapErr := s.services.Load(services.Amap); amapErr == nil {
			var amapToken string
			amapToken, revokeAmap, err = s.execTokens.Issue(ctx, ExecGrant{
				Scope:  ScopeAmap,
				UserID: userID,
				CallID: req.CallID,
			}, tokenTTL)
			if err != nil {
				return BashResult{}, fmt.Errorf("issue amap execution token: %w", err)
			}
			envs["AMAP_TOKEN"] = amapToken
		}
	}

	// 4. 在沙箱端执行限流包装器；Go 侧超时留出宽限窗口让包装器优先按进程组强杀并回传头尾输出。
	wrapperBudget := timeout + bashTimeoutGrace
	cmdCtx, cmdCancel := context.WithTimeout(ctx, wrapperBudget)
	defer cmdCancel()

	handle, startErr := instance.Commands.Start(cmdCtx, bashRunnerScript,
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(cwd),
		e2b.WithCommandEnvs(envs),
		e2b.WithCommandTimeout(wrapperBudget),
		e2b.WithCommandRequestTimeout(wrapperBudget+15*time.Second),
	)
	if startErr != nil {
		if ctx.Err() != nil {
			return BashResult{}, ctx.Err()
		}
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			return BashResult{ExitCode: -1, TimedOut: true}, nil
		}
		return BashResult{}, fmt.Errorf("start bash command: %w", startErr)
	}

	cmdResult, waitErr := handle.Wait(cmdCtx)
	// 命令一结束立即撤销短期令牌，避免后续收图窗口内残留进程继续使用。
	if revokeErr := revokeTokens(); revokeErr != nil {
		if waitErr != nil {
			killErr := killCommand(ctx, handle)
			return BashResult{}, errors.Join(waitErr, killErr, revokeErr)
		}
		return BashResult{}, revokeErr
	}

	if waitErr != nil {
		killErr := killCommand(ctx, handle)
		if ctx.Err() != nil {
			return BashResult{}, errors.Join(ctx.Err(), killErr)
		}
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			if killErr != nil {
				return BashResult{}, killErr
			}
			return BashResult{ExitCode: -1, TimedOut: true}, nil
		}
		return BashResult{}, errors.Join(fmt.Errorf("wait bash command: %w", waitErr), killErr)
	}

	var envResp bashWrapperEnvelope
	if err := json.Unmarshal([]byte(cmdResult.Stdout), &envResp); err != nil {
		return BashResult{}, fmt.Errorf("decode bash wrapper output: %w", err)
	}
	bashRes := BashResult{
		ExitCode:        envResp.ExitCode,
		TimedOut:        envResp.TimedOut,
		Stdout:          envResp.Stdout,
		Stderr:          envResp.Stderr,
		StdoutTruncated: envResp.StdoutTruncated,
		StderrTruncated: envResp.StderrTruncated,
		StdoutSpillPath: envResp.StdoutSpillPath,
		StderrSpillPath: envResp.StderrSpillPath,
	}
	if bashRes.TimedOut || bashRes.ExitCode != 0 {
		return bashRes, nil
	}

	// 5. 仅在命令成功退出后经沙箱端 O_NOFOLLOW 探测并转存 $DISPLAY_DIR 预览图至当前用户私有 R2。
	collectCtx, collectCancel := context.WithTimeout(ctx, bashDisplayCollectBudget)
	defer collectCancel()
	stageDir := displayStagePrefix + runID
	defer func() {
		if rmErr := removeSandboxPath(ctx, instance, stageDir); rmErr != nil {
			res = BashResult{}
			retErr = errors.Join(retErr, fmt.Errorf("remove display staging directory: %w", rmErr))
		}
	}()

	artifacts, notes, err := s.collectDisplayDir(collectCtx, instance, userID, displayDir, stageDir, req.Display)
	if err != nil {
		return BashResult{}, err
	}
	bashRes.Display = artifacts
	bashRes.DisplayNotes = notes
	return bashRes, nil
}

// collectDisplayDir 在沙箱端按 O_NOFOLLOW 筛选最多 4 张 ≤ 20 MiB 真图片到私有暂存路径，再流式拉回并写入用户 R2。
func (s *Store) collectDisplayDir(ctx context.Context, instance *e2b.Sandbox, userID uuid.UUID, displayDir, stageDir string, caps DisplayCapabilities) ([]DisplayArtifact, []string, error) {
	allowImage := "0"
	if caps.Image {
		allowImage = "1"
	}
	probeRes, err := instance.Commands.Run(ctx, displayProbeScript,
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(workspaceRoot),
		e2b.WithCommandEnvs(map[string]string{
			"AETHER_DISPLAY_DIR":   displayDir,
			"AETHER_DISPLAY_STAGE": stageDir,
			"AETHER_ALLOW_IMAGE":   allowImage,
		}),
		e2b.WithCommandTimeout(bashDisplayOpTimeout),
		e2b.WithCommandRequestTimeout(bashDisplayOpTimeout+10*time.Second),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("probe display directory: %w", err)
	}

	var probe struct {
		Files []struct {
			Name      string `json:"name"`
			Path      string `json:"path"`
			StagePath string `json:"stage_path"`
			Size      int64  `json:"size"`
		} `json:"files"`
		Notes []string `json:"notes"`
	}
	if err := json.Unmarshal([]byte(probeRes.Stdout), &probe); err != nil {
		return nil, nil, fmt.Errorf("decode display probe output: %w", err)
	}
	if len(probe.Files) == 0 {
		return nil, probe.Notes, nil
	}

	artifacts := make([]DisplayArtifact, 0, len(probe.Files))
	notes := probe.Notes
	for _, item := range probe.Files {
		stream, err := instance.Files.ReadStream(ctx, item.StagePath,
			e2b.WithFileUser("user"),
			e2b.WithFileRequestTimeout(bashDisplayOpTimeout),
		)
		if err != nil {
			return nil, nil, fmt.Errorf("open staged display file %s: %w", item.Name, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(stream, storage.MaxImageBytes+1))
		closeErr := stream.Close()
		if readErr != nil || closeErr != nil {
			return nil, nil, fmt.Errorf("read staged display file %s: %w", item.Name, errors.Join(readErr, closeErr))
		}
		if len(data) == 0 || int64(len(data)) > storage.MaxImageBytes {
			notes = append(notes, fmt.Sprintf("skipped %s: image size out of bounds", item.Name))
			continue
		}
		sniffed := http.DetectContentType(data)
		if _, ok := storage.ImageExtension(sniffed); !ok {
			notes = append(notes, fmt.Sprintf("skipped %s: unsupported display format (%s)", item.Name, sniffed))
			continue
		}
		stored, putErr := s.storage.Put(ctx, userID, storage.CleanFileName(item.Name), data)
		if putErr != nil {
			return nil, nil, fmt.Errorf("store display image %s: %w", item.Name, putErr)
		}
		artifacts = append(artifacts, DisplayArtifact{
			Name:       stored.Name,
			Path:       item.Path,
			MIMEType:   stored.MIMEType,
			Size:       stored.Size,
			StorageURL: stored.StorageURL,
		})
	}
	return artifacts, notes, nil
}

// killCommand 在脱离父上下文取消的短超时内尝试向远端包装器进程发送 SIGKILL。
func killCommand(ctx context.Context, handle *e2b.CommandHandle) error {
	killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bashKillTimeout)
	defer cancel()
	if _, err := handle.Kill(killCtx); err != nil {
		return fmt.Errorf("kill bash command pid %d: %w", handle.PID(), err)
	}
	return nil
}

// removeSandboxPath 在脱离父上下文取消的短超时内清理临时沙箱目录，忽略目标本就不存在的情况。
func removeSandboxPath(ctx context.Context, instance *e2b.Sandbox, targetPath string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bashDisplayCleanupBudget)
	defer cancel()
	if err := instance.Files.Remove(cleanupCtx, targetPath,
		e2b.WithFileUser("user"),
		e2b.WithFileRequestTimeout(bashDisplayCleanupBudget),
	); err != nil {
		var notFound *e2b.FileNotFoundError
		if errors.As(err, &notFound) {
			return nil
		}
		return err
	}
	return nil
}
