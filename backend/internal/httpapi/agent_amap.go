// 本文件实现高德地图透明凭据代理 GET /api/agent/v1/amap/{path...}：校验仅限地图的短期令牌、精确放行 7 条路径并补齐 AMAP_API_KEY，不向沙箱暴露真实密钥也不记录用户查询隐私。

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/sandbox"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
)

const (
	amapProxyPrefix      = "/api/agent/v1/amap"
	amapUpstreamBaseURL  = "https://restapi.amap.com"
	amapRequestTimeout   = 20 * time.Second
	amapMaxResponseBytes = 8 << 20

	amapRateWindow       = time.Minute
	amapUserRateLimit    = 60
	amapGlobalRateLimit  = 180
	amapGlobalRateKey    = "ratelimit:amap:global"
	amapUserRateKeyStart = "ratelimit:amap:user:"
)

// amapAllowedPaths 精确白名单覆盖地点搜索、四种路线规划与公交城市编码逆地理编码共 7 条路径。
var amapAllowedPaths = map[string]struct{}{
	"/v5/place/text":                   {},
	"/v5/place/around":                 {},
	"/v5/direction/driving":            {},
	"/v5/direction/walking":            {},
	"/v5/direction/bicycling":          {},
	"/v5/direction/transit/integrated": {},
	"/v3/geocode/regeo":                {},
}

// amapRateLimitLua 原子递增固定时间窗口计数并在首次写入时设置过期，避免崩溃留下永不过期的限流键。
const amapRateLimitLua = `
local count = redis.call("INCR", KEYS[1])
if count == 1 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return count
`

