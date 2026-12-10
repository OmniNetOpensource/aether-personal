// 本文件负责聊天与沙箱 /mnt/workspace 的双向文件流转：ImportFile 与 SendFile 经 UID 1000 进程配合 R2 预签名链接直连传输，绕开 FC 网关 32 MiB 请求体上限；ReadImage 与 ReadWorkspaceFile 经 aiod 读取受限字节。

package sandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/google/uuid"
)

const (
	workspaceRoot          = "/mnt/workspace"
	maxAIOErrorBytes       = 4096
	transferPresignTTL     = 5 * time.Minute
	transferCommandTimeout = 220 * time.Second
	transferRequestTimeout = 230 * time.Second
	probeCommandTimeout    = 30 * time.Second
	probeRequestTimeout    = 40 * time.Second
)

// workspaceImportScript 在沙箱内以 UID 1000 从 R2 预签名链接流式下载到同目录临时文件并原子替换目标，URL 与路径均由环境变量传入。
const workspaceImportScript = `set -eu
if [ -d "$AETHER_TRANSFER_PATH" ]; then
	echo "target path is a directory" >&2
	exit 2
fi
dir=$(dirname -- "$AETHER_TRANSFER_PATH")
mkdir -p -- "$dir"
tmp=$(mktemp "$dir/.aether-import-XXXXXX.part")
trap 'rm -f -- "$tmp"' EXIT
curl --fail --silent --show-error --max-redirs 0 --connect-timeout 15 --output "$tmp" --config - <<EOF
url = "$AETHER_TRANSFER_URL"
EOF
mv -fT -- "$tmp" "$AETHER_TRANSFER_PATH"
`

// workspaceProbeScript 在沙箱内检查目标路径的文件类型、字节长度并读取前 512 字节用于后端 MIME 魔数识别。
const workspaceProbeScript = `python3 - <<'PY'
import base64, errno, json, os, stat, sys
p = os.environ["AETHER_TRANSFER_PATH"]
try:
    st = os.stat(p)
except OSError as e:
    if e.errno == errno.ENOENT:
        print(json.dumps({"status": "not_found"}))
    elif e.errno in (errno.EACCES, errno.EPERM):
        print(json.dumps({"status": "permission_denied"}))
    else:
        print(json.dumps({"status": "error", "detail": str(e)}))
    sys.exit(0)
if not stat.S_ISREG(st.st_mode):
    print(json.dumps({"status": "not_file"}))
    sys.exit(0)
head = b""
if st.st_size > 0:
    try:
        with open(p, "rb") as f:
            head = f.read(512)
    except OSError as e:
        if e.errno in (errno.EACCES, errno.EPERM):
            print(json.dumps({"status": "permission_denied"}))
        else:
            print(json.dumps({"status": "error", "detail": str(e)}))
        sys.exit(0)
print(json.dumps({"status": "ok", "size": st.st_size, "head_b64": base64.b64encode(head).decode("ascii")}))
PY`

// workspaceUploadScript 在沙箱内调用 curl 将工作区文件以 O(1) 内存流式 PUT 直传 R2，禁止重定向防止签名头外泄。
const workspaceUploadScript = `python3 - <<'PY'
import json, os, subprocess, sys
headers = json.loads(os.environ["AETHER_UPLOAD_HEADERS"])
cmd = [
    "curl", "--fail", "--silent", "--show-error",
    "--max-redirs", "0", "--connect-timeout", "15",
    "-X", "PUT", "--upload-file", os.environ["AETHER_TRANSFER_PATH"],
    "-H", "Expect:",
]
for k, v in headers.items():
    cmd.extend(["-H", f"{k}: {v}"])
cmd.extend(["--config", "-"])
config = f'url = {json.dumps(os.environ["AETHER_TRANSFER_URL"])}\n'
sys.exit(subprocess.run(cmd, input=config, text=True).returncode)
PY`

// cleanWorkspacePath 校验模型给出的工作区绝对路径，拒绝跳出 /mnt/workspace 的路径穿越。
func cleanWorkspacePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("path must be an absolute path inside /mnt/workspace")
	}
	cleaned := path.Clean(trimmed)
	if cleaned == workspaceRoot || !strings.HasPrefix(cleaned, workspaceRoot+"/") {
		return "", fmt.Errorf("path must point to a file inside /mnt/workspace")
	}
	return cleaned, nil
}

// redactTransferError 清除沙箱传输报错中可能带出的预签名链接，防止临时凭证进入日志或模型上下文。
func redactTransferError(text string, secrets ...string) string {
	cleaned := text
	for _, secret := range secrets {
		if secret != "" {
			cleaned = strings.ReplaceAll(cleaned, secret, "<redacted>")
		}
	}
	return cleaned
}

