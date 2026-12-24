// 本文件实现新用户沙箱工作区的服务端幂等自动开通：通过零依赖阿里云 ACS3 签名直调 NAS 与 RAM OpenAPI，创建专属 AgenticSpace、Access Point 与受限 RAM 角色。

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/aliyun"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

const (
	aliyunNASAPIVersion   = "2017-06-26"
	aliyunRAMAPIVersion   = "2015-05-01"
	aliyunRAMEndpointHost = "ram.aliyuncs.com"
	provisionPollInterval = 1500 * time.Millisecond
	provisionAPITimeout   = 30 * time.Second
)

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
	client := aliyun.NewClient(p.AccessKeyID, p.AccessKeySecret, provisionAPITimeout)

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
func (s *Store) ensureAgenticSpace(ctx context.Context, client *aliyun.Client, nasHost, uidHex, spacePath, description string) (string, error) {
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
		err = client.Call(ctx, nasHost, aliyunNASAPIVersion, "DescribeAgenticSpaces", map[string]string{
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
		err = client.Call(ctx, nasHost, aliyunNASAPIVersion, "CreateAgenticSpace", map[string]string{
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
func (s *Store) ensureAccessPoint(ctx context.Context, client *aliyun.Client, nasHost, spaceID, apName string) (domainName, apARN string, err error) {
	p := s.config.Provision
	var apID string
	var listResp struct {
		AccessPoints []struct {
			AccessPointID   string `json:"AccessPointId"`
			AccessPointName string `json:"AccessPointName"`
			Status          string `json:"Status"`
		} `json:"AccessPoints"`
	}
	if err := client.Call(ctx, nasHost, aliyunNASAPIVersion, "ListAccessPoints", map[string]string{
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
		if err := client.Call(ctx, nasHost, aliyunNASAPIVersion, "CreateAccessPoint", map[string]string{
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
		if err := client.Call(ctx, nasHost, aliyunNASAPIVersion, "DescribeAccessPoint", map[string]string{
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
func (s *Store) ensureScopedRAMRole(ctx context.Context, client *aliyun.Client, name, apARN string) (string, error) {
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
	err = client.Call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "CreateRole", map[string]string{
		"RoleName":                 name,
		"AssumeRolePolicyDocument": string(trustPolicy),
		"Description":              "Scoped AgenticFS role for " + name,
	}, &roleResp)
	if err != nil {
		if !aliyun.IsErrorCode(err, "EntityAlreadyExists.Role") {
			return "", err
		}
		if err := client.Call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "GetRole", map[string]string{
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

	err = client.Call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "CreatePolicy", map[string]string{
		"PolicyName":     name,
		"PolicyDocument": string(policyDoc),
		"Description":    "Mount and write only " + apARN,
	}, nil)
	if err != nil && !aliyun.IsErrorCode(err, "EntityAlreadyExists.Policy") {
		return "", err
	}

	err = client.Call(ctx, aliyunRAMEndpointHost, aliyunRAMAPIVersion, "AttachPolicyToRole", map[string]string{
		"PolicyType": "Custom",
		"PolicyName": name,
		"RoleName":   name,
	}, nil)
	if err != nil && !aliyun.IsErrorCode(err, "EntityAlreadyExists.Role.Policy") {
		return "", err
	}
	return roleARN, nil
}
