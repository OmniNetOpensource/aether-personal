// 本文件负责用户认证 HTTP 接口与会话校验：提供登录配置、用户名密码注册与登录、账号改名改密、开发登录、会话查询、退出登录及 Bearer 中间件。

package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/scheduler"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const devUserUsername = "dev@example.com"

// chatUserIDKey 作为 r.Context() 的私有键保存已鉴权用户 UUID，供 internalError 等统一日志出口自动归属错误来源。
type chatUserIDKey struct{}

// withChatUserID 将当前请求归属的用户 UUID 注入上下文，便于后续错误处理统一读取。
func withChatUserID(r *http.Request, userID uuid.UUID) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), chatUserIDKey{}, userID))
}

// authConfigResponse 告诉未登录页当前环境是否开放开发登录、手机验证码登录，以及生产 Turnstile 公开站点密钥。
type authConfigResponse struct {
	DevLogin         bool   `json:"dev_login"`
	SMSLogin         bool   `json:"sms_login"`
	TurnstileSiteKey string `json:"turnstile_site_key,omitempty"`
}

// authTokenResponse 在注册、登录或开发登录成功后返回新的会话令牌与归一化用户名。
type authTokenResponse struct {
	Token    string `json:"token"`
	Username string `json:"username"`
}

// authSessionResponse 返回当前登录账号的用户名、脱敏手机号、是否已设密码、短信能力与沙箱工作区可用状态。
type authSessionResponse struct {
	Username         string `json:"username"`
	Phone            string `json:"phone,omitempty"`
	HasPassword      bool   `json:"has_password"`
	SMSLogin         bool   `json:"sms_login"`
	SandboxAvailable bool   `json:"sandbox_available"`
}

// authAccountResponse 在自助修改用户名、密码或绑定手机号成功后返回最新账号状态。
type authAccountResponse struct {
	Username    string `json:"username"`
	Phone       string `json:"phone,omitempty"`
	HasPassword bool   `json:"has_password"`
}

// requireChatSession 用 Bearer 令牌校验用户会话，并把完整会话行传给需要 session.ID 或用户名的接口。
func (s *server) requireChatSession(next func(http.ResponseWriter, *http.Request, database.GetActiveSessionRow)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !found || token == "" {
			http.Error(w, "请先登录", http.StatusUnauthorized)
			return
		}
		session, err := s.findSession(ctx, token)
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "登录已过期，请重新登录", http.StatusUnauthorized)
			return
		}
		if err != nil {
			internalError(w, r, "read chat session", err)
			return
		}
		ctx = context.WithValue(ctx, chatUserIDKey{}, session.UserID)
		next(w, r.WithContext(ctx), session)
	}
}

// requireChatUser 用现有 Bearer 会话确定操作对象，账号 ID 由服务端提供。
func (s *server) requireChatUser(next func(http.ResponseWriter, *http.Request, uuid.UUID)) http.HandlerFunc {
	return s.requireChatSession(func(w http.ResponseWriter, r *http.Request, session database.GetActiveSessionRow) {
		next(w, r, session.UserID)
	})
}

// getAuthConfig 向未登录页下发登录方式配置，避免在登录前建立聊天 WebSocket。
func (s *server) getAuthConfig(w http.ResponseWriter, r *http.Request) {
	devLogin := s.appConfig.AppEnv == "dev"
	response := authConfigResponse{
		DevLogin: devLogin,
		SMSLogin: s.smsAuthEnabled(),
	}
	if !devLogin {
		response.TurnstileSiteKey = s.appConfig.TurnstileSiteKey
	}
	writeAdminJSON(w, response)
}

