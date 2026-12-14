// 本文件提供沙箱 aether CLI 调用的后端业务 HTTP 接口：统一校验 ScopeAgent 短期令牌、支持带持有者校验的 Redis 写操作幂等，并承接定时任务、表单抽屉、站点凭据与浏览器安全填密。

package httpapi

import (
	"context"
	"crypto/rand"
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

// agentOpOutcome 区分明确成功、明确无副作用的参数失败、以及提交结果未知三类结局，决定是否可释放幂等占位。
type agentOpOutcome int

const (
	agentOpSuccess agentOpOutcome = iota
	agentOpClientError
	agentOpUnknown
)

// agentOpRecord 保存单次写操作幂等记录；Owner 绑定当前抢占方，防止慢请求过期后误覆盖新请求。
type agentOpRecord struct {
	State    string `json:"state"`
	Owner    string `json:"owner"`
	BodyHash string `json:"body_hash"`
	Status   int    `json:"status,omitempty"`
	Body     string `json:"body,omitempty"`
}

// agentOpUpdateLua 仅在当前键仍等于本方原占位值时原子更新为最终状态并刷新 TTL，防止覆盖后来者。
const agentOpUpdateLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	redis.call("SET", KEYS[1], ARGV[2], "PX", ARGV[3])
	return 1
end
return 0
`

// agentOpReleaseLua 仅在当前键仍等于本方原占位值时原子删除，防止删掉新请求的占位。
const agentOpReleaseLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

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

	s.runAgentIdempotent(w, r, grant, "schedules", rawBody, func() (int, []byte, agentOpOutcome) {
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
			return marshalAgentError(http.StatusInternalServerError, "internal server error", agentOpUnknown)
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
	s.runAgentIdempotent(w, r, grant, "forms/request", rawBody, func() (int, []byte, agentOpOutcome) {
		result, err := tools.ExecuteRequestForm(r.Context(), s.agentToolDependencies(), grant.UserID, string(rawBody))
		if err != nil {
			slog.Error("agent form request failed", "user_id", grant.UserID, "error", err)
			return marshalAgentError(http.StatusInternalServerError, "internal server error", agentOpUnknown)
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
	s.runAgentIdempotent(w, r, grant, "credentials", rawBody, func() (int, []byte, agentOpOutcome) {
		result, err := tools.ExecuteCredentials(r.Context(), s.agentToolDependencies(), grant.UserID, string(rawBody))
		if err != nil {
			slog.Error("agent credentials failed", "user_id", grant.UserID, "error", err)
			return marshalAgentError(http.StatusInternalServerError, "internal server error", agentOpUnknown)
		}
		return formatAgentToolResult(result)
	})
}

// handleAgentBrowserFill 处理 aether browser fill：由后端解密并校验站点与密码框后直接填入沙箱 Chrome，不支持自动重试。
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
	credentialID := strings.TrimSpace(input.CredentialID)
	usernameRef := strings.TrimSpace(input.UsernameRef)
	passwordRef := strings.TrimSpace(input.PasswordRef)
	if usernameRef == "" && passwordRef == "" {
		writeAgentError(w, http.StatusBadRequest, "at least one of username_ref or password_ref is required")
		return
	}

	result, err := s.sandbox.FillBrowserCredential(r.Context(), grant.UserID, sandbox.BrowserCredentialFillRequest{
		CredentialID: credentialID,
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

// runAgentIdempotent 在携带 Idempotency-Key 时用 Redis SET NX 原子防重：明确参数失败才释放占位，提交结果未知时保留占位防止重复写库。
func (s *server) runAgentIdempotent(w http.ResponseWriter, r *http.Request, grant sandbox.ExecGrant, route string, rawBody []byte, execute func() (int, []byte, agentOpOutcome)) {
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" {
		status, payload, _ := execute()
		writeAgentJSONBytes(w, status, payload)
		return
	}
	if len(idempotencyKey) > agentIdempotencyKeyMaxBytes || strings.ContainsFunc(idempotencyKey, func(ch rune) bool { return ch <= ' ' || ch > '~' }) {
		writeAgentError(w, http.StatusBadRequest, "invalid Idempotency-Key header")
		return
	}

	// 1. 生成含用户、调用 ID、路由与请求体指纹的键，并通过唯一 Owner 原子抢占占位。
	bodyDigest := sha256.Sum256(rawBody)
	bodyHash := hex.EncodeToString(bodyDigest[:])
	keyDigest := sha256.Sum256([]byte(route + "\x00" + idempotencyKey))
	redisKey := agentOpKeyPrefix + grant.UserID.String() + ":" + grant.CallID + ":" + hex.EncodeToString(keyDigest[:])

	owner := rand.Text()
	inProgressPayload, _ := json.Marshal(agentOpRecord{State: "in_progress", Owner: owner, BodyHash: bodyHash})
	acquired, err := s.redisClient.SetNX(r.Context(), redisKey, inProgressPayload, agentOpTTL).Result()
	if err != nil {
		slog.Error("acquire agent idempotency key failed", "user_id", grant.UserID, "route", route, "error", err)
		writeAgentError(w, http.StatusServiceUnavailable, "idempotency store unavailable")
		return
	}

	// 2. 抢占失败说明存在同键历史或并发请求：已成功且参数一致则重放，其余按状态返回 409。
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
		if existing.BodyHash != bodyHash {
			writeAgentError(w, http.StatusConflict, "Idempotency-Key reused with different parameters")
			return
		}
		switch existing.State {
		case "done":
			writeAgentJSONBytes(w, existing.Status, []byte(existing.Body))
		case "unknown":
			writeAgentError(w, http.StatusConflict, "previous attempt outcome is unknown; check state before retrying")
		default:
			writeAgentError(w, http.StatusConflict, "operation is already in progress")
		}
		return
	}

	// 3. 按执行结局原子收尾：明确 4xx 释放占位；2xx 缓存回执；5xx/提交未知标记 unknown 阻止盲目重放。
	status, payload, outcome := execute()
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), agentOpCleanupTimeout)
	defer cancel()
	switch outcome {
	case agentOpSuccess:
		donePayload, _ := json.Marshal(agentOpRecord{
			State:    "done",
			Owner:    owner,
			BodyHash: bodyHash,
			Status:   status,
			Body:     string(payload),
		})
		if err := s.redisClient.Eval(finishCtx, agentOpUpdateLua, []string{redisKey}, inProgressPayload, donePayload, agentOpTTL.Milliseconds()).Err(); err != nil {
			slog.Warn("cache agent idempotency result failed", "user_id", grant.UserID, "route", route, "error", err)
		}
	case agentOpClientError:
		if err := s.redisClient.Eval(finishCtx, agentOpReleaseLua, []string{redisKey}, inProgressPayload).Err(); err != nil {
			slog.Warn("release failed agent idempotency key failed", "user_id", grant.UserID, "route", route, "error", err)
		}
	case agentOpUnknown:
		unknownPayload, _ := json.Marshal(agentOpRecord{State: "unknown", Owner: owner, BodyHash: bodyHash})
		if err := s.redisClient.Eval(finishCtx, agentOpUpdateLua, []string{redisKey}, inProgressPayload, unknownPayload, agentOpTTL.Milliseconds()).Err(); err != nil {
			slog.Warn("mark unknown agent idempotency key failed", "user_id", grant.UserID, "route", route, "error", err)
		}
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

// formatAgentToolResult 将既有工具返回的 "Error: ..." 或 JSON/文本回执统一映射为 HTTP 状态码、JSON 正文与幂等结局。
func formatAgentToolResult(result string) (int, []byte, agentOpOutcome) {
	if msg, isErr := strings.CutPrefix(result, "Error: "); isErr {
		return marshalAgentError(http.StatusBadRequest, strings.TrimSpace(msg), agentOpClientError)
	}
	trimmed := strings.TrimSpace(result)
	if json.Valid([]byte(trimmed)) {
		return http.StatusOK, []byte(trimmed), agentOpSuccess
	}
	encoded, _ := json.Marshal(map[string]string{"message": trimmed})
	return http.StatusOK, encoded, agentOpSuccess
}

// marshalAgentError 编码标准 JSON 错误响应并附带幂等结局分类。
func marshalAgentError(status int, message string, outcome agentOpOutcome) (int, []byte, agentOpOutcome) {
	encoded, _ := json.Marshal(map[string]string{"error": message})
	return status, encoded, outcome
}

// writeAgentError 直接写出标准 JSON 错误响应。
func writeAgentError(w http.ResponseWriter, status int, message string) {
	_, payload, _ := marshalAgentError(status, message, agentOpClientError)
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
