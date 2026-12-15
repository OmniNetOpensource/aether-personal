// 本文件定义沙箱基础设施配置、自动开通配置与用户工作区入口校验；配置为空时仍允许服务启动，实际调用明确报告未配置。

package sandbox

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultWorkspaceQuotaGiB 是自动开通 AgenticSpace 的默认容量上限（阿里云最小值 10 GiB）。
	DefaultWorkspaceQuotaGiB = int64(10)
	// DefaultWorkspaceQuotaFiles 是自动开通 AgenticSpace 的默认文件数上限（阿里云最小值 10,000）。
	DefaultWorkspaceQuotaFiles = int64(50000)
)

// ProvisionConfig 保存为新用户自动创建 AgenticSpace、Access Point 与受限 RAM 角色所需的阿里云配置。
type ProvisionConfig struct {
	AccessKeyID     string
	AccessKeySecret string
	AccountID       string
	FileSystemID    string
	ZoneID          string
	QuotaGiB        int64
	QuotaFiles      int64
}

// Config 包含部署级沙箱基础设施、后端回调地址与可选的自动开通配置，不包含管理员配置的 FC API Key。
type Config struct {
	Region          string
	Template        string
	VPCID           string
	SecurityGroupID string
	VSwitchIDs      []string
	Timeout         time.Duration
	APIBaseURL      string
	Provision       ProvisionConfig
}

// Validate 在调用云端之前检查完整配置；不启动没有长期存储的临时电脑。
func (c Config) Validate() error {
	if !regexp.MustCompile(`^[a-z]+-[a-z]+-[0-9]+$`).MatchString(c.Region) || c.Template == "" || c.VPCID == "" || c.SecurityGroupID == "" || len(c.VSwitchIDs) == 0 || c.Timeout < time.Minute || c.Timeout > time.Hour {
		return fmt.Errorf("configure SANDBOX_REGION, SANDBOX_TEMPLATE, SANDBOX_VPC_ID, SANDBOX_SECURITY_GROUP_ID, SANDBOX_VSWITCH_IDS and SANDBOX_TIMEOUT (1m–1h)")
	}
	return nil
}

// ValidateProvision 在启动期校验自动开通配置：五项核心字段全空表示未启用自动开通，部分填写或格式非法直接报错。
func (p ProvisionConfig) ValidateProvision() (bool, error) {
	if p.AccessKeyID == "" && p.AccessKeySecret == "" && p.AccountID == "" && p.FileSystemID == "" && p.ZoneID == "" {
		return false, nil
	}
	if p.AccessKeyID == "" || p.AccessKeySecret == "" || p.AccountID == "" || p.FileSystemID == "" || p.ZoneID == "" {
		return false, fmt.Errorf("configure all of SANDBOX_ALIYUN_ACCESS_KEY_ID, SANDBOX_ALIYUN_ACCESS_KEY_SECRET, SANDBOX_ALIYUN_ACCOUNT_ID, SANDBOX_NAS_FILE_SYSTEM_ID and SANDBOX_NAS_AZONE, or leave all empty")
	}
	if !regexp.MustCompile(`^[0-9]{10,24}$`).MatchString(p.AccountID) {
		return false, fmt.Errorf("SANDBOX_ALIYUN_ACCOUNT_ID must be a numeric Alibaba Cloud account ID")
	}
	if !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(p.FileSystemID) {
		return false, fmt.Errorf("SANDBOX_NAS_FILE_SYSTEM_ID has invalid format")
	}
	if !regexp.MustCompile(`^[a-z]+-[a-z]+-[0-9]+[a-z]$`).MatchString(p.ZoneID) {
		return false, fmt.Errorf("SANDBOX_NAS_AZONE must be a valid Alibaba Cloud availability zone (e.g. ap-southeast-1a)")
	}
	if p.QuotaGiB < 10 || p.QuotaGiB > 1024000 {
		return false, fmt.Errorf("SANDBOX_NAS_QUOTA_GIB must be between 10 and 1024000")
	}
	if p.QuotaFiles < 10000 || p.QuotaFiles > 100000000 {
		return false, fmt.Errorf("SANDBOX_NAS_QUOTA_FILES must be between 10000 and 100000000")
	}
	return true, nil
}

// ProvisionEnabled 判断当前部署是否同时具备沙箱基础设施与自动开通配置，用于为未绑定用户自动开通长期工作区。
func (c Config) ProvisionEnabled() bool {
	if c.Validate() != nil {
		return false
	}
	enabled, err := c.Provision.ValidateProvision()
	return err == nil && enabled
}

// ValidateBinding 仅接受当前地域的 AgenticFS Access Point 和独立 RAM 角色，不接受普通 NAS 目录。
func ValidateBinding(region, serverAddr, roleARN string) error {
	address := `^ap-[a-z0-9]+\.[a-z0-9]+-[a-z0-9]+\.` + regexp.QuoteMeta(region) + `\.nas\.aliyuncs\.com:/$`
	if region == "" || !regexp.MustCompile(address).MatchString(serverAddr) {
		return fmt.Errorf("server-addr must be an AgenticFS access point in %s ending in :/", region)
	}
	if !regexp.MustCompile(`^acs:ram::[0-9]+:role/[a-zA-Z0-9._/-]+$`).MatchString(roleARN) || strings.HasSuffix(roleARN, "/") {
		return fmt.Errorf("role-arn must identify this user's scoped RAM role")
	}
	return nil
}