// aioFileClient 复用 authenticatedTransport 携带 FC 流量令牌与 AIO 令牌，并禁止重定向防止凭证泄露。
func aioFileClient(token, traffic string) *http.Client {
	return &http.Client{
		Transport:     authenticatedTransport{token: token, traffic: traffic},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// readAIOErrorDetail 有限度地读取 aiod 错误响应并优先提取 JSON 错误文案，避免异常长响应占满内存或上下文。
func readAIOErrorDetail(body io.Reader, statusCode int) string {
	raw, _ := io.ReadAll(io.LimitReader(body, maxAIOErrorBytes))
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return fmt.Sprintf("HTTP %d", statusCode)
	}
	var envelope struct {
		Message string `json:"message"`
		Error   string `json:"error"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		for _, candidate := range []string{envelope.Message, envelope.Error, envelope.Detail} {
			if text := strings.TrimSpace(candidate); text != "" {
				return text
			}
		}
	}
	return trimmed
}

// aioDownloadStream 经 aiod 打开工作区文件的只读字节流：4xx 转为模型可读的工具错误，5xx 与网络故障作为系统错误向上抛出。
func aioDownloadStream(ctx context.Context, client *http.Client, baseURL, targetPath string) (io.ReadCloser, int64, string, error) {
	endpoint := baseURL + "/v2/fs/download?path=" + url.QueryEscape(targetPath)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, 0, "", err
	}
	if response.StatusCode != http.StatusOK {
		detail := readAIOErrorDetail(response.Body, response.StatusCode)
		_ = response.Body.Close()
		if response.StatusCode >= 400 && response.StatusCode < 500 {
			return nil, 0, fmt.Sprintf("Error: cannot read %s: %s", targetPath, detail), nil
		}
		return nil, 0, "", fmt.Errorf("download %s: HTTP %d: %s", targetPath, response.StatusCode, detail)
	}
	return response.Body, response.ContentLength, "", nil
}

// workspaceFileProbe 保存沙箱内单个文件的体积与头部魔数字节，供 SendFile 决策走图片预览还是普通文件直传。
type workspaceFileProbe struct {
	size int64
	head []byte
}

// probeWorkspaceFile 在沙箱内以 UID 1000 探查目标文件状态与前 512 字节，缺失、目录或权限问题转为模型可读工具错误。
func probeWorkspaceFile(ctx context.Context, instance *e2b.Sandbox, targetPath string) (workspaceFileProbe, string, error) {
	result, err := instance.Commands.Run(ctx, workspaceProbeScript,
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(workspaceRoot),
		e2b.WithCommandEnv("AETHER_TRANSFER_PATH", targetPath),
		e2b.WithCommandTimeout(probeCommandTimeout),
		e2b.WithCommandRequestTimeout(probeRequestTimeout),
	)
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) {
			return workspaceFileProbe{}, "", fmt.Errorf("probe %s: %s", targetPath, formatCommandExit(exitErr.Result))
		}
		return workspaceFileProbe{}, "", fmt.Errorf("probe %s: %w", targetPath, err)
	}
	var payload struct {
		Status  string `json:"status"`
		Size    int64  `json:"size"`
		HeadB64 string `json:"head_b64"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(result.Stdout)), &payload); err != nil {
		return workspaceFileProbe{}, "", fmt.Errorf("parse probe output for %s: %w", targetPath, err)
	}
	switch payload.Status {
	case "ok":
		head, err := base64.StdEncoding.DecodeString(payload.HeadB64)
		if err != nil {
			return workspaceFileProbe{}, "", fmt.Errorf("decode header for %s: %w", targetPath, err)
		}
		return workspaceFileProbe{size: payload.Size, head: head}, "", nil
	case "not_found":
		return workspaceFileProbe{}, fmt.Sprintf("Error: cannot read %s: file does not exist", targetPath), nil
	case "not_file":
		return workspaceFileProbe{}, fmt.Sprintf("Error: cannot read %s: path is not a regular file", targetPath), nil
	case "permission_denied":
		return workspaceFileProbe{}, fmt.Sprintf("Error: cannot read %s: permission denied", targetPath), nil
	default:
		return workspaceFileProbe{}, fmt.Sprintf("Error: cannot read %s: %s", targetPath, payload.Detail), nil
	}
}

