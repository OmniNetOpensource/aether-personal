// 本文件通过沙箱内的 agent-browser CLI 注入已保存加密凭据：后端解密并强制校验页面域名与密码框类型，明文密码通过进程环境变量传递，绝不进入模型上下文、bash 历史或日志。

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	e2b "github.com/aliyun-fc/e2b-go-sdk"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BrowserCredentialFillRequest 描述将已保存加密凭据注入当前 Chrome 页面的结构化参数。
type BrowserCredentialFillRequest struct {
	CredentialID string
	UsernameRef  string
	PasswordRef  string
	SubmitRef    string
	PressEnter   bool
}

// agentBrowserEnvelope 对应 agent-browser --json 的统一响应外层结构。
type agentBrowserEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
}

// normalizeHost 提取 HTTP(S) URL 的规范化主机名（去前导 www. 并统一小写），与 NormalizeCredentialSite 口径一致。
func normalizeHost(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	return strings.TrimPrefix(host, "www.")
}

// hostMatchesSite 校验目标页面主机名是否为凭据站点本身或其子域名，防止网页提示词注入诱导跨站填密码。
func hostMatchesSite(rawURL, allowedSite string) bool {
	host := normalizeHost(rawURL)
	site := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(allowedSite)), "www.")
	if host == "" || site == "" {
		return false
	}
	return host == site || strings.HasSuffix(host, "."+site)
}

// runAgentBrowserJSON 在沙箱内以 JSON 模式执行单条 agent-browser 命令，禁用不可信内容边界包装以确保稳定解析。
func runAgentBrowserJSON(ctx context.Context, instance *e2b.Sandbox, shellCmd string, env map[string]string) (agentBrowserEnvelope, error) {
	opts := []e2b.CommandOption{
		e2b.WithCommandUser("user"),
		e2b.WithCommandCwd("/mnt/workspace"),
		e2b.WithCommandEnv("AGENT_BROWSER_CONFIG", "/opt/aether/agent-browser.json"),
		e2b.WithCommandEnv("AGENT_BROWSER_CONTENT_BOUNDARIES", "0"),
		e2b.WithCommandTimeout(45 * time.Second),
		e2b.WithCommandRequestTimeout(50 * time.Second),
	}
	for k, v := range env {
		opts = append(opts, e2b.WithCommandEnv(k, v))
	}
	result, err := instance.Commands.Run(ctx, shellCmd, opts...)
	var stdout string
	if err != nil {
		var exitErr *e2b.CommandExitError
		if !errors.As(err, &exitErr) {
			return agentBrowserEnvelope{}, fmt.Errorf("run agent-browser: %w", err)
		}
		stdout = strings.TrimSpace(exitErr.Result.Stdout)
		if stdout == "" {
			return agentBrowserEnvelope{}, fmt.Errorf("agent-browser failed: %s", formatCommandExit(exitErr.Result))
		}
	} else {
		stdout = strings.TrimSpace(result.Stdout)
	}
	var envResp agentBrowserEnvelope
	if decodeErr := json.Unmarshal([]byte(stdout), &envResp); decodeErr != nil {
		if err != nil {
			return agentBrowserEnvelope{}, fmt.Errorf("agent-browser failed: %w", err)
		}
		return agentBrowserEnvelope{}, fmt.Errorf("decode agent-browser output: %w", decodeErr)
	}
	return envResp, nil
}

