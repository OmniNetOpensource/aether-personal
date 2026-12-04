// 本文件实现沙箱浏览器的凭据旁路代填：仅在后端短暂解密密码并直接驱动 aiod 键入焦点框，明文绝不进入模型上下文、工具回执或日志。

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// FillCredential 将用户已保存的账号或加密密码直接键入沙箱桌面当前焦点输入框，全程不向模型或日志暴露明文。
func (s *Store) FillCredential(ctx context.Context, userID, credentialID uuid.UUID, field string, pressEnter bool) (output string, err error) {
	if field != "username" && field != "password" {
		return "Error: field must be username or password", nil
	}
	if err := s.requireNotControlled(ctx, userID); err != nil {
		return "", err
	}
	credential, err := s.queries.GetUserCredential(ctx, database.GetUserCredentialParams{
		ID:     credentialID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "Error: credential not found; it may have been deleted.", nil
	}
	if err != nil {
		return "", fmt.Errorf("load user credential: %w", err)
	}

	secretValue := credential.Username
	if field == "password" {
		secretValue, err = s.services.DecryptSecret(services.CredentialSecretPurpose(userID, credential.ID), credential.PasswordCiphertext)
		if err != nil {
			return "", fmt.Errorf("decrypt user credential: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	instance, token, err := s.ensure(ctx, userID)
	if err != nil {
		return "", err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		if timeoutErr := instance.SetTimeout(cleanup, int(s.config.Timeout.Seconds())); timeoutErr != nil {
			err = errors.Join(err, fmt.Errorf("update sandbox idle timeout after credential fill: %w", timeoutErr))
		}
	}()

	session, err := ConnectMCP(ctx, "https://"+instance.GetHost(18091)+"/mcp", token, instance.TrafficAccessToken())
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	typingArgs, err := json.Marshal(map[string]any{
		"action": map[string]any{
			"action_type": "TYPING",
			"text":        secretValue,
		},
	})
	if err != nil {
		return "", err
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_gui_execute_action",
		Arguments: json.RawMessage(typingArgs),
	})
	if err != nil {
		return "", errors.New("sandbox desktop failed to type credential into focused field")
	}
	if result.IsError {
		return "Error: sandbox desktop rejected typing into the focused field.", nil
	}

	if pressEnter {
		pressArgs, err := json.Marshal(map[string]any{
			"action": map[string]any{
				"action_type": "PRESS",
				"key":         "Enter",
			},
		})
		if err != nil {
			return "", err
		}
		pressResult, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "browser_gui_execute_action",
			Arguments: json.RawMessage(pressArgs),
		})
		if err != nil {
			return "", errors.New("sandbox desktop failed to press Enter after typing credential")
		}
		if pressResult.IsError {
			return "Error: credential was typed, but pressing Enter failed.", nil
		}
		return fmt.Sprintf("Typed %s for %s into the focused field and pressed Enter.", field, credential.Site), nil
	}
	return fmt.Sprintf("Typed %s for %s into the focused field.", field, credential.Site), nil
}
