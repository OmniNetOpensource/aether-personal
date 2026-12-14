// 本文件提供沙箱 aether CLI 调用的后端业务 HTTP 接口：统一校验 ScopeAgent 短期令牌、支持 Redis 写操作幂等，并承接定时任务、表单抽屉、站点凭据与浏览器安全填密。

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/push"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	agentBodyMaxBytes           = 64 << 10
	agentOpKeyPrefix            = "agent_op:"
	agentOpTTL                  = 15 * time.Minute
	agentOpCleanupTimeout       = 5 * time.Second
	agentIdempotencyKeyMaxBytes = 128
)

// agentOpRecord 保存单次写操作幂等记录，用于拦截并发重入并原样重放网络重试响应。
type agentOpRecord struct {
	State    string `json:"state"`
	BodyHash string `json:"body_hash"`
	Status   int    `json:"status,omitempty"`
	Body     string `json:"body,omitempty"`
}

// requireAgentToken 校验沙箱 aether CLI 携带的 ScopeAgent 短期令牌，并将归属用户写入上下文。
func (s *server) requireAgentToken(next func(http.ResponseWriter, *http.Request, sandbox.ExecGrant)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		rawToken, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !found || rawToken == "" {
			writeAgentError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		grant, err := s.execTokens.Verify(r.Context(), rawToken, sandbox.ScopeAgent)
		if errors.Is(err, sandbox.ErrExecTokenInvalid) {
			writeAgentError(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}
		if errors.Is(err, sandbox.ErrExecTokenForbidden) {
			writeAgentError(w, http.StatusForbidden, "forbidden token scope")
			return
		}
		if err != nil {
			slog.Error("verify agent exec token failed", "path", r.URL.Path, "error", err)
			writeAgentError(w, http.StatusServiceUnavailable, "token store unavailable")
			return
		}
		next(w, withChatUserID(r, grant.UserID), grant)
	}
}

// agentToolDependencies 组装供日程、表单与凭据业务复用的外部依赖。
func (s *server) agentToolDependencies() tools.Dependencies {
	return tools.Dependencies{
		DatabasePool: s.databasePool,
		Services:     s.services,
		HTTPClient:   s.httpClient,
		Storage:      s.storage,
		Sandbox:      s.sandbox,
		NotifyChat: func(ctx context.Context, userID uuid.UUID) {
			if err := agent.NotifyChat(ctx, s.redisClient, userID); err != nil {
				slog.Warn("notify chat after agent api action failed", "user_id", userID, "error", err)
			}
		},
		NotifyPush: func(userID uuid.UUID, payload push.Payload) {
			if s.push != nil {
				s.push.SendAsync(userID, payload)
			}
		},
	}
}

// handleAgentSchedules 处理 aether schedule 的 list/create/update/delete 请求；写操作在事务内加行锁执行。
func (s *server) handleAgentSchedules(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var peek struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(rawBody, &peek); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}

	s.runAgentIdempotent(w, r, grant, "schedules", rawBody, func() (int, []byte, bool) {
		deps := s.agentToolDependencies()
		var result string
		var err error
		if peek.Action == "list" {
			result, err = tools.ExecuteSchedule(r.Context(), deps, s.queries, grant.UserID, string(rawBody))
		} else {
			err = pgx.BeginFunc(r.Context(), s.databasePool, func(tx pgx.Tx) error {
				var txErr error
				result, txErr = tools.ExecuteSchedule(r.Context(), deps, database.New(tx), grant.UserID, string(rawBody))
				return txErr
			})
		}
		if err != nil {
			slog.Error("agent schedules failed", "user_id", grant.UserID, "error", err)
			return marshalAgentError(http.StatusInternalServerError, "internal server error")
		}
		return formatAgentToolResult(result)
	})
}

// handleAgentFormRequest 处理 aether form request，在用户输入框上方弹出通用表单抽屉。
func (s *server) handleAgentFormRequest(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	s.runAgentIdempotent(w, r, grant, "forms/request", rawBody, func() (int, []byte, bool) {
		result, err := tools.ExecuteRequestForm(r.Context(), s.agentToolDependencies(), grant.UserID, string(rawBody))
		if err != nil {
			slog.Error("agent form request failed", "user_id", grant.UserID, "error", err)
			return marshalAgentError(http.StatusInternalServerError, "internal server error")
		}
		return formatAgentToolResult(result)
	})
}