// proxyAmapRequest 校验仅限地图的短期执行令牌、路径与参数后，向高德固定上游转发 GET 请求并原样返回 JSON。
func (s *server) proxyAmapRequest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	// 1. 校验仅限 amap 作用域的短期执行令牌，拒绝复用其他业务的令牌。
	rawToken, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || rawToken == "" {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
		return
	}
	grant, err := s.execTokens.Verify(r.Context(), rawToken, sandbox.ScopeAmap)
	if errors.Is(err, sandbox.ErrExecTokenInvalid) {
		http.Error(w, "invalid or expired token", http.StatusUnauthorized)
		return
	}
	if errors.Is(err, sandbox.ErrExecTokenForbidden) {
		http.Error(w, "forbidden token scope", http.StatusForbidden)
		return
	}
	if err != nil {
		slog.Error("verify amap exec token failed", "error", err)
		http.Error(w, "token store unavailable", http.StatusServiceUnavailable)
		return
	}

	// 2. 用原始转义路径精确匹配 7 条白名单，拦截 %2F、.. 与非规范路径。
	amapPath, ok := strings.CutPrefix(r.URL.EscapedPath(), amapProxyPrefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if _, allowed := amapAllowedPaths[amapPath]; !allowed {
		http.NotFound(w, r)
		return
	}

	// 3. 清洗并重建查询参数，拒绝重复键及客户端自带的鉴权或回调字段。
	cleanQuery, err := sanitizeAmapQuery(r.URL.RawQuery)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// 4. 加载部署级高德密钥并执行单用户与全局限流，防止沙箱脚本死循环刷爆额度。
	creds, err := s.services.Load(services.Amap)
	if errors.Is(err, services.ErrNotConfigured) {
		http.Error(w, "amap service is not configured", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		slog.Error("load amap credentials failed", "user_id", grant.UserID, "path", amapPath, "error", err)
		http.Error(w, "amap service unavailable", http.StatusServiceUnavailable)
		return
	}
	allowed, err := s.allowAmapRate(r.Context(), grant.UserID)
	if err != nil {
		slog.Error("check amap rate limit failed", "user_id", grant.UserID, "path", amapPath, "error", err)
		http.Error(w, "rate limiter unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "amap rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	// 5. 构造固定上游请求，注入真实 key 且不透传任何客户端请求头。
	cleanQuery.Set("key", creds.APIKey)
	upstreamURL := amapUpstreamBaseURL + amapPath + "?" + cleanQuery.Encode()
	upstreamReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upstreamURL, nil)
	if err != nil {
		slog.Error("build amap upstream request failed", "user_id", grant.UserID, "path", amapPath)
		http.Error(w, "invalid upstream request", http.StatusInternalServerError)
		return
	}
	upstreamReq.Header.Set("Accept", "application/json")

	upstreamResp, err := s.amapHTTPClient.Do(upstreamReq)
	if err != nil {
		// Go 的 *url.Error 默认包含带 ?key= 的完整 URL，必须剥离 URL 后再打日志。
		cause := stripURLError(err)
		slog.Warn("amap upstream request failed", "user_id", grant.UserID, "path", amapPath, "error", cause)
		if errors.Is(cause, context.DeadlineExceeded) {
			http.Error(w, "amap upstream timeout", http.StatusGatewayTimeout)
			return
		}
		http.Error(w, "amap upstream request failed", http.StatusBadGateway)
		return
	}
	defer upstreamResp.Body.Close()

	// 拒绝任何 3xx 重定向，防止上游 Location 头携带或外泄查询参数中的 key。
	if upstreamResp.StatusCode >= 300 && upstreamResp.StatusCode < 400 {
		slog.Warn("amap upstream returned unexpected redirect", "user_id", grant.UserID, "path", amapPath, "status", upstreamResp.StatusCode)
		http.Error(w, "unexpected amap redirect", http.StatusBadGateway)
		return
	}

	// Go http.Transport 默认自动透明解压 gzip，LimitReader 同时限制解压后体积不超过 8 MiB。
	body, err := io.ReadAll(io.LimitReader(upstreamResp.Body, amapMaxResponseBytes+1))
	if err != nil {
		slog.Warn("read amap upstream response failed", "user_id", grant.UserID, "path", amapPath, "error", err)
		http.Error(w, "read amap response failed", http.StatusBadGateway)
		return
	}
	if len(body) > amapMaxResponseBytes {
		slog.Warn("amap upstream response exceeded limit", "user_id", grant.UserID, "path", amapPath)
		http.Error(w, "amap response exceeds 8 MiB", http.StatusBadGateway)
		return
	}
	if !json.Valid(body) {
		slog.Warn("amap upstream returned non-json body", "user_id", grant.UserID, "path", amapPath, "status", upstreamResp.StatusCode)
		http.Error(w, "amap returned invalid json", http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(upstreamResp.StatusCode)
	_, _ = w.Write(body)
}

// sanitizeAmapQuery 解析并重建高德查询参数，拒绝重复参数及客户端传入的 key/callback/output/sig 字段。
func sanitizeAmapQuery(rawQuery string) (url.Values, error) {
	parsed, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, errors.New("invalid query string")
	}
	clean := url.Values{}
	for name, values := range parsed {
		if len(values) != 1 {
			return nil, errors.New("duplicate query parameter is not allowed")
		}
		switch strings.ToLower(name) {
		case "key", "callback", "output", "sig":
			return nil, errors.New("reserved query parameter is not allowed")
		}
		clean.Set(name, values[0])
	}
	clean.Set("output", "json")
	return clean, nil
}

// allowAmapRate 按单用户与全局两个固定 1 分钟窗口检查高德转发配额。
func (s *server) allowAmapRate(ctx context.Context, userID uuid.UUID) (bool, error) {
	windowMS := amapRateWindow.Milliseconds()
	userCount, err := s.redisClient.Eval(ctx, amapRateLimitLua, []string{amapUserRateKeyStart + userID.String()}, windowMS).Int64()
	if err != nil {
		return false, err
	}
	if userCount > amapUserRateLimit {
		return false, nil
	}
	globalCount, err := s.redisClient.Eval(ctx, amapRateLimitLua, []string{amapGlobalRateKey}, windowMS).Int64()
	if err != nil {
		return false, err
	}
	return globalCount <= amapGlobalRateLimit, nil
}

// stripURLError 剥离 Go *url.Error 中包含完整请求地址的包装层，防止上游查询参数中的密钥进入日志。
func stripURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}
