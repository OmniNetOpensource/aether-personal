// 本文件通过 //go:embed 懒同步 browser_bridge.cjs 到沙箱 /tmp 并经 CDP 操控用户 Chrome：支持快照、导航、标签页、点击、批量填表与加密凭据域名校验直填。

package sandbox

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

//go:embed browser_bridge.cjs
var browserBridgeScript []byte

// browserBridgePath 按脚本内容摘要定址，后端升级时自然切到新路径，避免旧脚本残留。
var browserBridgePath = func() string {
	sum := sha256.Sum256(browserBridgeScript)
	return "/tmp/aether-browser-bridge-" + hex.EncodeToString(sum[:4]) + ".cjs"
}()

// BrowserFormField 描述 browser_fill_form 中的单个表单字段：普通值或引用已保存加密凭据（由后端解密并附带域名边界）。
type BrowserFormField struct {
	Ref             string `json:"ref"`
	Value           string `json:"value,omitempty"`
	Checked         *bool  `json:"checked,omitempty"`
	Slowly          bool   `json:"slowly,omitempty"`
	CredentialID    string `json:"credential_id,omitempty"`
	CredentialField string `json:"credential_field,omitempty"`
}

// BrowserRequest 描述 computer_use 转发给沙箱 Chrome CDP 桥接脚本的结构化动作参数。
type BrowserRequest struct {
	Action            string             `json:"action"`
	URL               string             `json:"url,omitempty"`
	Ref               string             `json:"ref,omitempty"`
	TabAction         string             `json:"tab_action,omitempty"`
	TabIndex          *int               `json:"tab_index,omitempty"`
	IncludeScreenshot bool               `json:"include_screenshot,omitempty"`
	Fields            []BrowserFormField `json:"fields,omitempty"`
	SubmitRef         string             `json:"submit_ref,omitempty"`
	PressEnter        bool               `json:"press_enter,omitempty"`
}

// bridgeFormField 是发往沙箱脚本的内部字段载荷：已保存凭据在此展开为域名边界与临时明文，绝不回写到模型上下文或日志。
type bridgeFormField struct {
	Ref             string `json:"ref"`
	Value           string `json:"value,omitempty"`
	Checked         *bool  `json:"checked,omitempty"`
	Slowly          bool   `json:"slowly,omitempty"`
	CredentialSite  string `json:"credential_site,omitempty"`
	CredentialField string `json:"credential_field,omitempty"`
	SecretValue     string `json:"secret_value,omitempty"`
}

// bridgeRequest 是经进程环境变量传入 browser_bridge.cjs 的完整载荷。
type bridgeRequest struct {
	Action            string            `json:"action"`
	URL               string            `json:"url,omitempty"`
	Ref               string            `json:"ref,omitempty"`
	TabAction         string            `json:"tab_action,omitempty"`
	TabIndex          *int              `json:"tab_index,omitempty"`
	IncludeScreenshot bool              `json:"include_screenshot,omitempty"`
	Fields            []bridgeFormField `json:"fields,omitempty"`
	SubmitRef         string            `json:"submit_ref,omitempty"`
	PressEnter        bool              `json:"press_enter,omitempty"`
}

// bridgeResponse 是 browser_bridge.cjs 写到 stdout 的结构化结果。
type bridgeResponse struct {
	OK               bool   `json:"ok"`
	Text             string `json:"text"`
	Error            string `json:"error"`
	ScreenshotBase64 string `json:"screenshot_base64"`
}

// ensureBrowserBridge 仅在当前进程首次访问某沙箱实例时把桥接脚本写入 /tmp，后续调用零额外上传开销。
func (s *Store) ensureBrowserBridge(ctx context.Context, instance *e2b.Sandbox, force bool) error {
	sandboxID := instance.SandboxID()
	if !force {
		if _, ready := s.bridgeReady.Load(sandboxID); ready {
			return nil
		}
	}
	if _, err := instance.Files.WriteBytes(ctx, browserBridgePath, browserBridgeScript,
		e2b.WithFileUser("user"),
		e2b.WithFileRequestTimeout(15*time.Second),
	); err != nil {
		return fmt.Errorf("write browser bridge script: %w", err)
	}
	s.bridgeReady.Store(sandboxID, struct{}{})
	return nil
}

