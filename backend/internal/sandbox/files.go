// 本文件负责聊天与沙箱 /mnt/workspace 的双向文件流转：经以 UID 1000 运行的 aiod /v2/fs/* 接口流式导入与导出，避免 E2B envd (root) 触发 NFS root_squash 权限报错。

package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
)

const (
	workspaceRoot     = "/mnt/workspace"
	maxAIOErrorBytes  = 4096
)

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

// aioMakeDir 经 aiod 创建缺失的父目录（mkdir -p 语义），目录已存在时幂等成功。
func aioMakeDir(ctx context.Context, client *http.Client, baseURL, dirPath string) error {
	payload, err := json.Marshal(map[string]any{"path": dirPath, "parents": true})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v2/fs/mkdir", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", response.StatusCode, readAIOErrorDetail(response.Body, response.StatusCode))
	}
	return nil
}

// aioUploadStream 用零缓冲 io.Pipe 将输入流打包成 multipart/form-data 边读边发给 aiod，保持 O(1) 内存占用且退出时绝不泄漏生产者协程。
func aioUploadStream(ctx context.Context, client *http.Client, baseURL, targetPath string, body io.Reader) error {
	pipeReader, pipeWriter := io.Pipe()
	writer := multipart.NewWriter(pipeWriter)
	contentType := writer.FormDataContentType()

	done := make(chan error, 1)
	go func() {
		var writeErr error
		defer func() {
			_ = pipeWriter.CloseWithError(writeErr)
			done <- writeErr
		}()
		// 先写入 path 字段再流式写入 file 字段，使 aiod 在落盘 .part 临时文件前即可确定目标目录。
		if writeErr = writer.WriteField("path", targetPath); writeErr != nil {
			return
		}
		part, err := writer.CreateFormFile("file", path.Base(targetPath))
		if err != nil {
			writeErr = err
			return
		}
		if _, writeErr = io.Copy(part, body); writeErr != nil {
			return
		}
		writeErr = writer.Close()
	}()

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v2/fs/upload", pipeReader)
	if err != nil {
		_ = pipeReader.Close()
		<-done
		return err
	}
	request.Header.Set("Content-Type", contentType)

	response, reqErr := client.Do(request)
	// 无论 HTTP 请求正常结束还是提前失败，都立即关闭读端以唤醒可能阻塞在 pipeWriter.Write 的生产者。
	_ = pipeReader.Close()
	copyErr := <-done
	if reqErr != nil {
		if copyErr != nil && !errors.Is(copyErr, io.ErrClosedPipe) {
			return errors.Join(reqErr, copyErr)
		}
		return reqErr
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", response.StatusCode, readAIOErrorDetail(response.Body, response.StatusCode))
	}
	if copyErr != nil {
		return copyErr
	}
	return nil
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

// ImportFile 将当前用户的聊天图片或文件从私有 OSS 流式写入 /mnt/workspace 下的指定路径，路径与归属校验先于实例唤醒。
func (s *Store) ImportFile(ctx context.Context, userID uuid.UUID, rawSource, rawPath string) (summary string, err error) {
	source := strings.TrimSpace(rawSource)
	if !storage.OwnedFileReference(source, userID) && !storage.OwnedReference(source, userID) {
		return "Error: source must be an oss:// attachment reference belonging to this user", nil
	}
	targetPath, err := cleanWorkspacePath(rawPath)
	if err != nil {
		return "Error: " + err.Error(), nil
	}
	if err := s.requireNotControlled(ctx, userID); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, token, err := s.ensure(ctx, userID)
	if err != nil {
		return "", err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after importing file: %w", timeoutErr))
		}
	}()
	baseURL := "https://" + instance.GetHost(18091)
	client := aioFileClient(token, instance.TrafficAccessToken())
	// 若目标位于子目录，先按 mkdir -p 语义确保父目录存在，模型无需提前单独建目录。
	if parentDir := path.Dir(targetPath); parentDir != workspaceRoot {
		if err := aioMakeDir(ctx, client, baseURL, parentDir); err != nil {
			return "", fmt.Errorf("create workspace directory %s: %w", parentDir, err)
		}
	}
	// 等沙箱就绪后再打开 OSS 读取流，直接将对象字节流式推入工作区，不在宿主机落临时文件或整块读入内存。
	stream, err := s.storage.OpenObject(ctx, source)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	if err := aioUploadStream(ctx, client, baseURL, targetPath, stream); err != nil {
		return "", fmt.Errorf("write %s to %s: %w", source, targetPath, err)
	}
	return fmt.Sprintf("Imported %s to %s.", source, targetPath), nil
}

