// 本文件提供中国大陆手机号短信验证码登录/自动建号与已登录绑定接口，生产直调阿里云号码认证（Dypnsapi）短信认证 API，本地 dev 走 Redis 短期哈希与日志打印。

package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/aliyun"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/modelsettings"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	aliyunDypnsHost         = "dypnsapi.aliyuncs.com"
	aliyunDypnsAPIVersion   = "2017-05-25"
	aliyunSMSTimeout        = 10 * time.Second
	smsCodeValidTTL         = 5 * time.Minute
	smsDevMaxVerifyAttempts = 5
	usersPhoneUniqueIndex   = "users_phone_unique_idx"
)

// devSMSVerifyScript 原子校验本地开发短信验证码哈希：错误时递增失败次数并在达上限后作废，匹配时立即销毁防止重放。
var devSMSVerifyScript = redis.NewScript(`
local stored = redis.call('HGET', KEYS[1], 'hash')
if not stored then
  return 0
end
if stored == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
local attempts = redis.call('HINCRBY', KEYS[1], 'attempts', 1)
if attempts >= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[1])
end
return 0
`)

// smsAuthEnabled 返回当前实例是否允许使用手机验证码登录与绑定（生产须完整配置阿里云短信认证，dev 可直接走日志联调）。
func (s *server) smsAuthEnabled() bool {
	return s.appConfig.SMS.Enabled() || s.appConfig.AppEnv == "dev"
}

