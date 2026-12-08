// 本文件基于 Go 标准库实现 Web Push 核心协议：VAPID 密钥解析与 ES256 签名（RFC 8292）、aes128gcm 端到端载荷加密（RFC 8291/8188）及防 SSRF 校验。

package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	// maxEndpointLength 限制单个推送端点 URL 长度，防止异常长串占库或滥用。
	maxEndpointLength = 2048
	// maxPlaintextBytes 限制加密前的明文上限，确保加上 86 字节编码头、分隔符与 16 字节 GCM 标签后严格低于 4096 字节协议上限。
	maxPlaintextBytes = 3800
	// recordSize 是 RFC 8188 单条 aes128gcm 记录的大小上限。
	recordSize uint32 = 4096
	// pushTTLSeconds 告诉厂商推送服务离线设备保留通知 24 小时。
	pushTTLSeconds = "86400"
	// vapidTokenLifetime 是单次 VAPID JWT 有效期（协议上限 24 小时，12 小时兼顾时钟偏差）。
	vapidTokenLifetime = 12 * time.Hour
)

// Config 保存部署级 VAPID 密钥对与身份标识；全部留空表示未启用 Web Push。
type Config struct {
	PublicKey  string
	PrivateKey string
	Subject    string
}

// Subscription 表示单台浏览器设备提交的 Web Push 订阅参数。
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// Payload 是发送给前端 Service Worker 的通知载荷。
type Payload struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	URL     string `json:"url"`
	Tag     string `json:"tag,omitempty"`
	Urgency string `json:"-"`
}

// parsedVAPID 保存校验后的 VAPID 私钥、规范化 Base64URL 公钥与 Subject。
type parsedVAPID struct {
	privateKey *ecdsa.PrivateKey
	publicKey  string
	subject    string
}

// errSubscriptionGone 表示推送服务明确返回 404/410，调用方应从数据库清理该失效订阅。
var errSubscriptionGone = errors.New("push subscription expired or unsubscribed")

// ValidateConfig 校验 VAPID 配置完整性、曲线私钥与公钥匹配关系及 Subject 格式；全空返回 (false, nil)。
func ValidateConfig(cfg Config) (bool, error) {
	parsed, err := parseVAPID(cfg)
	if err != nil {
		return false, err
	}
	return parsed != nil, nil
}

// parseVAPID 解析并校验 VAPID 公私钥对和 Subject；全部留空时返回 (nil, nil)。
func parseVAPID(cfg Config) (*parsedVAPID, error) {
	pubRaw := strings.TrimSpace(cfg.PublicKey)
	privRaw := strings.TrimSpace(cfg.PrivateKey)
	subRaw := strings.TrimSpace(cfg.Subject)
	if pubRaw == "" && privRaw == "" && subRaw == "" {
		return nil, nil
	}
	if pubRaw == "" || privRaw == "" {
		return nil, fmt.Errorf("VAPID_PUBLIC_KEY and VAPID_PRIVATE_KEY must both be set")
	}
	pubBytes, err := decodeBase64URL(pubRaw)
	if err != nil || len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, fmt.Errorf("VAPID_PUBLIC_KEY must be an uncompressed 65-byte P-256 public key in base64url")
	}
	privBytes, err := decodeBase64URL(privRaw)
	if err != nil || len(privBytes) != 32 {
		return nil, fmt.Errorf("VAPID_PRIVATE_KEY must be a 32-byte P-256 private key in base64url")
	}
	privKey, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), privBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid VAPID_PRIVATE_KEY: %w", err)
	}
	ecdhPriv, err := privKey.ECDH()
	if err != nil {
		return nil, fmt.Errorf("derive VAPID public key: %w", err)
	}
	if !bytes.Equal(ecdhPriv.PublicKey().Bytes(), pubBytes) {
		return nil, fmt.Errorf("VAPID_PUBLIC_KEY does not match VAPID_PRIVATE_KEY")
	}
	if err := validateVAPIDSubject(subRaw); err != nil {
		return nil, err
	}
	return &parsedVAPID{
		privateKey: privKey,
		publicKey:  base64.RawURLEncoding.EncodeToString(pubBytes),
		subject:    subRaw,
	}, nil
}