// SendFile 从 /mnt/workspace 读取指定文件并存入私有 OSS：20 MiB 以内支持格式图片作为预览图发送，其余作为可下载文件发送。
// 返回给模型的文本摘要与写入聊天记录的可见 parts 一并返回。
func (s *Store) SendFile(ctx context.Context, userID uuid.UUID, rawPath string) (summary string, chatParts json.RawMessage, err error) {
	targetPath, err := cleanWorkspacePath(rawPath)
	if err != nil {
		return "Error: " + err.Error(), nil, nil
	}
	if err := s.requireNotControlled(ctx, userID); err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, token, err := s.ensure(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after sending file: %w", timeoutErr))
		}
	}()

	baseURL := "https://" + instance.GetHost(18091)
	client := aioFileClient(token, instance.TrafficAccessToken())
	stream, contentLength, toolErr, err := aioDownloadStream(ctx, client, baseURL, targetPath)
	if err != nil || toolErr != "" {
		return toolErr, nil, err
	}
	defer stream.Close()

	if contentLength == 0 {
		return fmt.Sprintf("Error: %s is empty", targetPath), nil, nil
	}
	if contentLength < 0 {
		return "", nil, fmt.Errorf("download %s: missing Content-Length header", targetPath)
	}
	if contentLength > storage.MaxFileBytes {
		return fmt.Sprintf("Error: %s is %d bytes, exceeding the 50 MiB limit", targetPath, contentLength), nil, nil
	}

	fileName := storage.CleanFileName(path.Base(targetPath))
	// 20 MiB 以内先嗅探前 512 字节确认是否为受支持的聊天图片：是则读入完整字节发预览气泡，否则保持流式发普通文件卡片，避免把大 PDF/ZIP 整块读入内存。
	var uploadBody io.Reader = stream
	var sniffedMIME string
	if contentLength <= storage.MaxImageBytes {
		var header [512]byte
		n, readErr := io.ReadFull(stream, header[:])
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return "", nil, fmt.Errorf("read %s header: %w", targetPath, readErr)
		}
		prefix := header[:n]
		if _, validErr := storage.ValidateBytes(prefix); validErr == nil {
			var buf bytes.Buffer
			buf.Grow(int(contentLength))
			buf.Write(prefix)
			if readErr == nil {
				if _, copyErr := io.Copy(&buf, io.LimitReader(stream, storage.MaxImageBytes+1-int64(n))); copyErr != nil {
					return "", nil, fmt.Errorf("read %s bytes: %w", targetPath, copyErr)
				}
			}
			data := buf.Bytes()
			if int64(len(data)) <= storage.MaxImageBytes {
				storedImage, putErr := s.storage.Put(ctx, userID, fileName, data)
				if putErr != nil {
					return "", nil, putErr
				}
				storedImage.URL = ""
				partsJSON, marshalErr := json.Marshal([]map[string]any{{"type": "image", "image": storedImage}})
				if marshalErr != nil {
					return "", nil, marshalErr
				}
				return fmt.Sprintf("Sent image %s (%d bytes) from %s to the user in chat.", storedImage.Name, storedImage.Size, targetPath), partsJSON, nil
			}
			uploadBody = io.MultiReader(bytes.NewReader(data), stream)
		} else {
			uploadBody = io.MultiReader(bytes.NewReader(prefix), stream)
			sniffedMIME = http.DetectContentType(prefix)
		}
	}

	detectedMIME := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName)))
	if detectedMIME == "" {
		if sniffedMIME != "" {
			detectedMIME = sniffedMIME
		} else {
			detectedMIME = "application/octet-stream"
		}
	}
	storedFile, err := s.storage.PutFile(ctx, userID, fileName, detectedMIME, uploadBody, contentLength)
	if err != nil {
		return "", nil, err
	}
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
	if err := s.requireNotControlled(ctx, userID); err != nil {
		return "", nil, "", err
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