// handleAgentCredentials 处理 aether credential 的 list/request/delete 请求，绝不返回密码明文。
func (s *server) handleAgentCredentials(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	s.runAgentIdempotent(w, r, grant, "credentials", rawBody, func() (int, []byte, bool) {
		result, err := tools.ExecuteCredentials(r.Context(), s.agentToolDependencies(), grant.UserID, string(rawBody))
		if err != nil {
			slog.Error("agent credentials failed", "user_id", grant.UserID, "error", err)
			return marshalAgentError(http.StatusInternalServerError, "internal server error")
		}
		return formatAgentToolResult(result)
	})
}

// handleAgentBrowserFill 处理 aether browser fill：由后端解密并校验站点与密码框后直接填入沙箱 Chrome。
func (s *server) handleAgentBrowserFill(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant) {
	rawBody, ok := readAgentBody(w, r, agentBodyMaxBytes)
	if !ok {
		return
	}
	var input struct {
		CredentialID string `json:"credential_id"`
		UsernameRef  string `json:"username_ref"`
		PasswordRef  string `json:"password_ref"`
		SubmitRef    string `json:"submit_ref"`
		PressEnter   bool   `json:"press_enter"`
	}
	if err := json.Unmarshal(rawBody, &input); err != nil {
		writeAgentError(w, http.StatusBadRequest, "request body must be valid JSON")
		return
	}
	credID := strings.TrimSpace(input.CredentialID)
	if _, err := uuid.Parse(credID); err != nil {
		writeAgentError(w, http.StatusBadRequest, "credential_id must be a valid UUID")
		return
	}
	usernameRef := strings.TrimSpace(input.UsernameRef)
	passwordRef := strings.TrimSpace(input.PasswordRef)
	if usernameRef == "" && passwordRef == "" {
		writeAgentError(w, http.StatusBadRequest, "at least one of username_ref or password_ref is required")
		return
	}

	result, err := s.sandbox.FillBrowserCredential(r.Context(), grant.UserID, sandbox.BrowserCredentialFillRequest{
		CredentialID: credID,
		UsernameRef:  usernameRef,
		PasswordRef:  passwordRef,
		SubmitRef:    strings.TrimSpace(input.SubmitRef),
		PressEnter:   input.PressEnter,
	})
	if err != nil {
		slog.Error("agent browser fill failed", "user_id", grant.UserID, "error", err)
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	status, payload, _ := formatAgentToolResult(result)
	writeAgentJSONBytes(w, status, payload)
}

// runAgentIdempotent 在携带 Idempotency-Key 时用 Redis SET NX 原子防重：处理中拦截并发，成功后缓存结果 15 分钟供同参数重试重放。
func (s *server) runAgentIdempotent(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant, route string, rawBody []byte, execute func() (int, []byte, bool)) {
	opKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if opKey == "" {
		status, payload, _ := execute()
		writeAgentJSONBytes(w, status, payload)
		return
	}
	if len(opKey) > agentIdempotencyKeyMaxBytes || strings.ContainsFunc(opKey, func(ch rune) bool { return ch <= ' ' || ch > '~' }) {
		writeAgentError(w, http.StatusBadRequest, "invalid Idempotency-Key header")
		return
	}

	bodyDigest := sha256.Sum256(rawBody)
	bodyHash := hex.EncodeToString(bodyDigest[:])
	keyDigest := sha256.Sum256([]byte(route + "\x00" + opKey))
	redisKey := agentOpKeyPrefix + grant.UserID.String() + ":" + grant.CallID + ":" + hex.EncodeToString(keyDigest[:])

	inProgressPayload, _ := json.Marshal(agentOpRecord{State: "in_progress", BodyHash: bodyHash})
	acquired, err := s.redisClient.SetNX(r.Context(), redisKey, inProgressPayload, agentOpTTL).Result()
	if err != nil {
		slog.Error("acquire agent idempotency key failed", "user_id", grant.UserID, "route", route, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "idempotency store unavailable")
		return
	}

	if !acquired {
		existingBytes, getErr := s.redisClient.Get(r.Context(), redisKey).Bytes()
		if errors.Is(getErr, redis.Nil) {
			writeAgentError(w, http.StatusConflict, "operation state changed; retry")
			return
		}
		if getErr != nil {
			slog.Error("load agent idempotency record failed", "user_id", grant.UserID, "route", route, "error", getErr)
			writeAgentError(w, http.StatusServiceUnavailable, "idempotency store unavailable")
			return
		}
		var existing agentOpRecord
		if err := json.Unmarshal(existingBytes, &existing); err != nil {
			writeAgentError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if existing.State != "done" {
			writeAgentError(w, http.StatusConflict, "operation is already in progress")
			return
		}
		if existing.BodyHash != bodyHash {
			writeAgentError(w, http.StatusConflict, "Idempotency-Key reused with different parameters")
			return
		}
		writeAgentJSONBytes(w, existing.Status, []byte(existing.Body))
		return
	}

	status, payload, cacheable := execute()
	if cacheable {
		donePayload, marshalErr := json.Marshal(agentOpRecord{
			State:    "done",
			BodyHash: bodyHash,
			Status:   status,
			Body:     string(payload),
		})
		if marshalErr == nil {
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), agentOpCleanupTimeout)
			if saveErr := s.redisClient.Set(saveCtx, redisKey, donePayload, agentOpTTL).Err(); saveErr != nil {
				slog.Warn("cache agent idempotency result failed", "user_id", grant.UserID, "route", route, "error", saveErr)
			}
			cancel()
		}
	} else {
		delCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), agentOpCleanupTimeout)
		if delErr := s.redisClient.Del(delCtx, redisKey).Err(); delErr != nil {
			slog.Warn("cleanup failed agent idempotency key failed", "user_id", grant.UserID, "route", route, "error", delErr)
		}
		cancel()
	}
	writeAgentJSONBytes(w, status, payload)
}

