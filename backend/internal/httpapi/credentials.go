// 本文件提供站点凭据管理与输入框上方凭据抽屉的 HTTP 接口：密码仅在后端以 AES-GCM 加密落库且永不回显，提交/取消后通过不可见 credential_event 唤醒 Main。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	maxCredentialUsernameRunes = 200
	maxCredentialPasswordBytes = 1024
)

// savedCredentialSummary 是返回给「已保存账号」管理弹层的凭据元数据，绝不包含密码或密文。
type savedCredentialSummary struct {
	ID        uuid.UUID `json:"id"`
	Site      string    `json:"site"`
	SiteName  string    `json:"site_name"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// pendingCredentialAccount 是待填凭据抽屉中同站点已保存账号的快选项，仅暴露 ID 与账号名。
type pendingCredentialAccount struct {
	ID       uuid.UUID `json:"id"`
	Username string    `json:"username"`
}

// pendingCredentialRequest 描述当前用户唯一的待填凭据请求，随首屏消息与 WebSocket 推送同步到前端抽屉。
type pendingCredentialRequest struct {
	ID            uuid.UUID                  `json:"id"`
	Site          string                     `json:"site"`
	SiteName      string                     `json:"site_name"`
	Reason        string                     `json:"reason"`
	SavedAccounts []pendingCredentialAccount `json:"saved_accounts"`
	CreatedAt     time.Time                  `json:"created_at"`
}

// loadPendingCredentialRequest 查询当前用户的待填凭据请求；无 pending 请求时仅做一次索引点查即返回 nil。
func (s *server) loadPendingCredentialRequest(ctx context.Context, userID uuid.UUID) (*pendingCredentialRequest, error) {
	pending, err := s.queries.GetPendingCredentialRequest(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.queries.ListUserCredentialsBySite(ctx, database.ListUserCredentialsBySiteParams{
		UserID: userID,
		Site:   pending.Site,
	})
	if err != nil {
		return nil, err
	}
	accounts := make([]pendingCredentialAccount, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, pendingCredentialAccount{
			ID:       row.ID,
			Username: row.Username,
		})
	}
	return &pendingCredentialRequest{
		ID:            pending.ID,
		Site:          pending.Site,
		SiteName:      pending.SiteName,
		Reason:        pending.Reason,
		SavedAccounts: accounts,
		CreatedAt:     pending.CreatedAt,
	}, nil
}

// listUserCredentials 处理 GET /api/credentials，列出当前用户全部已保存站点账号的元数据。
func (s *server) listUserCredentials(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	rows, err := s.queries.ListUserCredentials(r.Context(), userID)
	if err != nil {
		internalError(w, "list user credentials", err)
		return
	}
	items := make([]savedCredentialSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, savedCredentialSummary{
			ID:        row.ID,
			Site:      row.Site,
			SiteName:  row.SiteName,
			Username:  row.Username,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	writeAdminJSON(w, map[string]any{"credentials": items})
}

// updateUserCredential 处理 PATCH /api/credentials/{id}，覆盖已有凭据的密码并重新加密落库。
func (s *server) updateUserCredential(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	credentialID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "凭据标识无效", http.StatusBadRequest)
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	if input.Password == "" || len(input.Password) > maxCredentialPasswordBytes {
		http.Error(w, "请输入有效的新密码", http.StatusBadRequest)
		return
	}

	existing, err := s.queries.GetUserCredential(r.Context(), database.GetUserCredentialParams{
		ID:     credentialID,
		UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "未找到该已保存账号", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, "load user credential for update", err)
		return
	}

	ciphertext := s.services.EncryptSecret(services.CredentialSecretPurpose(userID, existing.ID), input.Password)
	updated, err := s.queries.UpdateUserCredentialPassword(r.Context(), database.UpdateUserCredentialPasswordParams{
		ID:                 existing.ID,
		UserID:             userID,
		SiteName:           existing.SiteName,
		PasswordCiphertext: ciphertext,
	})
	if err != nil {
		internalError(w, "update user credential password", err)
		return
	}
	writeAdminJSON(w, savedCredentialSummary{
		ID:        updated.ID,
		Site:      updated.Site,
		SiteName:  updated.SiteName,
		Username:  updated.Username,
		CreatedAt: updated.CreatedAt,
		UpdatedAt: updated.UpdatedAt,
	})
}

// deleteUserCredential 处理 DELETE /api/credentials/{id}，删除当前用户的一条已保存凭据。
func (s *server) deleteUserCredential(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	credentialID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "凭据标识无效", http.StatusBadRequest)
		return
	}
	deleted, err := s.queries.DeleteUserCredential(r.Context(), database.DeleteUserCredentialParams{
		ID:     credentialID,
		UserID: userID,
	})
	if err != nil {
		internalError(w, "delete user credential", err)
		return
	}
	if deleted == 0 {
		http.Error(w, "未找到该已保存账号", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// errCredentialRequestConflict 表示凭据请求已被提交、取消或取代，向前端返回 409 以便静默收起抽屉。
var errCredentialRequestConflict = errors.New("credential request is no longer pending")

// errSavedCredentialNotFound 表示用户选择的已有凭据已不存在。
var errSavedCredentialNotFound = errors.New("saved credential not found")

// submitCredentialRequest 处理 POST /api/credential-requests/{id}/submit：支持提交新账号密码（自动加密保存/覆盖）或一键选用同站已保存账号。
func (s *server) submitCredentialRequest(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	requestID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "凭据请求标识无效", http.StatusBadRequest)
		return
	}
	var input struct {
		CredentialID string `json:"credential_id"`
		Username     string `json:"username"`
		Password     string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}

	rawCredID := strings.TrimSpace(input.CredentialID)
	username := strings.TrimSpace(input.Username)
	password := input.Password
	var selectedCredentialID uuid.UUID
	if rawCredID != "" {
		parsed, err := uuid.Parse(rawCredID)
		if err != nil {
			http.Error(w, "已保存账号标识无效", http.StatusBadRequest)
			return
		}
		selectedCredentialID = parsed
	} else {
		if username == "" || len([]rune(username)) > maxCredentialUsernameRunes {
			http.Error(w, "请输入有效的账号", http.StatusBadRequest)
			return
		}
		if password == "" || len(password) > maxCredentialPasswordBytes {
			http.Error(w, "请输入有效的密码", http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		resolved, err := queries.ResolveCredentialRequest(ctx, database.ResolveCredentialRequestParams{
			ID:     requestID,
			UserID: userID,
			Status: "submitted",
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errCredentialRequestConflict
		}
		if err != nil {
			return err
		}

		var finalCredID uuid.UUID
		var finalUsername string
		if selectedCredentialID != uuid.Nil {
			saved, err := queries.GetUserCredential(ctx, database.GetUserCredentialParams{
				ID:     selectedCredentialID,
				UserID: userID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return errSavedCredentialNotFound
			}
			if err != nil {
				return err
			}
			finalCredID = saved.ID
			finalUsername = saved.Username
		} else {
			existingID, err := queries.FindUserCredentialIDBySiteUsername(ctx, database.FindUserCredentialIDBySiteUsernameParams{
				UserID:   userID,
				Site:     resolved.Site,
				Username: username,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if errors.Is(err, pgx.ErrNoRows) {
				newID, err := uuid.NewV7()
				if err != nil {
					return err
				}
				ciphertext := s.services.EncryptSecret(services.CredentialSecretPurpose(userID, newID), password)
				inserted, err := queries.InsertUserCredential(ctx, database.InsertUserCredentialParams{
					ID:                 newID,
					UserID:             userID,
					Site:               resolved.Site,
					SiteName:           resolved.SiteName,
					Username:           username,
					PasswordCiphertext: ciphertext,
				})
				if err != nil {
					return err
				}
				finalCredID = inserted.ID
				finalUsername = inserted.Username
			} else {
				ciphertext := s.services.EncryptSecret(services.CredentialSecretPurpose(userID, existingID), password)
				updated, err := queries.UpdateUserCredentialPassword(ctx, database.UpdateUserCredentialPasswordParams{
					ID:                 existingID,
					UserID:             userID,
					SiteName:           resolved.SiteName,
					PasswordCiphertext: ciphertext,
				})
				if err != nil {
					return err
				}
				finalCredID = updated.ID
				finalUsername = updated.Username
			}
		}

		eventPayload, err := json.Marshal(map[string]string{
			"status":        "submitted",
			"request_id":    resolved.ID.String(),
			"site":          resolved.Site,
			"site_name":     resolved.SiteName,
			"credential_id": finalCredID.String(),
			"username":      finalUsername,
		})
		if err != nil {
			return err
		}
		messageContent, err := json.Marshal(map[string]string{
			"role":    "user",
			"name":    agent.CredentialEventMessageName,
			"content": "The user submitted login credentials via the secure drawer (password is stored encrypted and omitted). Continue logging in with sandbox_fill_credential using this credential_id:\n" + string(eventPayload),
		})
		if err != nil {
			return err
		}
		_, err = queries.InsertTriggerMessage(ctx, database.InsertTriggerMessageParams{
			UserID:  userID,
			Content: messageContent,
		})
		return err
	})
	if errors.Is(err, errCredentialRequestConflict) {
		http.Error(w, "该登录请求已处理", http.StatusConflict)
		return
	}
	if errors.Is(err, errSavedCredentialNotFound) {
		http.Error(w, "所选已保存账号不存在", http.StatusNotFound)
		return
	}
	if err != nil {
		internalError(w, "submit credential request", err)
		return
	}

	s.wakeAndNotifyAfterCredentialChange(ctx, userID)
	w.WriteHeader(http.StatusNoContent)
}

// cancelCredentialRequest 处理 POST /api/credential-requests/{id}/cancel：取消待填抽屉并通知 Main 停止等待。
func (s *server) cancelCredentialRequest(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	requestID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "凭据请求标识无效", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		if err := queries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		resolved, err := queries.ResolveCredentialRequest(ctx, database.ResolveCredentialRequestParams{
			ID:     requestID,
			UserID: userID,
			Status: "cancelled",
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errCredentialRequestConflict
		}
		if err != nil {
			return err
		}
		eventPayload, err := json.Marshal(map[string]string{
			"status":     "cancelled",
			"request_id": resolved.ID.String(),
			"site":       resolved.Site,
			"site_name":  resolved.SiteName,
		})
		if err != nil {
			return err
		}
		messageContent, err := json.Marshal(map[string]string{
			"role":    "user",
			"name":    agent.CredentialEventMessageName,
			"content": "The user cancelled the credential drawer request. Do not re-open it unless asked; acknowledge briefly or proceed without logging in:\n" + string(eventPayload),
		})
		if err != nil {
			return err
		}
		_, err = queries.InsertTriggerMessage(ctx, database.InsertTriggerMessageParams{
			UserID:  userID,
			Content: messageContent,
		})
		return err
	})
	if errors.Is(err, errCredentialRequestConflict) {
		http.Error(w, "该登录请求已处理", http.StatusConflict)
		return
	}
	if err != nil {
		internalError(w, "cancel credential request", err)
		return
	}

	s.wakeAndNotifyAfterCredentialChange(ctx, userID)
	w.WriteHeader(http.StatusNoContent)
}

// wakeAndNotifyAfterCredentialChange 在凭据抽屉状态变更提交后唤醒 Main 并向该用户所有在线端广播关闭抽屉。
func (s *server) wakeAndNotifyAfterCredentialChange(ctx context.Context, userID uuid.UUID) {
	s.agents.Wake(ctx, userID)
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := agent.NotifyChat(notifyCtx, s.redisClient, userID); err != nil {
		slog.Error("publish credential change chat notify failed", "user_id", userID, "error", err)
	}
}