// resolveBridgeFields 将 browser_fill_form 中的 credential_id 在后端解密展开，返回可直接发往沙箱的载荷；凭据不存在时返回模型可读错误。
func (s *Store) resolveBridgeFields(ctx context.Context, userID uuid.UUID, fields []BrowserFormField) ([]bridgeFormField, string, error) {
	resolved := make([]bridgeFormField, 0, len(fields))
	// 同一次填表通常同时填同一条凭据的 username 和 password，按 ID 缓存避免重复查库。
	credCache := map[uuid.UUID]database.UserCredential{}
	for _, field := range fields {
		if field.CredentialID == "" {
			resolved = append(resolved, bridgeFormField{
				Ref:     field.Ref,
				Value:   field.Value,
				Checked: field.Checked,
				Slowly:  field.Slowly,
			})
			continue
		}
		credID, err := uuid.Parse(field.CredentialID)
		if err != nil {
			return nil, fmt.Sprintf("Error: invalid credential_id %q for ref %s", field.CredentialID, field.Ref), nil
		}
		credential, cached := credCache[credID]
		if !cached {
			credential, err = s.queries.GetUserCredential(ctx, database.GetUserCredentialParams{
				ID:     credID,
				UserID: userID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Sprintf("Error: credential %s not found; it may have been deleted.", credID), nil
			}
			if err != nil {
				return nil, "", fmt.Errorf("load user credential: %w", err)
			}
			credCache[credID] = credential
		}

		secretValue := credential.Username
		if field.CredentialField == "password" {
			secretValue, err = s.services.DecryptSecret(services.CredentialSecretPurpose(userID, credential.ID), credential.PasswordCiphertext)
			if err != nil {
				return nil, "", fmt.Errorf("decrypt user credential: %w", err)
			}
		}
		resolved = append(resolved, bridgeFormField{
			Ref:             field.Ref,
			Slowly:          field.Slowly,
			CredentialSite:  credential.Site,
			CredentialField: field.CredentialField,
			SecretValue:     secretValue,
		})
	}
	return resolved, "", nil
}

// BrowserAction 在用户沙箱的持久化 Chrome 上执行单个浏览器语义动作，并按需把附带截图存入私有 R2 返回多模态块。
func (s *Store) BrowserAction(ctx context.Context, userID uuid.UUID, req BrowserRequest) (output string, err error) {
	var resolvedFields []bridgeFormField
	if len(req.Fields) > 0 {
		var toolErr string
		resolvedFields, toolErr, err = s.resolveBridgeFields(ctx, userID, req.Fields)
		if err != nil || toolErr != "" {
			return toolErr, err
		}
	}

	payload, err := json.Marshal(bridgeRequest{
		Action:            req.Action,
		URL:               req.URL,
		Ref:               req.Ref,
		TabAction:         req.TabAction,
		TabIndex:          req.TabIndex,
		IncludeScreenshot: req.IncludeScreenshot,
		Fields:            resolvedFields,
		SubmitRef:         req.SubmitRef,
		PressEnter:        req.PressEnter,
	})
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, _, err := s.ensure(ctx, userID)
	if err != nil {
		return "", err
	}
	defer func() {
		if timeoutErr := s.resetIdleTimeout(ctx, userID, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after browser action: %w", timeoutErr))
		}
	}()

	runBridge := func(forceUpload bool) (e2b.CommandResult, error) {
		if err := s.ensureBrowserBridge(ctx, instance, forceUpload); err != nil {
			return e2b.CommandResult{}, err
		}
		return instance.Commands.Run(ctx, "node "+browserBridgePath,
			e2b.WithCommandUser("user"),
			e2b.WithCommandCwd("/mnt/workspace"),
			e2b.WithCommandEnv("AETHER_BROWSER_REQ", string(payload)),
			e2b.WithCommandTimeout(90*time.Second),
			e2b.WithCommandRequestTimeout(95*time.Second),
		)
	}

	result, err := runBridge(false)
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) && strings.Contains(exitErr.Result.Stderr, "MODULE_NOT_FOUND") && strings.Contains(exitErr.Result.Stderr, browserBridgePath) {
			s.bridgeReady.Delete(instance.SandboxID())
			result, err = runBridge(true)
		}
	}
	if err != nil {
		var exitErr *e2b.CommandExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("browser bridge failed: %s", formatCommandExit(exitErr.Result))
		}
		return "", fmt.Errorf("run browser bridge: %w", err)
	}

	var response bridgeResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(result.Stdout)), &response); err != nil {
		return "", fmt.Errorf("decode browser bridge output: %w (stderr=%s)", err, strings.TrimSpace(result.Stderr))
	}
	if !response.OK {
		msg := strings.TrimSpace(response.Error)
		if msg == "" {
			msg = "browser action failed"
		}
		return "Error: " + msg, nil
	}

	if response.ScreenshotBase64 != "" {
		imgBytes, err := base64.StdEncoding.DecodeString(response.ScreenshotBase64)
		if err != nil {
			return "", fmt.Errorf("decode browser screenshot: %w", err)
		}
		stored, err := s.storage.Put(ctx, userID, "browser-screenshot.jpg", imgBytes)
		if err != nil {
			return "", fmt.Errorf("save browser screenshot: %w", err)
		}
		encoded, err := json.Marshal([]any{
			map[string]string{"type": "text", "text": response.Text},
			map[string]any{"type": "image_url", "image_url": map[string]string{"url": stored.StorageURL}},
		})
		return string(encoded), err
	}

	return response.Text, nil
}
