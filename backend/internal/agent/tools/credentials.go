// 本文件提供站点凭据管理延迟工具（credentials）：模型只接触站点、账号与 ID，绝不接触密码明文；实际填写由 browser_fill_credential 经后端解密并校验域名与密码框后写入网页。

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// credentialsTool 让 Main 查询已保存站点账号元数据、按需唤起前端输入框上方凭据抽屉或删除旧凭据，永不返回密码明文。
// OutsideTransaction 确保 pending 请求事务提交后再发送聊天推送，避免前端读到未提交状态。
var credentialsTool = Tool{
	Name:       "credentials",
	StatusText: "正在处理网站凭据",
	Definition: functionDefinition(
		"credentials",
		"Manage this user's encrypted website login credentials without ever seeing plaintext passwords. action='list' lists saved sites and usernames (optionally filtered by site). action='request' opens the credential drawer above the user's chat input so the user can enter credentials or pick a saved account; call this when a site requires login and no saved credential exists, login failed, or multiple saved accounts exist for the same site—then briefly tell the user and stop calling tools until a credential_event arrives. action='delete' deletes a saved credential by id.",
		toolParams{
			Properties: map[string]toolParam{
				"action": {
					Type: "string",
					Enum: []string{"list", "request", "delete"},
				},
				"site": {
					Type:        "string",
					Description: "Website domain or URL (normalized to lowercase hostname without www., e.g. github.com). Optional filter for list; required for request.",
				},
				"site_name": {
					Type:        "string",
					MaxLength:   80,
					Description: "Human-readable site label shown in the drawer header (e.g. GitHub). Optional for request; defaults to site.",
				},
				"reason": {
					Type:        "string",
					MaxLength:   240,
					Description: "Short explanation shown in the drawer for why login is needed. Required for request.",
				},
				"id": {
					Type:        "string",
					Description: "Credential UUID to delete. Required for delete.",
				},
			},
			Required: []string{"action"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		var input struct {
			Action   string `json:"action"`
			Site     string `json:"site"`
			SiteName string `json:"site_name"`
			Reason   string `json:"reason"`
			ID       string `json:"id"`
		}
		if err := decodeArguments(json.RawMessage(arguments), &input); err != nil {
			return "Error: " + err.Error(), nil
		}
		queries := database.New(deps.DatabasePool)
		switch strings.TrimSpace(input.Action) {
		case "list":
			return listCredentialsForAgent(ctx, queries, userID, input.Site)
		case "request":
			return requestCredentialsForAgent(ctx, deps, userID, input.Site, input.SiteName, input.Reason)
		case "delete":
			return deleteCredentialForAgent(ctx, queries, userID, input.ID)
		default:
			return "Error: action must be list, request, or delete", nil
		}
	},
}

// ExecuteCredentials 供后端 Agent HTTP 接口复用站点凭据查询、抽屉请求与删除逻辑，不暴露密码明文。
func ExecuteCredentials(ctx context.Context, deps Dependencies, userID uuid.UUID, arguments string) (string, error) {
	return credentialsTool.Execute(ctx, deps, nil, userID, arguments)
}

// listCredentialsForAgent 返回当前用户已保存的站点凭据元数据，绝不返回任何密文或密码字段。
func listCredentialsForAgent(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawSite string) (string, error) {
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
		rows, err := queries.ListUserCredentialsBySite(ctx, database.ListUserCredentialsBySiteParams{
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
		rows, err := queries.ListUserCredentials(ctx, userID)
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
func requestCredentialsForAgent(ctx context.Context, deps Dependencies, userID uuid.UUID, rawSite, rawSiteName, rawReason string) (string, error) {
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
	err := pgx.BeginFunc(ctx, deps.DatabasePool, func(tx pgx.Tx) error {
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
	if deps.NotifyChat != nil {
		deps.NotifyChat(ctx, userID)
	}
	if deps.NotifyPush != nil {
		deps.NotifyPush(userID, push.Payload{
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
func deleteCredentialForAgent(ctx context.Context, queries *database.Queries, userID uuid.UUID, rawID string) (string, error) {
	credentialID, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return "Error: id must be a valid UUID", nil
	}
	deleted, err := queries.DeleteUserCredential(ctx, database.DeleteUserCredentialParams{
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