// registerAuthAccount 校验用户名、密码、Turnstile 与注册限流后创建新账号并立即签发会话令牌。
func (s *server) registerAuthAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var body struct {
		Username       string `json:"username"`
		Password       string `json:"password"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	username, validUsername := parseUsername(body.Username)
	if !validUsername {
		http.Error(w, "用户名需为 2 到 64 个字符，且不能包含空格", http.StatusBadRequest)
		return
	}
	if !validatePassword(body.Password) {
		http.Error(w, "密码长度需为 8 到 128 位", http.StatusBadRequest)
		return
	}

	clientIP, ipHash, ipValid := parseClientIPHash(r)
	if status, message := s.verifyAuthTurnstile(ctx, clientIP, ipHash, ipValid, body.TurnstileToken, "register"); status != 0 {
		http.Error(w, message, status)
		return
	}
	if status, message := s.reserveRegisterRateLimits(ctx, ipHash); status != 0 {
		http.Error(w, message, status)
		return
	}

	passwordHash, err := hashPassword(body.Password)
	if err != nil {
		internalError(w, r, "hash register password", err)
		return
	}

	var token string
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		userID, err := queries.CreateUserWithPassword(ctx, database.CreateUserWithPasswordParams{
			Username:     username,
			PasswordHash: passwordHash,
		})
		if err != nil {
			return err
		}
		defaultBackupModel := modelsettings.DefaultBackupModel
		if err := queries.InitUserModelSettings(ctx, database.InitUserModelSettingsParams{
			UserID:      userID,
			MainModel:   modelsettings.DefaultMainModel,
			BackupModel: &defaultBackupModel,
			TtsModel:    modelsettings.DefaultTTSModel,
			TtsVoice:    modelsettings.DefaultTTSVoice,
		}); err != nil {
			return err
		}
		if err := scheduler.InitSystemSchedules(ctx, queries, userID); err != nil {
			return err
		}
		token, err = createSessionForUser(ctx, queries, userID)
		return err
	})
	if isUniqueViolation(err) {
		http.Error(w, "该用户名已被使用", http.StatusConflict)
		return
	}
	if err != nil {
		slog.Error("register account failed", "error", err)
		http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
		return
	}
	writeAdminJSON(w, authTokenResponse{Token: token, Username: username})
}

// loginAuthAccount 校验 Turnstile、登录限流与 Argon2id 密码哈希，通过后签发新会话令牌。
func (s *server) loginAuthAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var body struct {
		Username       string `json:"username"`
		Password       string `json:"password"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	username, validUsername := parseUsername(body.Username)
	if !validUsername || body.Password == "" || len(body.Password) > 128 {
		http.Error(w, "用户名或密码错误", http.StatusUnauthorized)
		return
	}

	clientIP, ipHash, ipValid := parseClientIPHash(r)
	if status, message := s.verifyAuthTurnstile(ctx, clientIP, ipHash, ipValid, body.TurnstileToken, "login"); status != 0 {
		http.Error(w, message, status)
		return
	}
	usernameHash := sha256.Sum256([]byte(username))
	if status, message := s.reserveLoginRateLimits(ctx, ipHash, usernameHash); status != 0 {
		http.Error(w, message, status)
		return
	}

	user, err := s.queries.GetUserByUsername(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		dummyVerifyPassword(body.Password)
		http.Error(w, "用户名或密码错误", http.StatusUnauthorized)
		return
	}
	if err != nil {
		slog.Error("query user by username failed", "error", err)
		http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
		return
	}
	if !verifyPassword(user.PasswordHash, body.Password) {
		http.Error(w, "用户名或密码错误", http.StatusUnauthorized)
		return
	}

	token, err := createSessionForUser(ctx, s.queries, user.ID)
	if err != nil {
		slog.Error("create login session failed", "user_id", user.ID, "error", err)
		http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
		return
	}
	writeAdminJSON(w, authTokenResponse{Token: token, Username: user.Username})
}