// validateVAPIDSubject 校验 RFC 8292 要求的联系方式 URI（Apple APNs 要求必须为有效 https:// 或 mailto:）。
func validateVAPIDSubject(subject string) error {
	if subject == "" {
		return fmt.Errorf("VAPID_SUBJECT (or https PUBLIC_ORIGIN) is required when VAPID keys are set")
	}
	parsed, err := url.Parse(subject)
	if err != nil {
		return fmt.Errorf("invalid VAPID_SUBJECT %q", subject)
	}
	switch parsed.Scheme {
	case "mailto":
		if strings.TrimSpace(parsed.Opaque) == "" || !strings.Contains(parsed.Opaque, "@") {
			return fmt.Errorf("invalid VAPID_SUBJECT %q: mailto address is invalid", subject)
		}
		return nil
	case "https":
		if parsed.Host == "" || parsed.User != nil {
			return fmt.Errorf("invalid VAPID_SUBJECT %q: https URI must have a host", subject)
		}
		return nil
	default:
		return fmt.Errorf("invalid VAPID_SUBJECT %q: must use https:// or mailto:", subject)
	}
}

// ValidateSubscription 校验前端提交的推送订阅字段：严格限制 endpoint 为公网 HTTPS URL，并检查 p256dh/auth 长度与曲线点合法性。
func ValidateSubscription(sub Subscription) (Subscription, error) {
	endpoint := strings.TrimSpace(sub.Endpoint)
	if endpoint == "" || len(endpoint) > maxEndpointLength {
		return Subscription{}, fmt.Errorf("invalid push endpoint")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return Subscription{}, fmt.Errorf("push endpoint must be a valid https URL")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return Subscription{}, fmt.Errorf("push endpoint host is not allowed")
	}
	if addr, err := netip.ParseAddr(host); err == nil && !isPublicIP(addr) {
		return Subscription{}, fmt.Errorf("push endpoint IP is not allowed")
	}

	p256dhBytes, err := decodeBase64URL(strings.TrimSpace(sub.P256dh))
	if err != nil || len(p256dhBytes) != 65 || p256dhBytes[0] != 0x04 {
		return Subscription{}, fmt.Errorf("invalid p256dh key")
	}
	if _, err := ecdh.P256().NewPublicKey(p256dhBytes); err != nil {
		return Subscription{}, fmt.Errorf("invalid p256dh curve point")
	}
	authBytes, err := decodeBase64URL(strings.TrimSpace(sub.Auth))
	if err != nil || len(authBytes) != 16 {
		return Subscription{}, fmt.Errorf("invalid auth secret")
	}
	return Subscription{
		Endpoint: endpoint,
		P256dh:   base64.RawURLEncoding.EncodeToString(p256dhBytes),
		Auth:     base64.RawURLEncoding.EncodeToString(authBytes),
	}, nil
}

// decodeBase64URL 兼容无填充与带填充的 Base64URL 字符串解码。
func decodeBase64URL(value string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(value, "="))
}

// isPublicIP 拒绝内网、回环、链路本地、CGNAT、组播及未指定地址，防止把后端当作 SSRF 跳板。
func isPublicIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || addr.IsInterfaceLocalMulticast() {
		return false
	}
	if addr.Is4() {
		b := addr.As4()
		// 拒绝 100.64.0.0/10（运营商级 NAT）与 192.0.0.0/24、198.18.0.0/15 等保留网段。
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return false
		}
		if b[0] == 0 || b[0] >= 240 {
			return false
		}
		if b[0] == 198 && (b[1] == 18 || b[1] == 19) {
			return false
		}
	}
	return true
}