// uploadWorkspaceFileToR2 通过沙箱内 UID 1000 的 curl 进程将工作区文件按预签名 PUT 链接直传 R2。
func uploadWorkspaceFileToR2(ctx context.Context, instance *e2b.Sandbox, targetPath, uploadURL string, headers map[string]string) error {
	encodedHeaders, err := json.Marshal(headers)
	if err != nil {
		return err
	}
	_, err = instance.Commands.Run(ctx, workspaceUploadScript,
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(workspaceRoot),
		e2b.WithCommandEnvs(map[string]string{
			"AETHER_TRANSFER_PATH":  targetPath,
			"AETHER_TRANSFER_URL":   uploadURL,
			"AETHER_UPLOAD_HEADERS": string(encodedHeaders),
		}),
		e2b.WithCommandTimeout(transferCommandTimeout),
		e2b.WithCommandRequestTimeout(transferRequestTimeout),
	)
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("upload %s to R2: %s", targetPath, redactTransferError(formatCommandExit(exitErr.Result), uploadURL))
		}
		return fmt.Errorf("upload %s to R2: %s", targetPath, redactTransferError(err.Error(), uploadURL))
	}
	return nil
}

// ImportFile 将当前用户的聊天图片或文件经短时效 R2 预签名链接直接拉入 /mnt/workspace，路径、归属与签名先于实例唤醒。
func (s *Store) ImportFile(ctx context.Context, userID uuid.UUID, rawSource, rawPath string) (summary string, err error) {
	source := strings.TrimSpace(rawSource)
	if !storage.OwnedFileReference(source, userID) && !storage.OwnedReference(source, userID) {
		return "Error: source must be an oss:// attachment reference belonging to this user", nil
	}
	targetPath, err := cleanWorkspacePath(rawPath)
	if err != nil {
		return "Error: " + err.Error(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	downloadURL, err := s.storage.PresignObjectRead(ctx, source, transferPresignTTL)
	if err != nil {
		return "", err
	}
	instance, _, err := s.ensure(ctx, userID)
	if err != nil {
		return "", err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after importing file: %w", timeoutErr))
		}
	}()
	_, err = instance.Commands.Run(ctx, workspaceImportScript,
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd(workspaceRoot),
		e2b.WithCommandEnvs(map[string]string{
			"AETHER_TRANSFER_PATH": targetPath,
			"AETHER_TRANSFER_URL":  downloadURL,
		}),
		e2b.WithCommandTimeout(transferCommandTimeout),
		e2b.WithCommandRequestTimeout(transferRequestTimeout),
	)
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("write %s to %s: %s", source, targetPath, redactTransferError(formatCommandExit(exitErr.Result), downloadURL))
		}
		return "", fmt.Errorf("write %s to %s: %s", source, targetPath, redactTransferError(err.Error(), downloadURL))
	}
	return fmt.Sprintf("Imported %s to %s.", source, targetPath), nil
}

// SendFile 探查 /mnt/workspace 指定文件并经 R2 预签名直传：20 MiB 以内受支持图片作为预览图发送，其余作为可下载文件发送。
// 返回给模型的文本摘要与写入聊天记录的可见 parts 一并返回。
func (s *Store) SendFile(ctx context.Context, userID uuid.UUID, rawPath string) (summary string, chatParts json.RawMessage, err error) {
	targetPath, err := cleanWorkspacePath(rawPath)
	if err != nil {
		return "Error: " + err.Error(), nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, _, err := s.ensure(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after sending file: %w", timeoutErr))
		}
	}()

	probe, toolErr, err := probeWorkspaceFile(ctx, instance, targetPath)
	if err != nil || toolErr != "" {
		return toolErr, nil, err
	}
	if probe.size == 0 {
		return fmt.Sprintf("Error: %s is empty", targetPath), nil, nil
	}
	if probe.size > storage.MaxFileBytes {
		return fmt.Sprintf("Error: %s is %d bytes, exceeding the 50 MiB limit", targetPath, probe.size), nil, nil
	}

	fileName := storage.CleanFileName(path.Base(targetPath))
	// 20 MiB 以内按真实文件头魔数识别受支持图片，命中则走图片直传并发聊天预览气泡。
	if probe.size <= storage.MaxImageBytes {
		if imageMIME, validErr := storage.ValidateBytes(probe.head); validErr == nil {
			presigned, presignErr := s.storage.PresignImageUpload(ctx, userID, fileName, imageMIME, probe.size)
			if presignErr != nil {
				return "", nil, presignErr
			}
			if uploadErr := uploadWorkspaceFileToR2(ctx, instance, targetPath, presigned.UploadURL, presigned.UploadHeaders); uploadErr != nil {
				return "", nil, uploadErr
			}
			storedImage := storage.Image{
				Name:       presigned.Attachment.Name,
				StorageURL: presigned.Attachment.StorageURL,
				Size:       int(presigned.Attachment.Size),
				MIMEType:   presigned.Attachment.MIMEType,
			}
			partsJSON, marshalErr := json.Marshal([]map[string]any{{"type": "image", "image": storedImage}})
			if marshalErr != nil {
				return "", nil, marshalErr
			}
			return fmt.Sprintf("Sent image %s (%d bytes) from %s to the user in chat.", storedImage.Name, storedImage.Size, targetPath), partsJSON, nil
		}
	}

	detectedMIME := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName)))
	if detectedMIME == "" {
		if sniffed := http.DetectContentType(probe.head); sniffed != "" {
			detectedMIME = sniffed
		} else {
			detectedMIME = "application/octet-stream"
		}
	}
	presigned, err := s.storage.PresignFileUpload(ctx, userID, fileName, detectedMIME, probe.size)
	if err != nil {
		return "", nil, err
	}
	if err := uploadWorkspaceFileToR2(ctx, instance, targetPath, presigned.UploadURL, presigned.UploadHeaders); err != nil {
		return "", nil, err
	}
	storedFile := presigned.Attachment
	storedFile.URL = ""
	partsJSON, err := json.Marshal([]map[string]any{{"type": "file", "file": storedFile}})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Sent file %s (%d bytes) from %s to the user in chat.", storedFile.Name, storedFile.Size, targetPath), partsJSON, nil
}