// readAgentBody 以固定上限读取请求体，拒绝超大输入保护后端内存。
func readAgentBody(w http.ResponseWriter, r *http.Request, limitBytes int64) ([]byte, bool) {
	data, err := io.ReadAll(io.LimitReader(r.Body, limitBytes+1))
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, "failed to read request body")
		return nil, false
	}
	if int64(len(data)) > limitBytes {
		writeAgentError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, false
	}
	return data, true
}

// formatAgentToolResult 将既有工具返回的 "Error: ..." 或 JSON/文本回执统一映射为 HTTP 状态码与 JSON 正文。
func formatAgentToolResult(result string) (int, []byte, bool) {
	if msg, isErr := strings.CutPrefix(result, "Error: "); isErr {
		return marshalAgentError(http.StatusBadRequest, strings.TrimSpace(msg))
	}
	trimmed := strings.TrimSpace(result)
	if json.Valid([]byte(trimmed)) {
		return http.StatusOK, []byte(trimmed), true
	}
	encoded, _ := json.Marshal(map[string]string{"message": trimmed})
	return http.StatusOK, encoded, true
}

// marshalAgentError 编码标准 JSON 错误响应并标记为不可缓存。
func marshalAgentError(status int, message string) (int, []byte, bool) {
	encoded, _ := json.Marshal(map[string]string{"error": message})
	return status, encoded, false
}

// writeAgentError 直接写出标准 JSON 错误响应。
func writeAgentError(w http.ResponseWriter, status int, message string) {
	_, payload, _ := marshalAgentError(status, message)
	writeAgentJSONBytes(w, status, payload)
}

// writeAgentJSON 编码任意结构体并以 application/json 写出。
func writeAgentJSON(w http.ResponseWriter, status int, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeAgentJSONBytes(w, status, payload)
}

// writeAgentJSONBytes 输出已序列化好的 JSON 响应。
func writeAgentJSONBytes(w http.ResponseWriter, status int, payload []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}
