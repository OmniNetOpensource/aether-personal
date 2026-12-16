// 本文件在请求后阶段识别最终回复中的独立 OpenUI 交互块。后端只接收固定两行结构和 JSON 字面量，不执行 OpenUI 表达式。

package agent

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/forms"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
	"golang.org/x/net/publicsuffix"
)

// 只识别根 Stack 唯一引用的声明，避免把展示组件的字符串或未引用的定义当作请求。
var interactionRoot = regexp.MustCompile(`^root\s*=\s*Stack\(\s*\[\s*([a-zA-Z_]\w*)\s*\]\s*\)$`)
var interactionCall = regexp.MustCompile(`^([a-zA-Z_]\w*)\s*=\s*(Form|Question|Choice|MultiChoice|Confirm|QuickReply|Credential)\s*\((.*)\)$`)

// 登录只接受裸域名。拒绝带账号的 URL、端口、路径、IP 和无效的域名标签。
var credentialDomain = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// Markdown 会吞掉原生 HTML 块中的围栏。含原生 HTML 的回复只作展示，不接收隐藏的填表请求。
var rawHTMLBlock = regexp.MustCompile(`^<(?:!|\?|/?[A-Za-z][A-Za-z0-9-]*(?:[\s/>]|$))`)

// inlineRequest 只登记其中一种请求。登录使用独立的凭据表，密码不会进入通用表单的答案。
type inlineRequest struct {
	form       *database.InsertFormRequestParams
	credential *database.InsertCredentialRequestParams
}

// inlineInteraction 扫描完整围栏，跳过其他语言或更长围栏里的代码示例。同一回复只允许一个交互。
func inlineInteraction(text string, userID, messageID uuid.UUID) (*inlineRequest, error) {
	if !strings.Contains(text, "openui") {
		return nil, nil
	}
	var fence, root string
	var openUI bool
	var lines int
	var call []string
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		// 与前端的块级公式保持一致，公式里的代码样例不属于 Markdown 顶层。
		if fence == `\[` {
			if strings.HasSuffix(line, `\]`) {
				fence = ""
			}
			continue
		}
		indented := strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t")
		if fence == "" {
			if call != nil {
				return nil, errors.New("interaction must end the reply")
			}
			if indented {
				continue
			}
			if rawHTMLBlock.MatchString(line) {
				return nil, nil
			}
			if strings.HasPrefix(line, `\[`) && !strings.HasSuffix(line, `\]`) {
				fence = `\[`
				continue
			}
			if !strings.HasPrefix(line, "```") && !strings.HasPrefix(line, "~~~") && !strings.HasPrefix(line, "$$") {
				continue
			}
			// 缩进和更长的围栏可以包住语法示例，只有顶格的独立块具备交互语义。
			info := strings.TrimLeft(line, line[:1])
			if line[0] == '$' && strings.Contains(info, "$") {
				continue
			}
			fence = line[:len(line)-len(info)]
			info = strings.TrimSpace(info)
			openUI = fence == "```" && strings.HasPrefix(raw, fence) && (info == "openui" || info == "openui-lang")
			root, lines = "", 0
			continue
		}
		if !indented && strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
			if openUI && call != nil && lines != 2 {
				return nil, errors.New("interaction requires a dedicated block")
			}
			fence = ""
			continue
		}
		if !openUI {
			continue
		}
		lines++
		if lines == 1 {
			if match := interactionRoot.FindStringSubmatch(line); match != nil {
				root = match[1]
			}
		}
		if match := interactionCall.FindStringSubmatch(line); match != nil {
			if call != nil || lines != 2 || root != match[1] || root == "root" {
				return nil, errors.New("invalid or ambiguous interaction reference")
			}
			call = match
		}
	}
	if call == nil || fence != "" {
		return nil, nil
	}

	raw := strings.TrimSpace(call[3])
	if call[2] == "Credential" {
		// 声明仅描述登录目的，不能指定账号、密码或提交地址。
		var login struct {
			Site   string `json:"site"`
			Title  string `json:"title"`
			Reason string `json:"reason"`
		}
		if err := decodeInteraction(raw, &login); err != nil {
			return nil, errors.New("expected only site, title and reason for Credential")
		}
		title, reason := strings.TrimSpace(login.Title), strings.TrimSpace(login.Reason)
		if title == "" || utf8.RuneCountInString(title) > 80 || reason == "" || utf8.RuneCountInString(reason) > 240 {
			return nil, errors.New("invalid credential title or reason")
		}
		// 代填允许站点的子域名，因此不能把公共后缀或多租户平台的公共域当作登录站点。
		if len(login.Site) > 200 || !credentialDomain.MatchString(login.Site) {
			return nil, errors.New("expected a login hostname")
		}
		site := services.NormalizeCredentialSite(login.Site)
		if _, err := publicsuffix.EffectiveTLDPlusOne(site); err != nil {
			return nil, errors.New("login site cannot be a public suffix")
		}
		return &inlineRequest{credential: &database.InsertCredentialRequestParams{
			UserID: userID, MessageID: &messageID, Site: site, SiteName: site, Reason: reason,
		}}, nil
	}

	var input forms.Interaction
	if err := decodeInteraction(raw, &input); err != nil {
		return nil, err
	}
	params, err := input.PrepareInteraction(call[2], userID, messageID)
	if err != nil {
		return nil, err
	}
	return &inlineRequest{form: &params}, nil
}

// decodeInteraction 只接受一个符合组件契约的 JSON 参数，拒绝重复键和尾随参数。
func decodeInteraction(raw string, target any) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.InputOffset() != int64(len(raw)) {
		return errors.New("expected a single JSON argument")
	}
	return validateInteractionKeys(raw)
}

// Go 的结构体解码会忽略键名大小写并合并重复键，OpenUI 不会。逐层校验原始对象，避免展示与登记不一致。
func validateInteractionKeys(raw string) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	var objects []map[string]bool
	for decoder.InputOffset() < int64(len(raw)) {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'):
			objects = append(objects, make(map[string]bool))
		case json.Delim('}'):
			objects = objects[:len(objects)-1]
		default:
			// 上一步已校验 JSON 语法，后接冒号的字符串才是对象的键。
			key, ok := token.(string)
			if !ok || !strings.HasPrefix(strings.TrimLeft(raw[decoder.InputOffset():], " \t\r\n"), ":") {
				continue
			}
			keys := objects[len(objects)-1]
			if keys[key] || key != strings.ToLower(key) {
				return errors.New("expected unique lowercase JSON keys")
			}
			keys[key] = true
		}
	}
	return nil
}
