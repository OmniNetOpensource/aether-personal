// 本文件实现新用户沙箱工作区的服务端幂等自动开通：通过零依赖阿里云 ACS3 签名直调 NAS 与 RAM OpenAPI，创建专属 AgenticSpace、Access Point 与受限 RAM 角色。

package sandbox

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
	"strconv"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

const (
	emptySHA256Hex          = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	aliyunNASAPIVersion     = "2017-06-26"
	aliyunRAMAPIVersion     = "2015-05-01"
	aliyunRAMEndpointHost   = "ram.aliyuncs.com"
	provisionPollInterval   = 1500 * time.Millisecond
	provisionMaxResponseLen = 1 << 20
)

// aliyunAPIError 保留阿里云 OpenAPI 返回的业务错误码，便于对 EntityAlreadyExists 等状态做幂等处理。
type aliyunAPIError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
}

func (e *aliyunAPIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("aliyun openapi HTTP %d (%s): %s (request_id=%s)", e.StatusCode, e.Code, e.Message, e.RequestID)
	}
	return fmt.Sprintf("aliyun openapi HTTP %d: %s", e.StatusCode, e.Message)
}

// isAliyunErrorCode 判断错误是否匹配阿里云返回的指定业务错误码。
func isAliyunErrorCode(err error, code string) bool {
	var apiErr *aliyunAPIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}

// aliyunClient 封装阿里云 OpenAPI V3（ACS3-HMAC-SHA256）RPC 调用，仅使用标准库不引入云厂商 SDK。
type aliyunClient struct {
	accessKeyID     string
	accessKeySecret string
	httpClient      *http.Client
}