// updateAuthAccount 允许已登录用户修改用户名和/或修改密码（改密须验证当前密码）。
func (s *server) updateAuthAccount(w http.ResponseWriter, r *http.Request, session database.GetActiveSessionRow) {
	var body struct {
		Username        *string `json:"username"`
		CurrentPassword string  `json:"current_password"`
		NewPassword     string  `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}

	changingUsername := body.Username != nil
	changingPassword := body.NewPassword != ""
	if !changingUsername && !changingPassword {
		http.Error(w, "请提供要修改的用户名或新密码", http.StatusBadRequest)
		return
	}

	var parsedUsername string
	if changingUsername {
		var ok bool
		parsedUsername, ok = parseUsername(*body.Username)
		if !ok {
			http.Error(w, "用户名需为 2 到 64 个字符，且不能包含空格", http.StatusBadRequest)
			return
		}
	}
	if changingPassword {
		if !validatePassword(body.NewPassword) {
			http.Error(w, "新密码长度需为 8 到 128 位", http.StatusBadRequest)
			return
		}
	}

	var updatedUsername string
	var updatedHasPassword bool
	missingCurrentPassword := false
	wrongCurrentPassword := false
	err := pgx.BeginFunc(r.Context(), s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		current, err := queries.GetUserAuthForUpdate(r.Context(), session.UserID)
		if err != nil {
			return err
		}
		nextUsername := current.Username
		if changingUsername {
			nextUsername = parsedUsername
		}
		nextPasswordHash := current.PasswordHash
		if changingPassword {
			if current.PasswordHash != "" {
				if body.CurrentPassword == "" {
					missingCurrentPassword = true
					return nil
				}
				if !verifyPassword(current.PasswordHash, body.CurrentPassword) {
					wrongCurrentPassword = true
					return nil
				}
			}
			nextPasswordHash, err = hashPassword(body.NewPassword)
			if err != nil {
				return err
			}
		}
		if err := queries.UpdateUserCredentials(r.Context(), database.UpdateUserCredentialsParams{
			ID:           session.UserID,
			Username:     nextUsername,
			PasswordHash: nextPasswordHash,
		}); err != nil {
			return err
		}
		updatedUsername = nextUsername
		updatedHasPassword = nextPasswordHash != ""
		return nil
	})
	if missingCurrentPassword {
		http.Error(w, "请输入当前密码", http.StatusBadRequest)
		return
	}
	if wrongCurrentPassword {
		http.Error(w, "当前密码不正确", http.StatusBadRequest)
		return
	}
	if isUniqueViolation(err) {
		http.Error(w, "该用户名已被使用", http.StatusConflict)
		return
	}
	if err != nil {
		internalError(w, r, "update auth account", err)
		return
	}
	writeAdminJSON(w, authAccountResponse{
		Username:    updatedUsername,
		Phone:       maskPhoneForDisplay(session.Phone),
		HasPassword: updatedHasPassword,
	})
}

// devLogin 仅在 dev 环境下为固定测试账号签发普通会话，prod 直接拒绝。
func (s *server) devLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.appConfig.AppEnv != "dev" {
		http.Error(w, "当前环境不开放开发测试登录", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	devHash, err := hashPassword("dev-local-password")
	if err != nil {
		internalError(w, r, "hash dev password", err)
		return
	}
	var token string
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		userID, err := queries.UpsertDevUser(ctx, database.UpsertDevUserParams{
			Username:     devUserUsername,
			PasswordHash: devHash,
		})
		if err != nil {
			return err
		}
		defaultBackupModel := modelsettings.DefaultBackupModel
		if err := queries.InitUserModelSettings(ctx, database.InitUserModelSettingsParams{
			UserID:      userID,
			MainModel:   modelsettings.DefaultMainModel,
			BackupModel: &defaultBackupModel,
			TtsModel:    modelsettings.DefaultTTSModel,
			TtsVoice:    modelsettings.DefaultTTSVoice,
		}); err != nil {
			return err
		}
		if err := scheduler.InitSystemSchedules(ctx, queries, userID); err != nil {
			return err
		}
		token, err = createSessionForUser(ctx, queries, userID)
		return err
	})
	if err != nil {
		internalError(w, r, "create dev session", err)
		return
	}
	writeAdminJSON(w, authTokenResponse{Token: token, Username: devUserUsername})
}

// getAuthSession 返回当前有效会话对应的用户名与沙箱可用性。
func (s *server) getAuthSession(w http.ResponseWriter, r *http.Request, session database.GetActiveSessionRow) {
	sandboxAvailable, err := s.sandbox.Available(r.Context(), session.UserID)
	if err != nil {
		internalError(w, r, "check sandbox availability", err)
		return
	}
	if err := s.bindMediaSession(w, r, session.ID); err != nil {
		internalError(w, r, "bind media session", err)
		return
	}
	writeAdminJSON(w, authSessionResponse{
		Username:         session.Username,
		Phone:            maskPhoneForDisplay(session.Phone),
		HasPassword:      session.HasPassword,
		SMSLogin:         s.smsAuthEnabled(),
		SandboxAvailable: sandboxAvailable,
	})
}

// logoutAuthSession 删除当前设备的会话记录，不影响同账号其他已登录设备。
func (s *server) logoutAuthSession(w http.ResponseWriter, r *http.Request, session database.GetActiveSessionRow) {
	if err := s.queries.DeleteSession(r.Context(), session.ID); err != nil {
		internalError(w, r, "delete session", err)
		return
	}
	s.mediaCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// createSessionForUser 为指定用户签发新的 32 字节随机令牌并只将哈希写入 sessions 表。
func createSessionForUser(ctx context.Context, queries *database.Queries, userID uuid.UUID) (string, error) {
	token, tokenHash := generateOpaqueToken()
	if err := queries.CreateSession(ctx, database.CreateSessionParams{
		UserID:    userID,
		TokenHash: tokenHash[:],
	}); err != nil {
		return "", err
	}
	return token, nil
}

// generateOpaqueToken 生成 32 字节密码学随机令牌及其 SHA-256 哈希，数据库只保存哈希值。
func generateOpaqueToken() (string, [32]byte) {
	tokenBytes := make([]byte, 32)
	rand.Read(tokenBytes)
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	return token, sha256.Sum256([]byte(token))
}

func (s *server) findSession(ctx context.Context, token string) (database.GetActiveSessionRow, error) {
	tokenHash := sha256.Sum256([]byte(token))
	session, err := s.queries.GetActiveSession(ctx, tokenHash[:])
	if err != nil {
		return session, err
	}
	return session, s.queries.ExtendSession(ctx, session.ID)
}

// parseUsername 将用户输入去首尾空白并统一转小写，限制长度 2~64 字符且不含空白或控制字符。
func parseUsername(input string) (string, bool) {
	username := strings.ToLower(strings.TrimSpace(input))
	runeCount := utf8.RuneCountInString(username)
	if runeCount < 2 || runeCount > 64 || len(username) > 254 {
		return "", false
	}
	if strings.ContainsFunc(username, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", false
	}
	return username, true
}

// validatePassword 校验密码长度在 8 到 128 字节范围内（且不少于 8 个字符）。
func validatePassword(password string) bool {
	return utf8.RuneCountInString(password) >= 8 && len(password) <= 128
}

// isUniqueViolation 判断错误是否为 PostgreSQL 唯一约束冲突（SQLSTATE 23505）。
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// isUniqueConstraint 判断错误是否命中指定名称的 PostgreSQL 唯一约束或唯一索引（SQLSTATE 23505）。
func isUniqueConstraint(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

// internalError 记录带请求路由与可选 user_id 的服务端错误日志，并统一向客户端返回 500。
func internalError(w http.ResponseWriter, r *http.Request, message string, err error) {
	attrs := []any{"method", r.Method, "path", r.URL.Path, "error", err}
	if userID, ok := r.Context().Value(chatUserIDKey{}).(uuid.UUID); ok && userID != uuid.Nil {
		attrs = append(attrs, "user_id", userID)
	}
	slog.Error(message, attrs...)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}
