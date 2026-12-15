// 本文件提供站点凭据管理与输入框上方凭据抽屉的 HTTP 接口：密码仅在后端以 AES-GCM 加密落库且永不回显，提交/取消后通过不可见 credential_event 唤醒 Main。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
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
		internalError(w, r, "list user credentials", err)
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
		internalError(w, r, "load user credential for update", err)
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
		internalError(w, r, "update user credential password", err)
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
		internalError(w, r, "delete user credential", err)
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
			"content": agent.CredentialSubmittedPrompt + "\n" + string(eventPayload),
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
		internalError(w, r, "submit credential request", err)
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
			"content": agent.CredentialCancelledPrompt + "\n" + string(eventPayload),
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
		internalError(w, r, "cancel credential request", err)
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

// executeAgentCredentials 执行 POST /api/agent/v1/credentials 的查询、抽屉请求与删除逻辑，绝不暴露密码明文。
func (s *server) executeAgentCredentials(ctx context.Context, userID uuid.UUID, rawBody []byte) (string, error) {
	var input struct {
		Action   string `json:"action"`
		Site     string `json:"site"`
		SiteName string `json:"site_name"`
		Reason   string `json:"reason"`
		ID       string `json:"id"`
	}
	if err := decodeAgentObject(rawBody, &input); err != nil {
		return "Error: " + err.Error(), nil
	}
	switch strings.TrimSpace(input.Action) {
	case "list":
		return s.listCredentialsForAgent(ctx, userID, input.Site)
	case "request":
		return s.requestCredentialsForAgent(ctx, userID, input.Site, input.SiteName, input.Reason)
	case "delete":
		return s.deleteCredentialForAgent(ctx, userID, input.ID)
	default:
		return "Error: action must be list, request, or delete", nil
	}
}

// listCredentialsForAgent 返回当前用户已保存的站点凭据元数据，绝不返回任何密文或密码字段。
func (s *server) listCredentialsForAgent(ctx context.Context, userID uuid.UUID, rawSite string) (string, error) {
	type item struct {
		ID        string `json:"id"`
		Site      string `json:"site"`
		SiteName  string `json:"site_name"`
		Username  string `json:"username"`
		UpdatedAt string `json:"updated_at"`
	}
	site := services.NormalizeCredentialSite(rawSite)
	var items []item
	if site != "" {
		rows, err := s.queries.ListUserCredentialsBySite(ctx, database.ListUserCredentialsBySiteParams{
			UserID: userID,
			Site:   site,
		})
		if err != nil {
			return "", err
		}
		items = make([]item, 0, len(rows))
		for _, row := range rows {
			items = append(items, item{
				ID:        row.ID.String(),
				Site:      row.Site,
				SiteName:  row.SiteName,
				Username:  row.Username,
				UpdatedAt: row.UpdatedAt.UTC().Format(time.RFC3339),
			})
		}
	} else {
		rows, err := s.queries.ListUserCredentials(ctx, userID)
		if err != nil {
			return "", err
		}
		items = make([]item, 0, len(rows))
		for _, row := range rows {
			items = append(items, item{
				ID:        row.ID.String(),
				Site:      row.Site,
				SiteName:  row.SiteName,
				Username:  row.Username,
				UpdatedAt: row.UpdatedAt.UTC().Format(time.RFC3339),
			})
		}
	}
	encoded, err := json.Marshal(map[string]any{
		"site_filter": site,
		"credentials": items,
	})
	return string(encoded), err
}

// requestCredentialsForAgent 在用户消息锁内写入新的 pending 请求取代旧请求，提交后再广播聊天更新唤起前端抽屉。
func (s *server) requestCredentialsForAgent(ctx context.Context, userID uuid.UUID, rawSite, rawSiteName, rawReason string) (string, error) {
	site := services.NormalizeCredentialSite(rawSite)
	if site == "" || len(site) > 200 {
		return "Error: site is required and must be a valid domain or site identifier", nil
	}
	siteName := strings.TrimSpace(rawSiteName)
	if siteName == "" {
		siteName = site
	}
	if len([]rune(siteName)) > 80 {
		return "Error: site_name must be at most 80 characters", nil
	}
	reason := strings.TrimSpace(rawReason)
	if reason == "" {
		return "Error: reason is required", nil
	}
	if len([]rune(reason)) > 240 {
		return "Error: reason must be at most 240 characters", nil
	}

	var created database.InsertCredentialRequestRow
	err := pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		txQueries := database.New(tx)
		if err := txQueries.LockUserMessages(ctx, userID); err != nil {
			return err
		}
		if err := txQueries.SupersedePendingCredentialRequests(ctx, userID); err != nil {
			return err
		}
		var err error
		created, err = txQueries.InsertCredentialRequest(ctx, database.InsertCredentialRequestParams{
			UserID:   userID,
			Site:     site,
			SiteName: siteName,
			Reason:   reason,
		})
		return err
	})
	if err != nil {
		return "", err
	}
	if err := agent.NotifyChat(ctx, s.redisClient, userID); err != nil {
		slog.Warn("notify chat after agent credential request failed", "user_id", userID, "error", err)
	}
	if s.push != nil {
		s.push.SendAsync(userID, push.Payload{
			Title:   "aether",
			Body:    fmt.Sprintf("需要你填写「%s」的登录凭据", created.SiteName),
			URL:     "/",
			Tag:     "aether-credential",
			Urgency: "high",
		})
	}
	encoded, err := json.Marshal(map[string]any{
		"status":     "pending",
		"request_id": created.ID.String(),
		"site":       created.Site,
		"site_name":  created.SiteName,
		"next_step":  "Tell the user briefly to enter credentials in the drawer above the input box, then stop calling tools and wait for a credential_event message.",
	})
	return string(encoded), err
}

// deleteCredentialForAgent 删除当前用户指定的一条已保存凭据。
func (s *server) deleteCredentialForAgent(ctx context.Context, userID uuid.UUID, rawID string) (string, error) {
	credentialID, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return "Error: id must be a valid UUID", nil
	}
	deleted, err := s.queries.DeleteUserCredential(ctx, database.DeleteUserCredentialParams{
		ID:     credentialID,
		UserID: userID,
	})
	if err != nil {
		return "", err
	}
	if deleted == 0 {
		return fmt.Sprintf("Error: credential %s not found", credentialID), nil
	}
	return fmt.Sprintf("Deleted saved credential %s.", credentialID), nil
}
