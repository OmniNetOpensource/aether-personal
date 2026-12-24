// 本文件提供零依赖的阿里云 OpenAPI V3（ACS3-HMAC-SHA256）RPC 客户端，供沙箱开通与短信认证共用。

package aliyun

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	emptySHA256Hex  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	maxResponseSize = 1 << 20
)

// APIError 保留阿里云 OpenAPI 返回的业务错误码，便于调用方按错误码区分幂等或限流状态。
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("aliyun openapi HTTP %d (%s): %s (request_id=%s)", e.StatusCode, e.Code, e.Message, e.RequestID)
	}
	return fmt.Sprintf("aliyun openapi HTTP %d: %s", e.StatusCode, e.Message)
}

// IsErrorCode 判断错误是否匹配阿里云返回的指定业务错误码。
func IsErrorCode(err error, code string) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}

// Client 封装阿里云 OpenAPI V3（ACS3-HMAC-SHA256）RPC 调用，仅使用标准库不引入云厂商 SDK。
type Client struct {
	accessKeyID     string
	accessKeySecret string
	httpClient      *http.Client
}

// NewClient 构造禁用重定向的客户端，避免签名头被自动跟随转发到其他主机。
func NewClient(accessKeyID, accessKeySecret string, timeout time.Duration) *Client {
	return &Client{
		accessKeyID:     accessKeyID,
		accessKeySecret: accessKeySecret,
		httpClient: &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// percentEncode 按 RFC 3986 规范对阿里云 ACS3 Query 键值进行百分号编码（空格为 %20、~ 不编码）。
func percentEncode(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	const hexDigits = "0123456789ABCDEF"
	for i := 0; i < len(input); i++ {
		ch := input[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[ch>>4])
		b.WriteByte(hexDigits[ch&0x0F])
	}
	return b.String()
}

// canonicalQueryString 按参数名字典序升序拼接规范化的阿里云 Query 字符串。
func canonicalQueryString(params map[string]string) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(percentEncode(k))
		b.WriteByte('=')
		b.WriteString(percentEncode(params[k]))
	}
	return b.String()
}

// Call 发起一次 ACS3-HMAC-SHA256 签名的 RPC POST 请求并将响应 JSON 解码到 out。
func (c *Client) Call(ctx context.Context, host, version, action string, params map[string]string, out any) error {
	query := canonicalQueryString(params)
	date := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	nonce := rand.Text()

	signedHeaderNames := []string{
		"host",
		"x-acs-action",
		"x-acs-content-sha256",
		"x-acs-date",
		"x-acs-signature-nonce",
		"x-acs-version",
	}
	headerValues := map[string]string{
		"host":                  host,
		"x-acs-action":          action,
		"x-acs-content-sha256":  emptySHA256Hex,
		"x-acs-date":            date,
		"x-acs-signature-nonce": nonce,
		"x-acs-version":         version,
	}

	var canonicalHeaders strings.Builder
	for _, name := range signedHeaderNames {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.TrimSpace(headerValues[name]))
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(signedHeaderNames, ";")
	canonicalRequest := "POST\n/\n" + query + "\n" + canonicalHeaders.String() + "\n" + signedHeaders + "\n" + emptySHA256Hex

	hashedRequest := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "ACS3-HMAC-SHA256\n" + hex.EncodeToString(hashedRequest[:])
	mac := hmac.New(sha256.New, []byte(c.accessKeySecret))
	_, _ = mac.Write([]byte(stringToSign))
	signature := hex.EncodeToString(mac.Sum(nil))
	authorization := fmt.Sprintf("ACS3-HMAC-SHA256 Credential=%s,SignedHeaders=%s,Signature=%s", c.accessKeyID, signedHeaders, signature)

	endpoint := "https://" + host + "/"
	if query != "" {
		endpoint += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	req.Host = host
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-acs-action", action)
	req.Header.Set("x-acs-version", version)
	req.Header.Set("x-acs-date", date)
	req.Header.Set("x-acs-signature-nonce", nonce)
	req.Header.Set("x-acs-content-sha256", emptySHA256Hex)
	req.Header.Set("Authorization", authorization)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return fmt.Errorf("%s read response: %w", action, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var envelope struct {
			Code      string `json:"Code"`
			Message   string `json:"Message"`
			RequestID string `json:"RequestId"`
		}
		_ = json.Unmarshal(body, &envelope)
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = strings.TrimSpace(string(body))
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Code:       strings.TrimSpace(envelope.Code),
			Message:    message,
			RequestID:  strings.TrimSpace(envelope.RequestID),
		}
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("%s decode response: %w", action, err)
		}
	}
	return nil
}
