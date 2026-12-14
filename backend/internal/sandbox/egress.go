// 本文件根据后端已配置的第三方服务密钥构造阿里云沙箱出网请求头注入规则，确保真实密钥仅在沙箱外网关层补齐而不进入沙箱环境。

package sandbox

import (
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	e2b "github.com/aliyun-fc/e2b-go-sdk"
)

// egressCredentialSpec 描述单个支持请求头鉴权的第三方服务如何绑定 HTTPS 目标与注入请求头。
type egressCredentialSpec struct {
	service      string
	host         string
	headerName   string
	headerPrefix string
}

// egressCredentialSpecs 固定仅匹配 443 端口，防止明文 HTTP 请求触发出网凭据注入。
var egressCredentialSpecs = []egressCredentialSpec{
	{service: services.Serper, host: "google.serper.dev:443", headerName: "X-API-KEY"},
	{service: services.Parallel, host: "api.parallel.ai:443", headerName: "x-api-key"},
	{service: services.EveryInfra, host: "api.everyinfra.com:443", headerName: "Authorization", headerPrefix: "Bearer "},
	{service: services.OpenRouter, host: "openrouter.ai:443", headerName: "Authorization", headerPrefix: "Bearer "},
}

// egressCredentialRules 读取当前已配置的第三方服务密钥并生成沙箱网络规则；全部未配置时返回 nil 以省略该字段。
func egressCredentialRules(store *services.Store) e2b.SandboxNetworkRules {
	rules := e2b.SandboxNetworkRules{}
	for _, spec := range egressCredentialSpecs {
		settings, err := store.Load(spec.service)
		if err != nil {
			continue
		}
		rules[spec.host] = []e2b.SandboxNetworkRule{
			{
				Transform: &e2b.SandboxNetworkTransform{
					Headers: map[string]string{
						spec.headerName: spec.headerPrefix + settings.APIKey,
					},
				},
			},
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return rules
}
