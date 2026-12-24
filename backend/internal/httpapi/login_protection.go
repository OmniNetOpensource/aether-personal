// 本文件在注册与登录边界校验 Cloudflare Turnstile，并用 PostgreSQL 共享窗口限制注册防刷与登录防爆破。

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
)

// parseClientIPHash 从 Worker 覆盖写入的专用 IP 头解析客户端地址，归一化 IPv4 并按 IPv6 /64 计算哈希。
func parseClientIPHash(r *http.Request) (netip.Addr, [32]byte, bool) {
	// 生产源站已由 Caddy 验证 Worker 凭证，专用 IP 头只由 Worker 覆盖写入。
	clientIP, err := netip.ParseAddr(r.Header.Get("X-Aether-Client-IP"))
	if err != nil || !clientIP.IsValid() {
		return netip.Addr{}, [32]byte{}, false
	}
	clientIP = clientIP.Unmap()
	ipKey := clientIP.String()
	if clientIP.Is6() {
		ipKey = netip.PrefixFrom(clientIP, 64).Masked().String()
	}
	return clientIP, sha256.Sum256([]byte(ipKey)), true
}

// verifyAuthTurnstile 在生产环境限制挑战尝试频率并向 Cloudflare Siteverify 校验一次性令牌与预期 action；dev 环境直接放行。
func (s *server) verifyAuthTurnstile(ctx context.Context, clientIP netip.Addr, ipHash [32]byte, ipValid bool, challengeToken, expectedAction string) (int, string) {
	if s.appConfig.AppEnv != "prod" {
		return 0, ""
	}
	if !ipValid || s.appConfig.TurnstileSiteKey == "" || s.appConfig.TurnstileSecretKey == "" || s.appConfig.TurnstileHostname == "" {
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	globalHash := sha256.Sum256(nil)
	// 先检查来源窗口，已被限流的来源不能继续消耗其他用户共享的验证容量。
	allowed, err := useLoginRateLimits(ctx, s.queries, []database.UseLoginRateLimitParams{
		{Scope: "challenge_ip_minute", KeyHash: ipHash[:], WindowSeconds: 60, MaxAttempts: 5},
		{Scope: "challenge_ip_hour", KeyHash: ipHash[:], WindowSeconds: 3600, MaxAttempts: 30},
		{Scope: "challenge_global", KeyHash: globalHash[:], WindowSeconds: 60, MaxAttempts: 100},
	})
	if err != nil {
		slog.Error("reserve auth challenge attempt failed", "error", err)
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	if !allowed {
		return http.StatusTooManyRequests, "请求过于频繁，请稍后再试"
	}
	// 清理也受全局尝试频率限制；无效挑战流量不能让旧计数永久残留。
	if err := s.queries.DeleteExpiredLoginRateLimits(ctx); err != nil {
		slog.Error("clean login rate limits failed", "error", err)
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	if challengeToken == "" || len(challengeToken) > 2048 {
		return http.StatusBadRequest, "安全验证已失效，请完成验证后重试"
	}

	// 浏览器令牌不是可信结果；只向固定的 Cloudflare 地址验证，不记录令牌或密钥。
	verificationContext, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	form := url.Values{
		"secret":   {s.appConfig.TurnstileSecretKey},
		"response": {challengeToken},
		"remoteip": {clientIP.String()},
	}
	request, err := http.NewRequestWithContext(
		verificationContext,
		http.MethodPost,
		"https://challenges.cloudflare.com/turnstile/v0/siteverify",
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := s.httpClient.Do(request)
	if err != nil {
		slog.Error("auth challenge verification unavailable")
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (16<<10)+1))
	var verification struct {
		Success  bool   `json:"success"`
		Hostname string `json:"hostname"`
		Action   string `json:"action"`
	}
	if err != nil || response.StatusCode != http.StatusOK || len(body) > 16<<10 || json.Unmarshal(body, &verification) != nil {
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	if !verification.Success || verification.Hostname != s.appConfig.TurnstileHostname || verification.Action != expectedAction {
		return http.StatusBadRequest, "安全验证已失效，请完成验证后重试"
	}
	return 0, ""
}

// reserveRegisterRateLimits 在生产环境限制同 IP 与全站注册频率，防止批量机刷建号。
func (s *server) reserveRegisterRateLimits(ctx context.Context, ipHash [32]byte) (int, string) {
	if s.appConfig.AppEnv != "prod" {
		return 0, ""
	}
	globalHash := sha256.Sum256(nil)
	allowed, err := useLoginRateLimits(ctx, s.queries, []database.UseLoginRateLimitParams{
		{Scope: "register_ip_hour", KeyHash: ipHash[:], WindowSeconds: 3600, MaxAttempts: 5},
		{Scope: "register_global_minute", KeyHash: globalHash[:], WindowSeconds: 60, MaxAttempts: 30},
		{Scope: "register_global_day", KeyHash: globalHash[:], WindowSeconds: 86400, MaxAttempts: 500},
	})
	if err != nil {
		slog.Error("reserve register rate limit failed", "error", err)
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	if !allowed {
		return http.StatusTooManyRequests, "请求过于频繁，请稍后再试"
	}
	return 0, ""
}

// reserveLoginRateLimits 在生产环境按来源 IP 与目标用户名限制登录尝试，防止密码暴力破解。
func (s *server) reserveLoginRateLimits(ctx context.Context, ipHash, usernameHash [32]byte) (int, string) {
	if s.appConfig.AppEnv != "prod" {
		return 0, ""
	}
	allowed, err := useLoginRateLimits(ctx, s.queries, []database.UseLoginRateLimitParams{
		{Scope: "login_ip_minute", KeyHash: ipHash[:], WindowSeconds: 60, MaxAttempts: 10},
		{Scope: "login_username_15m", KeyHash: usernameHash[:], WindowSeconds: 900, MaxAttempts: 10},
	})
	if err != nil {
		slog.Error("reserve login rate limit failed", "error", err)
		return http.StatusServiceUnavailable, "登录服务暂不可用，请稍后再试"
	}
	if !allowed {
		return http.StatusTooManyRequests, "尝试过于频繁，请稍后再试"
	}
	return 0, ""
}

// reserveSMSSendRateLimits 在生产环境按单手机号、来源 IP 与全站日预算四重限流，防止短信轰炸与恶意盗刷。
func (s *server) reserveSMSSendRateLimits(ctx context.Context, ipHash, phoneHash [32]byte, ipValid bool) (int, string) {
	if s.appConfig.AppEnv != "prod" {
		return 0, ""
	}
	globalHash := sha256.Sum256(nil)
	limits := []database.UseLoginRateLimitParams{
		{Scope: "sms_send_phone_minute", KeyHash: phoneHash[:], WindowSeconds: 60, MaxAttempts: 1},
		{Scope: "sms_send_phone_day", KeyHash: phoneHash[:], WindowSeconds: 86400, MaxAttempts: 10},
	}
	if ipValid {
		limits = append(limits, database.UseLoginRateLimitParams{
			Scope: "sms_send_ip_hour", KeyHash: ipHash[:], WindowSeconds: 3600, MaxAttempts: 10,
		})
	}
	limits = append(limits, database.UseLoginRateLimitParams{
		Scope: "sms_send_global_day", KeyHash: globalHash[:], WindowSeconds: 86400, MaxAttempts: 200,
	})
	allowed, err := useLoginRateLimits(ctx, s.queries, limits)
	if err != nil {
		slog.Error("reserve sms send rate limit failed", "error", err)
		return http.StatusServiceUnavailable, "短信服务暂不可用，请稍后再试"
	}
	if !allowed {
		return http.StatusTooManyRequests, "发送过于频繁，请稍后再试"
	}
	return 0, ""
}

// reserveSMSVerifyRateLimits 在生产环境限制验证码提交频次，防止暴力枚举 6 位数字验证码。
func (s *server) reserveSMSVerifyRateLimits(ctx context.Context, ipHash, phoneHash [32]byte, ipValid bool) (int, string) {
	if s.appConfig.AppEnv != "prod" {
		return 0, ""
	}
	limits := make([]database.UseLoginRateLimitParams, 0, 2)
	if ipValid {
		limits = append(limits, database.UseLoginRateLimitParams{
			Scope: "sms_verify_ip_minute", KeyHash: ipHash[:], WindowSeconds: 60, MaxAttempts: 10,
		})
	}
	limits = append(limits, database.UseLoginRateLimitParams{
		Scope: "sms_verify_phone_15m", KeyHash: phoneHash[:], WindowSeconds: 900, MaxAttempts: 10,
	})
	allowed, err := useLoginRateLimits(ctx, s.queries, limits)
	if err != nil {
		slog.Error("reserve sms verify rate limit failed", "error", err)
		return http.StatusServiceUnavailable, "验证服务暂不可用，请稍后再试"
	}
	if !allowed {
		return http.StatusTooManyRequests, "尝试过于频繁，请稍后再试"
	}
	return 0, ""
}

// useLoginRateLimits 依序占用多个共享窗口；任一窗口达上限立即返回 false。
func useLoginRateLimits(ctx context.Context, queries *database.Queries, limits []database.UseLoginRateLimitParams) (bool, error) {
	for _, limit := range limits {
		rows, err := queries.UseLoginRateLimit(ctx, limit)
		if err != nil || rows == 0 {
			return false, err
		}
	}
	return true, nil
}
