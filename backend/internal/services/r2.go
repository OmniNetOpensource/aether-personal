// 本文件管理 R2 配置的加密载荷与脱敏读取：AccessKey Secret 和 ID 一起加密，Bucket 与 Account ID 供管理页核对。

package services

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
)

// R2Settings 只供后端 R2 客户端使用，完整凭证不进入管理接口响应。
type R2Settings struct {
	AccessKeyID     string `json:"access_key_id"`
	AccessKeySecret string `json:"access_key_secret"`
	Bucket          string `json:"bucket"`
	AccountID       string `json:"account_id"`
}

// R2Info 是管理页可回显的非秘密信息，凭证仍只展示末尾四位。
type R2Info struct {
	Bucket    string `json:"bucket"`
	AccountID string `json:"account_id"`
}

// parseR2Settings 在配置写入边界校验完整载荷，不将请求内容带入错误文本。
func parseR2Settings(raw string) (R2Settings, error) {
	var settings R2Settings
	if json.Unmarshal([]byte(raw), &settings) != nil || !regexp.MustCompile(`^[a-zA-Z0-9]{8,128}$`).MatchString(settings.AccessKeyID) || !regexp.MustCompile(`^[a-zA-Z0-9+/=_-]{8,256}$`).MatchString(settings.AccessKeySecret) || !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`).MatchString(settings.Bucket) || !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(settings.AccountID) {
		return R2Settings{}, fmt.Errorf("%w: invalid R2 credentials, bucket or account_id", ErrInvalid)
	}
	return settings, nil
}

// LoadR2 解密当前 R2 配置，不从环境变量读取服务密钥。
func (s *Store) LoadR2(ctx context.Context) (R2Settings, error) {
	settings, err := s.Load(ctx, CloudflareR2)
	if err != nil {
		return R2Settings{}, err
	}
	return parseR2Settings(settings.APIKey)
}