// readWorkspaceBytes 从 /mnt/workspace 流式读取单个受限大小的文件字节，供只读图片检查与后端音频转写共用。
func (s *Store) readWorkspaceBytes(ctx context.Context, userID uuid.UUID, rawPath string, maxBytes int64, limitLabel string) (targetPath string, data []byte, toolErr string, err error) {
	targetPath, err = cleanWorkspacePath(rawPath)
	if err != nil {
		return "", nil, "Error: " + err.Error(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, token, err := s.ensure(ctx, userID)
	if err != nil {
		return "", nil, "", err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after reading workspace file: %w", timeoutErr))
		}
	}()

	baseURL := "https://" + instance.GetHost(18091)
	client := aioFileClient(token, instance.TrafficAccessToken())
	stream, contentLength, dlToolErr, err := aioDownloadStream(ctx, client, baseURL, targetPath)
	if err != nil || dlToolErr != "" {
		return targetPath, nil, dlToolErr, err
	}
	defer stream.Close()

	if contentLength == 0 {
		return targetPath, nil, fmt.Sprintf("Error: %s is empty", targetPath), nil
	}
	if contentLength > maxBytes {
		return targetPath, nil, fmt.Sprintf("Error: %s is %d bytes, exceeding the %s limit", targetPath, contentLength, limitLabel), nil
	}

	data, readErr := io.ReadAll(io.LimitReader(stream, maxBytes+1))
	if readErr != nil {
		return targetPath, nil, "", fmt.Errorf("read %s bytes: %w", targetPath, readErr)
	}
	if len(data) == 0 {
		return targetPath, nil, fmt.Sprintf("Error: %s is empty", targetPath), nil
	}
	if int64(len(data)) > maxBytes {
		return targetPath, nil, fmt.Sprintf("Error: %s exceeds the %s limit", targetPath, limitLabel), nil
	}
	return targetPath, data, "", nil
}

// ReadWorkspaceFile 读取 /mnt/workspace 内不超过 maxBytes 的原始文件字节，供服务端工具（如音频转写）直接消费。
func (s *Store) ReadWorkspaceFile(ctx context.Context, userID uuid.UUID, rawPath string, maxBytes int64, limitLabel string) (string, []byte, string, error) {
	return s.readWorkspaceBytes(ctx, userID, rawPath, maxBytes, limitLabel)
}

// ReadImage 从 /mnt/workspace 读取单张图片写入私有 OSS，返回文本摘要与 oss:// 多模态引用供模型自身视觉检查（不发送给用户）。
func (s *Store) ReadImage(ctx context.Context, userID uuid.UUID, rawPath string) (string, error) {
	targetPath, data, toolErr, err := s.readWorkspaceBytes(ctx, userID, rawPath, storage.MaxImageBytes, "20 MiB image")
	if err != nil || toolErr != "" {
		return toolErr, err
	}
	fileName := storage.CleanFileName(path.Base(targetPath))
	storedImage, putErr := s.storage.Put(ctx, userID, fileName, data)
	if putErr != nil {
		return "", putErr
	}
	encoded, marshalErr := json.Marshal([]any{
		map[string]string{"type": "text", "text": fmt.Sprintf("Image %s from %s. MIME %s, %d bytes.", storedImage.Name, targetPath, storedImage.MIMEType, storedImage.Size)},
		map[string]any{"type": "image_url", "image_url": map[string]string{"url": storedImage.StorageURL}},
	})
	return string(encoded), marshalErr
}
