// 本文件负责管理员鉴权：使用 Go 标准库校验 Cloudflare Access 签发的 RS256 JWT（含 JWKS 公钥缓存与轮换刷新），并在 dev 未配置时放行本地调试。

package httpapi

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	cfAccessJWTHeader  = "Cf-Access-Jwt-Assertion"
	cfCertsTTL         = time.Hour
	cfCertsMinCooldown = 10 * time.Second
	cfJWTClockSkewSec  = 30
)

// cfAccessVerifier 校验 Cloudflare Access 注入的 RS256 JWT，并缓存团队公钥集合以支持无感密钥轮换。
type cfAccessVerifier struct {
	issuer     string
	certsURL   string
	aud        string
	httpClient *http.Client

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
	refreshMu sync.Mutex
}

// newCFAccessVerifier 根据团队域名与 Audience Tag 构造校验器；未配置时返回 nil。
func newCFAccessVerifier(teamDomain, aud string, httpClient *http.Client) *cfAccessVerifier {
	if teamDomain == "" || aud == "" {
		return nil
	}
	issuer := "https://" + teamDomain
	return &cfAccessVerifier{
		issuer:     issuer,
		certsURL:   issuer + "/cdn-cgi/access/certs",
		aud:        aud,
		httpClient: httpClient,
	}
}

type cfJWTHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// cfJWTAudience 兼容标准 JWT 的数组与单字符串 aud 编码。
type cfJWTAudience []string

func (a *cfJWTAudience) UnmarshalJSON(data []byte) error {
	var list []string
	if err := json.Unmarshal(data, &list); err == nil {
		*a = list
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*a = []string{single}
		return nil
	}
	return errors.New("invalid aud claim")
}

type adminActorContextKey struct{}

// adminActor 从请求上下文读取经 Cloudflare Access（或本地 dev）识别的管理员标识，供审计日志记录。
func adminActor(ctx context.Context) string {
	if actor, ok := ctx.Value(adminActorContextKey{}).(string); ok && actor != "" {
		return actor
	}
	return "unknown"
}

type cfJWTClaims struct {
	Iss        string        `json:"iss"`
	Aud        cfJWTAudience `json:"aud"`
	Exp        int64         `json:"exp"`
	Nbf        int64         `json:"nbf"`
	Email      string        `json:"email"`
	CommonName string        `json:"common_name"`
	Sub        string        `json:"sub"`
}

// verify 解析并校验单个 Cloudflare Access JWT 的算法、签发者、受众、有效期与 RS256 签名，返回操作者标识。
func (v *cfAccessVerifier) verify(ctx context.Context, rawToken string) (string, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed jwt")
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", fmt.Errorf("decode jwt header: %w", err)
	}
	var header cfJWTHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return "", fmt.Errorf("parse jwt header: %w", err)
	}
	if header.Alg != "RS256" || header.Kid == "" {
		return "", errors.New("unsupported jwt header")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode jwt payload: %w", err)
	}
	var claims cfJWTClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return "", fmt.Errorf("parse jwt payload: %w", err)
	}

	now := time.Now().Unix()
	if claims.Iss != v.issuer {
		return "", errors.New("unexpected issuer")
	}
	if !slices.Contains(claims.Aud, v.aud) {
		return "", errors.New("unexpected audience")
	}
	if claims.Exp == 0 || now > claims.Exp+cfJWTClockSkewSec {
		return "", errors.New("token expired")
	}
	if claims.Nbf > 0 && now+cfJWTClockSkewSec < claims.Nbf {
		return "", errors.New("token not yet valid")
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", fmt.Errorf("decode jwt signature: %w", err)
	}

	pubKey, err := v.keyForID(ctx, header.Kid)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return "", errors.New("invalid jwt signature")
	}
	for _, candidate := range []string{claims.Email, claims.CommonName, claims.Sub} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed, nil
		}
	}
	return "cloudflare-access", nil
}

// keyForID 从内存缓存查找公钥；缓存过期或遇到新 kid 时在互斥锁与冷却时间内向 Cloudflare 刷新 JWKS。
func (v *cfAccessVerifier) keyForID(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	key := v.keys[kid]
	fresh := time.Since(v.fetchedAt) < cfCertsTTL
	v.mu.RUnlock()
	if key != nil && fresh {
		return key, nil
	}

	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	v.mu.RLock()
	key = v.keys[kid]
	recentlyFetched := time.Since(v.fetchedAt) < cfCertsMinCooldown
	fresh = time.Since(v.fetchedAt) < cfCertsTTL
	v.mu.RUnlock()
	if key != nil && fresh {
		return key, nil
	}
	if recentlyFetched {
		if key != nil {
			return key, nil
		}
		return nil, errors.New("unknown jwt key id")
	}

	keys, err := v.fetchJWKS(ctx)
	if err != nil {
		if key != nil {
			slog.Warn("refresh cloudflare access jwks failed, using cached key", "error", err)
			return key, nil
		}
		return nil, fmt.Errorf("fetch cloudflare access jwks: %w", err)
	}

	v.mu.Lock()
	v.keys = keys
	v.fetchedAt = time.Now()
	v.mu.Unlock()

	key = keys[kid]
	if key == nil {
		return nil, errors.New("unknown jwt key id")
	}
	return key, nil
}

// fetchJWKS 从 Cloudflare Access 证书端点读取并解析全部 RSA 公钥。
func (v *cfAccessVerifier) fetchJWKS(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.certsURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("certs endpoint returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey, len(payload.Keys))
	for _, jwk := range payload.Keys {
		if jwk.Kty != "RSA" || jwk.Kid == "" || jwk.N == "" || jwk.E == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil {
			continue
		}
		n := new(big.Int).SetBytes(nBytes)
		e := new(big.Int).SetBytes(eBytes)
		if n.Sign() <= 0 || !e.IsInt64() || e.Int64() <= 1 {
			continue
		}
		keys[jwk.Kid] = &rsa.PublicKey{N: n, E: int(e.Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("no valid rsa keys in jwks")
	}
	return keys, nil
}

// requireAdmin 保护全部管理接口：生产必须携带合法 Cloudflare Access JWT，本地 dev 未配置时直接放行。
func (s *server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.cfAccess == nil {
			if s.appConfig.AppEnv == "dev" {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), adminActorContextKey{}, "dev-local")))
				return
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		token := strings.TrimSpace(r.Header.Get(cfAccessJWTHeader))
		if token == "" || len(token) > 8192 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		actor, err := s.cfAccess.verify(r.Context(), token)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), adminActorContextKey{}, actor)))
	})
}