// newAliyunClient 构造禁用重定向的短超时客户端，避免签名头被带往其他主机。
func newAliyunClient(accessKeyID, accessKeySecret string) *aliyunClient {
	return &aliyunClient{
		accessKeyID:     accessKeyID,
		accessKeySecret: accessKeySecret,
		httpClient: &http.Client{
			Timeout:       30 * time.Second,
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

// call 发起一次 ACS3-HMAC-SHA256 签名的 RPC POST 请求并将响应 JSON 解码到 out。
func (c *aliyunClient) call(ctx context.Context, host, version, action string, params map[string]string, out any) error {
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

	body, err := io.ReadAll(io.LimitReader(resp.Body, provisionMaxResponseLen))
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
		return &aliyunAPIError{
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

// sleepWithContext 在轮询云端异步资源状态时响应上下文取消，避免请求中止后滞留协程。
func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// provisionWorkspace 按 userID 确定性命名并幂等创建 AgenticSpace、Access Point 与受限 RAM 角色，完成后落库绑定。
// 调用方必须已持有 sandbox:ensure:<user_id> 互斥锁。
func (s *Store) provisionWorkspace(ctx context.Context, userID uuid.UUID) (database.SandboxWorkspace, error) {
	p := s.config.Provision
	enabled, err := p.ValidateProvision()
	if err != nil {
		return database.SandboxWorkspace{}, err
	}
	if !enabled {
		return database.SandboxWorkspace{}, errors.New("sandbox workspace is not configured")
	}

	uidHex := strings.ReplaceAll(userID.String(), "-", "")
	shortUID := uidHex[:16]
	spacePath := "/u_" + uidHex + "/"
	resourceName := "aether-sbx-" + shortUID
	nasHost := "nas." + s.config.Region + ".aliyuncs.com"
	client := newAliyunClient(p.AccessKeyID, p.AccessKeySecret)

	// 1. 查或建用户专属 AgenticSpace 并等待其进入 Running 状态。
	spaceID, err := s.ensureAgenticSpace(ctx, client, nasHost, uidHex, spacePath, resourceName)
	if err != nil {
		return database.SandboxWorkspace{}, fmt.Errorf("provision agentic space: %w", err)
	}

	// 2. 查或建绑定该 AgenticSpace 的 RAM 鉴权 Access Point 并等待其进入 Active 状态。
	apDomain, apARN, err := s.ensureAccessPoint(ctx, client, nasHost, spaceID, resourceName)
	if err != nil {
		return database.SandboxWorkspace{}, fmt.Errorf("provision access point: %w", err)
	}
	serverAddr := apDomain + ":/"

	// 3. 查或建仅信任 FC 且仅能读写该 Access Point ARN 的专属 RAM 角色与策略。
	roleARN, err := s.ensureScopedRAMRole(ctx, client, resourceName, apARN)
	if err != nil {
		return database.SandboxWorkspace{}, fmt.Errorf("provision scoped ram role: %w", err)
	}

	if err := ValidateBinding(s.config.Region, serverAddr, roleARN); err != nil {
		return database.SandboxWorkspace{}, err
	}
	if err := s.queries.BindSandboxWorkspace(ctx, database.BindSandboxWorkspaceParams{
		UserID:     userID,
		ServerAddr: serverAddr,
		RoleArn:    roleARN,
	}); err != nil {
		return database.SandboxWorkspace{}, fmt.Errorf("save workspace binding: %w", err)
	}
	return s.queries.GetSandboxWorkspace(ctx, userID)
}

// ensureAgenticSpace 按固定一级路径查找已有工作空间，不存在时按配额创建并轮询至 Running。
func (s *Store) ensureAgenticSpace(ctx context.Context, client *aliyunClient, nasHost, uidHex, spacePath, description string) (string, error) {
	p := s.config.Provision
	findByFilter := func(key, value string) (id, status string, found bool, err error) {
		var resp struct {
			AgenticSpaces struct {
				AgenticSpace []struct {
					AgenticSpaceID string `json:"AgenticSpaceId"`
					FileSystemPath string `json:"FileSystemPath"`
					Status         string `json:"Status"`
				} `json:"AgenticSpace"`
			} `json:"AgenticSpaces"`
		}
		err = client.call(ctx, nasHost, aliyunNASAPIVersion, "DescribeAgenticSpaces", map[string]string{
			"FileSystemId":    p.FileSystemID,
			"Filters.1.Key":   key,
			"Filters.1.Value": value,
			"MaxResults":      "10",
		}, &resp)
		if err != nil {
			return "", "", false, err
		}
		for _, item := range resp.AgenticSpaces.AgenticSpace {
			if strings.EqualFold(item.Status, "Deleted") || strings.EqualFold(item.Status, "Deleting") {
				continue
			}
			return item.AgenticSpaceID, item.Status, true, nil
		}
		return "", "", false, nil
	}

	spaceID, status, found, err := findByFilter("FileSystemPath", spacePath)
	if err != nil {
		return "", err
	}
	if !found {
		var createResp struct {
			AgenticSpaceID string `json:"AgenticSpaceId"`
		}
		err = client.call(ctx, nasHost, aliyunNASAPIVersion, "CreateAgenticSpace", map[string]string{
			"FileSystemId":         p.FileSystemID,
			"Azone":                p.ZoneID,
			"FileSystemPath":       spacePath,
			"Description":          description,
			"Quota.SizeLimit":      strconv.FormatInt(p.QuotaGiB<<30, 10),
			"Quota.FileCountLimit": strconv.FormatInt(p.QuotaFiles, 10),
			"ClientToken":          "aether-space-" + uidHex,
		}, &createResp)
		if err != nil {
			return "", err
		}
		spaceID = strings.TrimSpace(createResp.AgenticSpaceID)
		if spaceID == "" {
			return "", errors.New("CreateAgenticSpace returned empty AgenticSpaceId")
		}
		status = "Creating"
	}

	for !strings.EqualFold(status, "Running") {
		if strings.EqualFold(status, "CreateFailed") {
			return "", fmt.Errorf("agentic space %s entered CreateFailed state", spaceID)
		}
		if err := sleepWithContext(ctx, provisionPollInterval); err != nil {
			return "", err
		}
		_, nextStatus, exists, err := findByFilter("AgenticSpaceIds", spaceID)
		if err != nil {
			return "", err
		}
		if !exists {
			return "", fmt.Errorf("agentic space %s disappeared while waiting for Running", spaceID)
		}
		status = nextStatus
	}
	return spaceID, nil
}

// ensureAccessPoint 按 AgenticSpaceId 精准查找或创建 RAM 授权接入点，并等待其进入 Active 状态。
func (s *Store) ensureAccessPoint(ctx context.Context, client *aliyunClient, nasHost, spaceID, apName string) (domainName, apARN string, err error) {
	p := s.config.Provision
	var apID string
	var listResp struct {
		AccessPoints []struct {
			AccessPointID   string `json:"AccessPointId"`
			AccessPointName string `json:"AccessPointName"`
			Status          string `json:"Status"`
		} `json:"AccessPoints"`
	}
	if err := client.call(ctx, nasHost, aliyunNASAPIVersion, "ListAccessPoints", map[string]string{
		"FileSystemId":    p.FileSystemID,
		"Filters.1.Name":  "AgenticSpaceId",
		"Filters.1.Value": spaceID,
		"MaxResults":      "10",
	}, &listResp); err != nil {
		return "", "", err
	}
	for _, ap := range listResp.AccessPoints {
		if strings.EqualFold(ap.Status, "Deleting") {
			continue
		}
		apID = ap.AccessPointID
		break
	}

	if apID == "" {
		var createResp struct {
			AccessPoint struct {
				AccessPointID     string `json:"AccessPointId"`
				AccessPointDomain string `json:"AccessPointDomain"`
			} `json:"AccessPoint"`
		}
		if err := client.call(ctx, nasHost, aliyunNASAPIVersion, "CreateAccessPoint", map[string]string{
			"FileSystemId":    p.FileSystemID,
			"AgenticSpaceId":  spaceID,
			"VpcId":           s.config.VPCID,
			"VswId":           s.config.VSwitchIDs[0],
			"AccessPointName": apName,
			"EnabledRam":      "true",
		}, &createResp); err != nil {
			return "", "", err
		}
		apID = strings.TrimSpace(createResp.AccessPoint.AccessPointID)
		if apID == "" {
			return "", "", errors.New("CreateAccessPoint returned empty AccessPointId")
		}
	}

	for {
		var descResp struct {
			AccessPoint struct {
				AccessPointID string `json:"AccessPointId"`
				DomainName    string `json:"DomainName"`
				ARN           string `json:"ARN"`
				Status        string `json:"Status"`
			} `json:"AccessPoint"`
		}
		if err := client.call(ctx, nasHost, aliyunNASAPIVersion, "DescribeAccessPoint", map[string]string{
			"FileSystemId":  p.FileSystemID,
			"AccessPointId": apID,
		}, &descResp); err != nil {
			return "", "", err
		}
		ap := descResp.AccessPoint
		if strings.EqualFold(ap.Status, "Active") && ap.DomainName != "" {
			arn := strings.TrimSpace(ap.ARN)
			if arn == "" {
				arn = fmt.Sprintf("acs:nas:%s:%s:accesspoint/%s", s.config.Region, p.AccountID, apID)
			}
			return strings.TrimSpace(ap.DomainName), arn, nil
		}
		if strings.EqualFold(ap.Status, "Inactive") || strings.EqualFold(ap.Status, "Deleting") {
			return "", "", fmt.Errorf("access point %s entered unexpected state %s", apID, ap.Status)
		}
		if err := sleepWithContext(ctx, provisionPollInterval); err != nil {
			return "", "", err
		}
	}
}

// ensureScopedRAMRole 为用户幂等创建仅信任 FC 且仅能挂载/写入其专属 Access Point 的 RAM 角色与自定义策略。
func (s *Store) ensureScopedRAMRole(ctx context.Context, client *aliyunClient, name, apARN string) (string, error) {
	trustPolicy, err := json.Marshal(map[string]any{
		"Version": "1",
		"Statement": []map[string]any{{
			"Effect": "Allow",
			"Action": "sts:AssumeRole",
			"Principal": map[string]any{
				"Service": []string{"fc.aliyuncs.com"},
			},
		}},
	})
	if err != nil {
		return "", err
	}

	var roleResp struct {
		Role struct {
			Arn string `json:"Arn"`
		} `json:"Role"`
	}
	err = client.call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "CreateRole", map[string]string{
		"RoleName":                 name,
		"AssumeRolePolicyDocument": string(trustPolicy),
		"Description":              "Scoped AgenticFS role for " + name,
	}, &roleResp)
	if err != nil {
		if !isAliyunErrorCode(err, "EntityAlreadyExists.Role") {
			return "", err
		}
		if err := client.call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "GetRole", map[string]string{
			"RoleName": name,
		}, &roleResp); err != nil {
			return "", err
		}
	}
	roleARN := strings.TrimSpace(roleResp.Role.Arn)
	if roleARN == "" {
		return "", fmt.Errorf("RAM role %s returned empty Arn", name)
	}

	policyDoc, err := json.Marshal(map[string]any{
		"Version": "1",
		"Statement": []map[string]any{{
			"Effect":   "Allow",
			"Action":   []string{"nas:ClientMount", "nas:ClientWrite"},
			"Resource": "*",
			"Condition": map[string]any{
				"StringEquals": map[string]string{
					"nas:AccessPointArn": apARN,
				},
			},
		}},
	})
	if err != nil {
		return "", err
	}

	err = client.call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "CreatePolicy", map[string]string{
		"PolicyName":     name,
		"PolicyDocument": string(policyDoc),
		"Description":    "Mount and write only " + apARN,
	}, nil)
	if err != nil && !isAliyunErrorCode(err, "EntityAlreadyExists.Policy") {
		return "", err
	}

	err = client.call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "AttachPolicyToRole", map[string]string{
		"PolicyType": "Custom",
		"PolicyName": name,
		"RoleName":   name,
	}, nil)
	if err != nil && !isAliyunErrorCode(err, "EntityAlreadyExists.Role.Policy") {
		return "", err
	}
	return roleARN, nil
}