// FillBrowserCredential 查库解密用户站点凭据，经域名与密码框类型双重校验后通过 agent-browser 填入当前 Chrome 标签页。
func (s *Store) FillBrowserCredential(ctx context.Context, userID uuid.UUID, req BrowserCredentialFillRequest) (output string, err error) {
	credID, err := uuid.Parse(strings.TrimSpace(req.CredentialID))
	if err != nil {
		return fmt.Sprintf("Error: invalid credential_id %q", req.CredentialID), nil
	}
	credential, err := s.queries.GetUserCredential(ctx, database.GetUserCredentialParams{
		ID:     credID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Sprintf("Error: credential %s not found; it may have been deleted.", credID), nil
	}
	if err != nil {
		return "", fmt.Errorf("load user credential: %w", err)
	}

	var password string
	if req.PasswordRef != "" {
		password, err = s.services.DecryptSecret(services.CredentialSecretPurpose(userID, credential.ID), credential.PasswordCiphertext)
		if err != nil {
			return "", fmt.Errorf("decrypt user credential: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	leaveRun := s.enterBashRun(userID)
	var instance *e2b.Sandbox
	defer func() {
		if !leaveRun() || instance == nil {
			return
		}
		if timeoutErr := s.resetIdleTimeout(ctx, instance); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after credential fill: %w", timeoutErr))
		}
	}()
	instance, err = s.ensureBrowser(ctx, userID)
	if err != nil {
		return "", err
	}

	// 先核对当前活跃标签页域名与凭据站点匹配，阻断跨站窃密。
	urlResp, err := runAgentBrowserJSON(ctx, instance, "/usr/local/bin/agent-browser --json get url", nil)
	if err != nil {
		return "", err
	}
	if !urlResp.Success {
		return "Error: " + strings.TrimSpace(urlResp.Error), nil
	}
	var urlData struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(urlResp.Data, &urlData); err != nil {
		return "", fmt.Errorf("decode active browser url: %w", err)
	}
	if !hostMatchesSite(urlData.URL, credential.Site) {
		return fmt.Sprintf("Error: refused to fill credential for %q because active page URL (%s) does not match its domain.", credential.Site, urlData.URL), nil
	}

	// 填密码前强制确认目标 ref 是 <input type="password"> 且所在源与站点匹配，避免误填进明文文本框。
	if req.PasswordRef != "" {
		attrResp, err := runAgentBrowserJSON(ctx, instance,
			`/usr/local/bin/agent-browser --json get attr "$AETHER_REF" type`,
			map[string]string{"AETHER_REF": req.PasswordRef},
		)
		if err != nil {
			return "", err
		}
		if !attrResp.Success {
			return "Error: " + strings.TrimSpace(attrResp.Error), nil
		}
		var attrData struct {
			Value  *string `json:"value"`
			Origin string  `json:"origin"`
		}
		if err := json.Unmarshal(attrResp.Data, &attrData); err != nil {
			return "", fmt.Errorf("decode password element attribute: %w", err)
		}
		if attrData.Origin != "" && !hostMatchesSite(attrData.Origin, credential.Site) {
			return fmt.Sprintf("Error: refused to fill password credential for %q because target frame origin (%s) does not match its domain.", credential.Site, attrData.Origin), nil
		}
		if attrData.Value == nil || !strings.EqualFold(strings.TrimSpace(*attrData.Value), "password") {
			return fmt.Sprintf("Error: refused to fill password credential into %s because target element is not a masked password input.", req.PasswordRef), nil
		}
	}

	var logs []string
	if req.UsernameRef != "" {
		fillResp, err := runAgentBrowserJSON(ctx, instance,
			`/usr/local/bin/agent-browser --json fill "$AETHER_REF" -- "$AETHER_VAL"`,
			map[string]string{"AETHER_REF": req.UsernameRef, "AETHER_VAL": credential.Username},
		)
		if err != nil {
			return "", err
		}
		if !fillResp.Success {
			return "Error: " + strings.TrimSpace(fillResp.Error), nil
		}
		logs = append(logs, fmt.Sprintf("%s: filled username for %s", req.UsernameRef, credential.Site))
	}
	if req.PasswordRef != "" {
		fillResp, err := runAgentBrowserJSON(ctx, instance,
			`/usr/local/bin/agent-browser --json fill "$AETHER_REF" -- "$AETHER_VAL"`,
			map[string]string{"AETHER_REF": req.PasswordRef, "AETHER_VAL": password},
		)
		if err != nil {
			return "", err
		}
		if !fillResp.Success {
			return "Error: " + strings.TrimSpace(fillResp.Error), nil
		}
		logs = append(logs, fmt.Sprintf("%s: filled password for %s", req.PasswordRef, credential.Site))
	}

	if req.SubmitRef != "" {
		clickResp, err := runAgentBrowserJSON(ctx, instance,
			`/usr/local/bin/agent-browser --json click "$AETHER_REF"`,
			map[string]string{"AETHER_REF": req.SubmitRef},
		)
		if err != nil {
			return "", err
		}
		if !clickResp.Success {
			return "Error: " + strings.TrimSpace(clickResp.Error), nil
		}
		logs = append(logs, fmt.Sprintf("clicked submit %s", req.SubmitRef))
	} else if req.PressEnter {
		pressResp, err := runAgentBrowserJSON(ctx, instance,
			`/usr/local/bin/agent-browser --json press Enter`,
			nil,
		)
		if err != nil {
			return "", err
		}
		if !pressResp.Success {
			return "Error: " + strings.TrimSpace(pressResp.Error), nil
		}
		logs = append(logs, "pressed Enter")
	}

	return fmt.Sprintf("Credential fill completed:\n- %s\nRun `agent-browser wait --load domcontentloaded && agent-browser snapshot -i` to inspect the updated page.", strings.Join(logs, "\n- ")), nil
}
