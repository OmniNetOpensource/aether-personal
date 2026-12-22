// 本文件在请求后阶段识别最终回复中的 OpenUI 交互块：单槽表单/确认/凭据限定末尾两行块，独立问答（Question/Choice/MultiChoice/QuickReply）支持同消息多题按出现顺序登记。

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

const maxQuestionsPerMessage = 20

// 只识别根 Stack 唯一引用的声明，避免把展示组件的字符串或未引用的定义当作请求。
var interactionRoot = regexp.MustCompile(`^root\s*=\s*Stack\(\s*\[\s*([a-zA-Z_]\w*)\s*\]\s*\)$`)
var stackChildrenRoot = regexp.MustCompile(`^root\s*=\s*Stack\(\s*\[([^\]]*)\]`)
var interactionCall = regexp.MustCompile(`^([a-zA-Z_]\w*)\s*=\s*(Form|Confirm|Credential)\s*\((.*)\)$`)
var questionCall = regexp.MustCompile(`^([a-zA-Z_]\w*)\s*=\s*(Question|Choice|MultiChoice|QuickReply)\s*\((.*)\)$`)
var openUIIdent = regexp.MustCompile(`^[a-zA-Z_]\w*$`)

// 登录只接受裸域名。拒绝带账号的 URL、端口、路径、IP 和无效的域名标签。
var credentialDomain = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// Markdown 会吞掉原生 HTML 块中的围栏。含原生 HTML 的回复只作展示，不接收隐藏的填表请求。
var rawHTMLBlock = regexp.MustCompile(`^<(?:!|\?|/?[A-Za-z][A-Za-z0-9-]*(?:[\s/>]|$))`)

// inlineRequest 保存从助手回复中识别出的交互登记项：单槽表单/登录最多一项，独立 Question 可有多项。
type inlineRequest struct {
	form       *database.InsertFormRequestParams
	credential *database.InsertCredentialRequestParams
	questions  []database.InsertMessageQuestionParams
}

// inlineInteraction 扫描全部顶层 openui 围栏：单槽表单/凭据仍须独占回复末尾两行块，Question 按文档与 Stack 顺序收集多题。
func inlineInteraction(text string, userID, messageID uuid.UUID) (*inlineRequest, error) {
	if !strings.Contains(text, "openui") {
		return nil, nil
	}
	var fence string
	var openUI bool
	var blockLines []string
	var singleCall []string
	var questions []database.InsertMessageQuestionParams

	// flushOpenUIBlock 在单个顶层 openui 围栏闭合时校验块内单槽交互或收集全部有效 Question。
	flushOpenUIBlock := func() error {
		defer func() { blockLines = blockLines[:0] }()
		if len(blockLines) == 0 {
			return nil
		}

		// 检查是否包含单槽交互组件（Form/Confirm/Credential）。
		var blockSingle []string
		for i, line := range blockLines {
			if match := interactionCall.FindStringSubmatch(line); match != nil {
				rootMatch := interactionRoot.FindStringSubmatch(blockLines[0])
				if singleCall != nil || len(blockLines) != 2 || i != 1 || rootMatch == nil || rootMatch[1] != match[1] || rootMatch[1] == "root" {
					return errors.New("invalid or ambiguous interaction reference")
				}
				blockSingle = match
			}
		}
		if blockSingle != nil {
			singleCall = blockSingle
			return nil
		}

		// 按 root = Stack([...]) 中的引用顺序收集块内全部独立问答组件，跳过未引用的声明。
		stackMatch := stackChildrenRoot.FindStringSubmatch(blockLines[0])
		if stackMatch == nil {
			return nil
		}
		type questionDef struct {
			component string
			rawJSON   string
		}
		questionDefs := make(map[string]questionDef)
		for _, line := range blockLines[1:] {
			if match := questionCall.FindStringSubmatch(line); match != nil {
				if _, dup := questionDefs[match[1]]; dup {
					return errors.New("duplicate question identifier")
				}
				questionDefs[match[1]] = questionDef{
					component: match[2],
					rawJSON:   strings.TrimSpace(match[3]),
				}
			}
		}
		if len(questionDefs) == 0 {
			return nil
		}
		seen := make(map[string]bool, len(questionDefs))
		for rawIdent := range strings.SplitSeq(stackMatch[1], ",") {
			ident := strings.TrimSpace(rawIdent)
			if !openUIIdent.MatchString(ident) {
				continue
			}
			def, ok := questionDefs[ident]
			if !ok {
				continue
			}
			if seen[ident] {
				return errors.New("duplicate question reference in stack")
			}
			seen[ident] = true
			if len(questions) >= maxQuestionsPerMessage {
				return errors.New("too many questions in a single message")
			}
			var input forms.Interaction
			if err := decodeInteraction(def.rawJSON, &input); err != nil {
				return err
			}
			prepared, err := input.PrepareInteraction(def.component, userID, messageID)
			if err != nil {
				return err
			}
			questions = append(questions, database.InsertMessageQuestionParams{
				MessageID:   messageID,
				UserID:      userID,
				Position:    int32(len(questions)),
				Component:   def.component,
				Title:       prepared.Title,
				Description: prepared.Description,
				SubmitLabel: prepared.SubmitLabel,
				Fields:      prepared.Fields,
			})
		}
		return nil
	}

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
			if singleCall != nil {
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
			blockLines = blockLines[:0]
			continue
		}
		if !indented && strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
			if openUI {
				if err := flushOpenUIBlock(); err != nil {
					return nil, err
				}
			}
			fence = ""
			openUI = false
			continue
		}
		if !openUI {
			continue
		}
		blockLines = append(blockLines, line)
	}
	if fence != "" || (singleCall == nil && len(questions) == 0) {
		return nil, nil
	}

	result := &inlineRequest{questions: questions}
	if singleCall == nil {
		return result, nil
	}

	raw := strings.TrimSpace(singleCall[3])
	if singleCall[2] == "Credential" {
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
		result.credential = &database.InsertCredentialRequestParams{
			UserID: userID, MessageID: &messageID, Site: site, SiteName: site, Reason: reason,
		}
		return result, nil
	}

	var input forms.Interaction
	if err := decodeInteraction(raw, &input); err != nil {
		return nil, err
	}
	params, err := input.PrepareInteraction(singleCall[2], userID, messageID)
	if err != nil {
		return nil, err
	}
	result.form = &params
	return result, nil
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