// sendLoginSMSCode 校验手机号、Turnstile 与多级发码限流后下发 6 位登录/注册验证码。
func (s *server) sendLoginSMSCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.smsAuthEnabled() {
		http.Error(w, "当前未启用手机验证码登录", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var body struct {
		Phone          string `json:"phone"`
		TurnstileToken string `json:"turnstile_token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	e164, national, ok := parseChinaMainlandPhone(body.Phone)
	if !ok {
		http.Error(w, "请输入正确的 11 位中国大陆手机号", http.StatusBadRequest)
		return
	}

	clientIP, ipHash, ipValid := parseClientIPHash(r)
	if status, message := s.verifyAuthTurnstile(ctx, clientIP, ipHash, ipValid, body.TurnstileToken, "sms_send"); status != 0 {
		http.Error(w, message, status)
		return
	}
	phoneHash := sha256.Sum256([]byte(e164))
	if status, message := s.reserveSMSSendRateLimits(ctx, ipHash, phoneHash, ipValid); status != 0 {
		http.Error(w, message, status)
		return
	}
	if status, message := s.dispatchSMSCode(ctx, e164, national); status != 0 {
		http.Error(w, message, status)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// verifyLoginSMSCode 核验手机验证码；手机号已存在则直接签发会话，不存在则自动建号并初始化默认设置与日程。
func (s *server) verifyLoginSMSCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.smsAuthEnabled() {
		http.Error(w, "当前未启用手机验证码登录", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var body struct {
		Phone string `json:"phone"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	e164, national, ok := parseChinaMainlandPhone(body.Phone)
	if !ok {
		http.Error(w, "请输入正确的 11 位中国大陆手机号", http.StatusBadRequest)
		return
	}
	code, ok := parseSMSCode(body.Code)
	if !ok {
		http.Error(w, "请输入 6 位数字验证码", http.StatusBadRequest)
		return
	}

	_, ipHash, ipValid := parseClientIPHash(r)
	phoneHash := sha256.Sum256([]byte(e164))
	if status, message := s.reserveSMSVerifyRateLimits(ctx, ipHash, phoneHash, ipValid); status != 0 {
		http.Error(w, message, status)
		return
	}
	passed, status, message := s.checkSMSCode(ctx, e164, national, code)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	if !passed {
		http.Error(w, "验证码错误或已过期", http.StatusBadRequest)
		return
	}

	user, err := s.queries.GetUserByPhone(ctx, &e164)
	if err == nil {
		token, err := createSessionForUser(ctx, s.queries, user.ID)
		if err != nil {
			slog.Error("create sms login session failed", "user_id", user.ID, "error", err)
			http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
			return
		}
		writeAdminJSON(w, authTokenResponse{Token: token, Username: user.Username})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		slog.Error("query user by phone failed", "error", err)
		http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
		return
	}

	token, username, err := s.createUserWithPhoneAndSession(ctx, e164, national)
	if err != nil {
		slog.Error("register phone account failed", "error", err)
		http.Error(w, "服务暂时不可用，请稍后重试", http.StatusInternalServerError)
		return
	}
	writeAdminJSON(w, authTokenResponse{Token: token, Username: username})
}

// sendBindPhoneSMSCode 为已登录账号发送绑定/换绑手机号验证码，提前拒绝同号重复绑定或已被他人占用的手机号。
func (s *server) sendBindPhoneSMSCode(w http.ResponseWriter, r *http.Request, session database.GetActiveSessionRow) {
	if !s.smsAuthEnabled() {
		http.Error(w, "当前未启用手机验证码服务", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Phone string `json:"phone"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	e164, national, ok := parseChinaMainlandPhone(body.Phone)
	if !ok {
		http.Error(w, "请输入正确的 11 位中国大陆手机号", http.StatusBadRequest)
		return
	}
	if session.Phone != nil && *session.Phone == e164 {
		http.Error(w, "该手机号已绑定到当前账号", http.StatusBadRequest)
		return
	}
	existing, err := s.queries.GetUserByPhone(r.Context(), &e164)
	if err == nil && existing.ID != session.UserID {
		http.Error(w, "该手机号已绑定其他账号", http.StatusConflict)
		return
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internalError(w, r, "check phone availability", err)
		return
	}

	_, ipHash, ipValid := parseClientIPHash(r)
	phoneHash := sha256.Sum256([]byte(e164))
	if status, message := s.reserveSMSSendRateLimits(r.Context(), ipHash, phoneHash, ipValid); status != 0 {
		http.Error(w, message, status)
		return
	}
	if status, message := s.dispatchSMSCode(r.Context(), e164, national); status != 0 {
		http.Error(w, message, status)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// bindAccountPhone 校验绑定验证码后将中国大陆手机号绑定到当前登录账号，并发占用返回 409。
func (s *server) bindAccountPhone(w http.ResponseWriter, r *http.Request, session database.GetActiveSessionRow) {
	if !s.smsAuthEnabled() {
		http.Error(w, "当前未启用手机验证码服务", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Phone string `json:"phone"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	e164, national, ok := parseChinaMainlandPhone(body.Phone)
	if !ok {
		http.Error(w, "请输入正确的 11 位中国大陆手机号", http.StatusBadRequest)
		return
	}
	code, ok := parseSMSCode(body.Code)
	if !ok {
		http.Error(w, "请输入 6 位数字验证码", http.StatusBadRequest)
		return
	}

	_, ipHash, ipValid := parseClientIPHash(r)
	phoneHash := sha256.Sum256([]byte(e164))
	if status, message := s.reserveSMSVerifyRateLimits(r.Context(), ipHash, phoneHash, ipValid); status != 0 {
		http.Error(w, message, status)
		return
	}
	passed, status, message := s.checkSMSCode(r.Context(), e164, national, code)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	if !passed {
		http.Error(w, "验证码错误或已过期", http.StatusBadRequest)
		return
	}

	if err := s.queries.UpdateUserPhone(r.Context(), database.UpdateUserPhoneParams{
		ID:    session.UserID,
		Phone: &e164,
	}); err != nil {
		if isUniqueViolation(err) {
			http.Error(w, "该手机号已绑定其他账号", http.StatusConflict)
			return
		}
		internalError(w, r, "update user phone", err)
		return
	}
	writeAdminJSON(w, authAccountResponse{
		Username:    session.Username,
		Phone:       maskPhoneForDisplay(&e164),
		HasPassword: session.HasPassword,
	})
}

// createUserWithPhoneAndSession 在事务内为新手机号创建账号并初始化默认模型与系统日程；遇到用户名撞名自动追加短后缀，遇到同号并发建号则回查并签发会话。
func (s *server) createUserWithPhoneAndSession(ctx context.Context, e164, national string) (string, string, error) {
	const maxUsernameAttempts = 5
	for attempt := range maxUsernameAttempts {
		candidate := national
		if attempt > 0 {
			suffixBytes := make([]byte, 2)
			rand.Read(suffixBytes)
			candidate = national + "_" + hex.EncodeToString(suffixBytes)
		}

		var token string
		err := pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
			queries := database.New(tx)
			userID, err := queries.CreateUserWithPhone(ctx, database.CreateUserWithPhoneParams{
				Username: candidate,
				Phone:    &e164,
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
		if err == nil {
			return token, candidate, nil
		}
		if isUniqueConstraint(err, usersPhoneUniqueIndex) {
			existing, lookupErr := s.queries.GetUserByPhone(ctx, &e164)
			if lookupErr != nil {
				return "", "", lookupErr
			}
			token, sessionErr := createSessionForUser(ctx, s.queries, existing.ID)
			return token, existing.Username, sessionErr
		}
		if isUniqueViolation(err) {
			continue
		}
		return "", "", err
	}
	return "", "", errors.New("exhausted username attempts for phone registration")
}

// dispatchSMSCode 按部署配置路由短信发码：已配置阿里云凭据时直调 Dypnsapi，dev 未配置时生成 6 位码写 Redis 并打印日志。
func (s *server) dispatchSMSCode(ctx context.Context, e164, national string) (int, string) {
	if s.smsClient != nil {
		return s.sendAliyunSMSCode(ctx, national)
	}
	if s.appConfig.AppEnv != "dev" {
		return http.StatusServiceUnavailable, "短信服务暂不可用，请稍后再试"
	}
	code := generateSixDigitCode()
	key := devSMSRedisKey(e164)
	codeHash := hashDevSMSCode(e164, code)
	pipe := s.redisClient.TxPipeline()
	pipe.HSet(ctx, key, "hash", codeHash, "attempts", 0)
	pipe.Expire(ctx, key, smsCodeValidTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		slog.Error("store dev sms code failed", "error", err)
		return http.StatusServiceUnavailable, "短信服务暂不可用，请稍后再试"
	}
	slog.Info("dev sms verification code", "phone", e164, "code", code)
	return 0, ""
}

// checkSMSCode 按部署配置核验短信验证码：已配置阿里云凭据时直调 CheckSmsVerifyCode，dev 未配置时原子核销 Redis 哈希。
func (s *server) checkSMSCode(ctx context.Context, e164, national, code string) (bool, int, string) {
	if s.smsClient != nil {
		return s.verifyAliyunSMSCode(ctx, national, code)
	}
	if s.appConfig.AppEnv != "dev" {
		return false, http.StatusServiceUnavailable, "短信服务暂不可用，请稍后再试"
	}
	res, err := devSMSVerifyScript.Run(ctx, s.redisClient, []string{devSMSRedisKey(e164)}, hashDevSMSCode(e164, code), smsDevMaxVerifyAttempts).Int()
	if err != nil {
		slog.Error("verify dev sms code failed", "error", err)
		return false, http.StatusServiceUnavailable, "短信服务暂不可用，请稍后再试"
	}
	return res == 1, 0, ""
}

// sendAliyunSMSCode 调用阿里云号码认证 SendSmsVerifyCode 接口由平台生成并下发 6 位纯数字验证码。
func (s *server) sendAliyunSMSCode(ctx context.Context, national string) (int, string) {
	var resp struct {
		Success   bool   `json:"Success"`
		Code      string `json:"Code"`
		Message   string `json:"Message"`
		RequestID string `json:"RequestId"`
	}
	err := s.smsClient.Call(ctx, aliyunDypnsHost, aliyunDypnsAPIVersion, "SendSmsVerifyCode", map[string]string{
		"PhoneNumber":     national,
		"CountryCode":     "86",
		"SignName":        s.appConfig.SMS.SignName,
		"TemplateCode":    s.appConfig.SMS.TemplateCode,
		"TemplateParam":   `{"code":"##code##","min":"5"}`,
		"CodeLength":      "6",
		"CodeType":        "1",
		"ValidTime":       "300",
		"Interval":        "60",
		"DuplicatePolicy": "1",
	}, &resp)
	if err != nil {
		if isAliyunRateLimitError(err) {
			return http.StatusTooManyRequests, "发送过于频繁，请稍后再试"
		}
		slog.Error("aliyun SendSmsVerifyCode request failed", "error", err)
		return http.StatusServiceUnavailable, "短信服务暂不可用，请稍后再试"
	}
	if resp.Code != "OK" {
		if isAliyunRateLimitCode(resp.Code) {
			return http.StatusTooManyRequests, "发送过于频繁，请稍后再试"
		}
		slog.Error("aliyun SendSmsVerifyCode rejected", "code", resp.Code, "message", resp.Message, "request_id", resp.RequestID)
		return http.StatusServiceUnavailable, "短信发送失败，请稍后再试"
	}
	return 0, ""
}

// verifyAliyunSMSCode 调用阿里云号码认证 CheckSmsVerifyCode 接口核验验证码，仅在 Code=OK 且 VerifyResult=PASS 时放行。
func (s *server) verifyAliyunSMSCode(ctx context.Context, national, code string) (bool, int, string) {
	var resp struct {
		Success   bool   `json:"Success"`
		Code      string `json:"Code"`
		Message   string `json:"Message"`
		RequestID string `json:"RequestId"`
		Model     struct {
			VerifyResult string `json:"VerifyResult"`
		} `json:"Model"`
	}
	err := s.smsClient.Call(ctx, aliyunDypnsHost, aliyunDypnsAPIVersion, "CheckSmsVerifyCode", map[string]string{
		"PhoneNumber": national,
		"CountryCode": "86",
		"VerifyCode":  code,
	}, &resp)
	if err != nil {
		slog.Error("aliyun CheckSmsVerifyCode request failed", "error", err)
		return false, http.StatusServiceUnavailable, "验证服务暂不可用，请稍后再试"
	}
	if resp.Code != "OK" {
		if resp.Code == "isv.VALIDATE_FAIL" || resp.Code == "biz.EXPIRED" {
			return false, 0, ""
		}
		slog.Error("aliyun CheckSmsVerifyCode rejected", "code", resp.Code, "message", resp.Message, "request_id", resp.RequestID)
		return false, http.StatusServiceUnavailable, "验证服务暂不可用，请稍后再试"
	}
	return strings.EqualFold(resp.Model.VerifyResult, "PASS"), 0, ""
}

// isAliyunRateLimitError 判断阿里云 OpenAPI 错误是否为短信频控触发。
func isAliyunRateLimitError(err error) bool {
	var apiErr *aliyun.APIError
	return errors.As(err, &apiErr) && isAliyunRateLimitCode(apiErr.Code)
}

// isAliyunRateLimitCode 识别号码认证与短信网关常见的频控业务码。
func isAliyunRateLimitCode(code string) bool {
	switch code {
	case "biz.FREQUENCY", "isv.BUSINESS_LIMIT_CONTROL", "Throttling", "Throttling.User":
		return true
	default:
		return false
	}
}

// parseChinaMainlandPhone 解析并归一化中国大陆 11 位手机号，返回 E.164（+86...）与 11 位本地号码。
func parseChinaMainlandPhone(input string) (e164, national string, ok bool) {
	cleaned := strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(strings.TrimSpace(input))
	cleaned = strings.TrimPrefix(cleaned, "+")
	if strings.HasPrefix(cleaned, "86") && len(cleaned) == 13 {
		cleaned = cleaned[2:]
	}
	if len(cleaned) != 11 || cleaned[0] != '1' || cleaned[1] < '3' || cleaned[1] > '9' {
		return "", "", false
	}
	for i := range len(cleaned) {
		if cleaned[i] < '0' || cleaned[i] > '9' {
			return "", "", false
		}
	}
	return "+86" + cleaned, cleaned, true
}

// parseSMSCode 校验输入为恰好 6 位 ASCII 数字的短信验证码。
func parseSMSCode(input string) (string, bool) {
	code := strings.TrimSpace(input)
	if len(code) != 6 {
		return "", false
	}
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return "", false
		}
	}
	return code, true
}

// maskPhoneForDisplay 将已存储的 E.164 中国大陆手机号脱敏为 138****8000 格式供前端展示。
func maskPhoneForDisplay(phone *string) string {
	if phone == nil || *phone == "" {
		return ""
	}
	_, national, ok := parseChinaMainlandPhone(*phone)
	if !ok {
		return *phone
	}
	return national[:3] + "****" + national[7:]
}

// generateSixDigitCode 使用密码学随机源生成 6 位本地开发短信验证码。
func generateSixDigitCode() string {
	var raw [4]byte
	rand.Read(raw[:])
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(raw[:])%1000000)
}

func devSMSRedisKey(e164 string) string {
	sum := sha256.Sum256([]byte(e164))
	return "aether:dev_sms:" + hex.EncodeToString(sum[:16])
}

func hashDevSMSCode(e164, code string) string {
	sum := sha256.Sum256([]byte(e164 + ":" + code))
	return hex.EncodeToString(sum[:])
}