// newPushHTTPClient 构造禁止重定向且在建连前二次校验解析 IP 的专用 HTTP 客户端，防范 DNS 重绑定 SSRF。
func newPushHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				parsed, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok || !isPublicIP(parsed) {
					return nil, fmt.Errorf("push endpoint resolved to non-public address")
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("push endpoint resolved to no addresses")
		},
	}
	return &http.Client{
		Timeout:   12 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// encryptPayload 按 RFC 8291 与 RFC 8188 将通知明文加密为单记录 aes128gcm 字节流，确保中转推送服务器无法读取正文。
func encryptPayload(plaintext []byte, p256dhBase64, authBase64 string) ([]byte, error) {
	if len(plaintext) > maxPlaintextBytes {
		return nil, fmt.Errorf("push payload exceeds %d bytes", maxPlaintextBytes)
	}
	uaPubBytes, err := decodeBase64URL(p256dhBase64)
	if err != nil {
		return nil, fmt.Errorf("decode p256dh: %w", err)
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPubBytes)
	if err != nil {
		return nil, fmt.Errorf("parse subscriber public key: %w", err)
	}
	authSecret, err := decodeBase64URL(authBase64)
	if err != nil || len(authSecret) != 16 {
		return nil, fmt.Errorf("decode auth secret")
	}

	// 每次推送生成临时 P-256 密钥对并与设备公钥做 ECDH 协商，保证前向安全。
	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ephemeral key: %w", err)
	}
	asPubBytes := asPriv.PublicKey().Bytes()
	ecdhSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, fmt.Errorf("compute ecdh secret: %w", err)
	}

	// RFC 8291 §3.3：用 auth_secret 作为盐、ecdh_secret 作为输入密钥材料派生 32 字节 IKM。
	var keyInfo bytes.Buffer
	keyInfo.WriteString("WebPush: info\x00")
	keyInfo.Write(uaPubBytes)
	keyInfo.Write(asPubBytes)
	ikm, err := hkdf.Key(sha256.New, ecdhSecret, authSecret, keyInfo.String(), 32)
	if err != nil {
		return nil, fmt.Errorf("derive ikm: %w", err)
	}

	// RFC 8291 §3.4：生成随机 16 字节盐，派生 16 字节 AES-128 密钥（CEK）和 12 字节 GCM Nonce。
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, fmt.Errorf("extract prk: %w", err)
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, fmt.Errorf("derive cek: %w", err)
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, fmt.Errorf("derive nonce: %w", err)
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}

	// RFC 8188 §2：最后一条记录以 0x02 作为填充结束分隔符。
	padded := make([]byte, len(plaintext)+1)
	copy(padded, plaintext)
	padded[len(plaintext)] = 0x02
	ciphertext := gcm.Seal(nil, nonce, padded, nil)

	// RFC 8188 §2.1 编码头：16B salt + 4B big-endian rs + 1B keyid len(65) + 65B 临时公钥。
	out := make([]byte, 0, 16+4+1+len(asPubBytes)+len(ciphertext))
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(asPubBytes)))
	out = append(out, asPubBytes...)
	out = append(out, ciphertext...)
	return out, nil
}

// buildVAPIDAuthHeader 为目标推送端点生成 RFC 8292 Authorization 头（vapid t=<ES256 JWT>, k=<公钥>）。
func buildVAPIDAuthHeader(vapid *parsedVAPID, endpoint string, now time.Time) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", fmt.Errorf("invalid push endpoint")
	}
	headerBytes, err := json.Marshal(struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
	}{Typ: "JWT", Alg: "ES256"})
	if err != nil {
		return "", err
	}
	claimsBytes, err := json.Marshal(struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}{
		Aud: parsed.Scheme + "://" + parsed.Host,
		Exp: now.Add(vapidTokenLifetime).Unix(),
		Sub: vapid.subject,
	})
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, vapid.privateKey, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign vapid jwt: %w", err)
	}
	// JWT ES256 要求 64 字节定长原始 r||s 拼接（IEEE P1363），不是 ASN.1 DER 编码。
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:])
	return fmt.Sprintf("vapid t=%s, k=%s", token, vapid.publicKey), nil
}

// sendWebPush 加密并向单个订阅端点发送一条 Web Push 请求；收到 404/410 时返回 errSubscriptionGone。
func sendWebPush(ctx context.Context, client *http.Client, vapid *parsedVAPID, sub Subscription, payload Payload) error {
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal push payload: %w", err)
	}
	body, err := encryptPayload(rawJSON, sub.P256dh, sub.Auth)
	if err != nil {
		return err
	}
	authHeader, err := buildVAPIDAuthHeader(vapid, sub.Endpoint, time.Now().UTC())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", pushTTLSeconds)
	urgency := payload.Urgency
	if urgency == "" {
		urgency = "normal"
	}
	req.Header.Set("Urgency", urgency)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		return nil
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return errSubscriptionGone
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("push service returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
}
