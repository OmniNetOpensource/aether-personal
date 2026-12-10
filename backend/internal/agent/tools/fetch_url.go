// 本文件实现 fetch_url 工具：校验目标网址后按平台分发抓取，微信、小红书、抖音、Reddit、B 站、YouTube、淘宝、京东与闲鱼走 EveryInfra 专用通道，其余网页走 Parallel 提取正文。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
)

// fetchURLTool 登记 fetch_url：联网抓取在事务外执行，回执单独提交。
var fetchURLTool = Tool{
	Name:               "fetch_url",
	StatusText:         "正在阅读网页",
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"fetch_url","description":"Read text content from an HTTP(S) webpage, including WeChat articles, Xiaohongshu/RedNote notes, Douyin/Bilibili/YouTube videos (metadata plus spoken transcript/subtitles), Reddit threads (post plus comments), and Taobao/Tmall/JD/Xianyu product pages. For long generic webpages, reports, or docs, pass objective to extract only relevant sections instead of the full page. Use read_image for a direct image URL. Cite the source URL inline where you use it.","parameters":{"type":"object","additionalProperties":false,"properties":{"url":{"type":"string"},"objective":{"type":"string","description":"Optional description of what you are looking for on this page (up to 5,000 chars) to extract focused excerpts instead of full text."}},"required":["url"]}}}`),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.fetchURL(ctx, json.RawMessage(arguments))
	},
}

const (
	// parallelMaxObjectiveRunes 是 Parallel /v1/extract 顶层 objective 参数的字符上限。
	parallelMaxObjectiveRunes = 5000
	// parallelObjectiveMaxExcerptChars 限制传了 objective 时单页摘录的最大字符数，控制源头噪音。
	parallelObjectiveMaxExcerptChars = 12000
	// redditFetchCommentsLimit 是读取 Reddit 帖子时附带拉取的评论条数上限。
	redditFetchCommentsLimit = 20
)

// fetchURL 校验网址并按平台分发：特殊平台链接走 EveryInfra 专用通道，普通网页走 Parallel；分享短链只在自家域名内逐跳解析。
func (c *webClient) fetchURL(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		URL       string `json:"url"`
		Objective string `json:"objective"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	objective := strings.TrimSpace(input.Objective)
	if len([]rune(objective)) > parallelMaxObjectiveRunes {
		return "", errors.New("fetch_url objective must be at most 5,000 characters")
	}
	page, err := url.Parse(input.URL)
	if err != nil || page.Hostname() == "" || (page.Scheme != "http" && page.Scheme != "https") || page.User != nil {
		return "", errors.New("fetch_url requires an HTTP or HTTPS URL without credentials")
	}
	page.Host = strings.ToLower(page.Host)
	if err := ctx.Err(); err != nil {
		return "", err
	}

	if safePlatformURL(page) && page.Hostname() == "mp.weixin.qq.com" && (page.Path == "/s" || strings.HasPrefix(page.Path, "/s/")) {
		page.Fragment = ""
		return c.fetchWeChatOrRednote(ctx, page, "wechat_oa")
	}
	if note := rednoteURL(page); note != nil {
		return c.fetchWeChatOrRednote(ctx, note, "xiaohongshu")
	}
	if safePlatformURL(page) && page.Hostname() == "xhslink.com" && page.Path != "/" && page.Path != "" {
		page.Fragment = ""
		resolved, err := c.resolvePlatformURL(ctx, page, "RedNote", func(host string) bool {
			return host == "xhslink.com" || rednoteHost(host)
		}, func(next *url.URL) string {
			if note := rednoteURL(next); note != nil {
				return note.String()
			}
			return ""
		})
		if err != nil {
			return "", err
		}
		note, _ := url.Parse(resolved)
		return c.fetchWeChatOrRednote(ctx, note, "xiaohongshu")
	}

	if canonical := douyinVideoURL(page); canonical != "" {
		return c.fetchEveryInfraVideo(ctx, "douyin", canonical, "transcript", "transcript")
	}
	if safePlatformURL(page) && page.Hostname() == "v.douyin.com" && page.Path != "/" && page.Path != "" {
		canonical, err := c.resolvePlatformURL(ctx, page, "Douyin", douyinHost, douyinVideoURL)
		if err != nil {
			return "", err
		}
		return c.fetchEveryInfraVideo(ctx, "douyin", canonical, "transcript", "transcript")
	}

	if canonical := redditPostURL(page); canonical != "" {
		return c.fetchEveryInfraReddit(ctx, canonical)
	}
	if redditShareURL(page) || (safePlatformURL(page) && page.Hostname() == "redd.it" && redditShortID(page) != "") {
		canonical, err := c.resolvePlatformURL(ctx, page, "Reddit", func(host string) bool {
			return host == "redd.it" || redditHost(host)
		}, redditPostURL)
		if err != nil {
			return "", err
		}
		return c.fetchEveryInfraReddit(ctx, canonical)
	}

	if canonical := bilibiliVideoURL(page); canonical != "" {
		return c.fetchEveryInfraVideo(ctx, "bilibili", canonical, "subtitles", "subtitles")
	}
	if safePlatformURL(page) && page.Hostname() == "b23.tv" && page.Path != "/" && page.Path != "" {
		canonical, err := c.resolvePlatformURL(ctx, page, "Bilibili", bilibiliHost, bilibiliVideoURL)
		if err != nil {
			return "", err
		}
		return c.fetchEveryInfraVideo(ctx, "bilibili", canonical, "subtitles", "subtitles")
	}

	if canonical := youtubeVideoURL(page); canonical != "" {
		return c.fetchEveryInfraVideo(ctx, "youtube", canonical, "transcript", "transcript")
	}

	if canonical := taobaoProductURL(page); canonical != "" {
		return c.fetchEveryInfraTaobao(ctx, canonical)
	}
	if itemID := jdItemID(page); itemID != "" {
		return c.fetchEveryInfraJD(ctx, itemID)
	}
	if canonical := xianyuItemURL(page); canonical != "" {
		return c.fetchEveryInfraXianyu(ctx, canonical)
	}

	return c.fetchParallel(ctx, input.URL, objective)
}

// resolvePlatformURL 在限定自有域名内逐跳解析分享短链（最多 3 跳），拿到规范内容地址后返回，防止凭证泄漏或跳转到外站。
func (c *webClient) resolvePlatformURL(
	ctx context.Context,
	page *url.URL,
	label string,
	allowHost func(host string) bool,
	extract func(u *url.URL) string,
) (string, error) {
	requestContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	current := *page
	current.Fragment = ""
	for range 3 {
		next, err := c.platformRedirect(requestContext, &current)
		if err != nil {
			return "", err
		}
		if !safePlatformURL(next) || !allowHost(next.Hostname()) {
			return "", fmt.Errorf("%s share URL redirected outside %s", label, label)
		}
		if canonical := extract(next); canonical != "" {
			return canonical, nil
		}
		current = *next
	}
	return "", fmt.Errorf("%s share URL exceeded 3 redirects", label)
}

// fetchEveryInfraObject 调用返回单个 JSON 对象的 EveryInfra 动作并返回结果键值表。
func (c *webClient) fetchEveryInfraObject(ctx context.Context, platform, action string, params map[string]any) (map[string]json.RawMessage, error) {
	var response struct {
		Results map[string]json.RawMessage `json:"results"`
	}
	if err := c.postEveryInfra(ctx, platform, action, params, &response); err != nil {
		return nil, err
	}
	return response.Results, nil
}

// fetchWeChatOrRednote 用 EveryInfra 读取微信文章或小红书笔记，校验正文或配图非空后剥离 HTML 返回。
func (c *webClient) fetchWeChatOrRednote(ctx context.Context, page *url.URL, platform string) (string, error) {
	action, bodyField := "article_detail", "content_text"
	if platform == "xiaohongshu" {
		action, bodyField = "note", "text"
	}
	results, err := c.fetchEveryInfraObject(ctx, platform, action, map[string]any{"url": page.String()})
	if err != nil {
		return "", err
	}
	var text string
	json.Unmarshal(results[bodyField], &text)
	var images []string
	json.Unmarshal(results["images"], &images)
	hasImage := false
	for _, image := range images {
		hasImage = hasImage || strings.TrimSpace(image) != ""
	}
	if strings.TrimSpace(text) == "" && !(platform == "xiaohongshu" && hasImage) {
		return "", errors.New("EveryInfra returned no page content")
	}
	delete(results, "content_html")
	encoded, err := json.Marshal(results)
	return string(encoded), err
}

// fetchEveryInfraVideo 并发调用视频平台的详情与口播文稿/字幕接口，合并返回元数据与文本内容；文稿失败或无语音不丢弃已取得的视频详情。
func (c *webClient) fetchEveryInfraVideo(ctx context.Context, platform, canonicalURL, transcriptAction, transcriptKey string) (string, error) {
	params := map[string]any{"url": canonicalURL}
	var (
		videoResults      map[string]json.RawMessage
		videoErr          error
		transcriptResults map[string]json.RawMessage
		transcriptErr     error
		waitGroup         sync.WaitGroup
	)
	waitGroup.Go(func() {
		videoResults, videoErr = c.fetchEveryInfraObject(ctx, platform, "video", params)
	})
	waitGroup.Go(func() {
		transcriptResults, transcriptErr = c.fetchEveryInfraObject(ctx, platform, transcriptAction, params)
	})
	waitGroup.Wait()

	if videoErr != nil {
		return "", videoErr
	}
	if len(videoResults) == 0 {
		return "", fmt.Errorf("EveryInfra returned no %s video content", platform)
	}
	if transcriptErr != nil {
		videoResults[transcriptKey+"_error"], _ = json.Marshal(transcriptErr.Error())
	} else if compact := compactTranscript(transcriptResults); len(compact) > 0 {
		videoResults[transcriptKey], _ = json.Marshal(compact)
	}
	encoded, err := json.Marshal(videoResults)
	return string(encoded), err
}

// compactTranscript 从文稿/字幕接口响应中仅保留语言与文本字段，避免重复拷贝视频元数据。
func compactTranscript(raw map[string]json.RawMessage) map[string]json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, 4)
	for _, key := range []string{"language", "available_languages", "text", "segments"} {
		value, ok := raw[key]
		if !ok || len(value) == 0 || string(value) == "null" || string(value) == `""` || string(value) == "[]" {
			continue
		}
		out[key] = value
	}
	if _, hasText := out["text"]; !hasText {
		if _, hasSegments := out["segments"]; !hasSegments {
			return nil
		}
	}
	return out
}

// fetchEveryInfraReddit 并发拉取 Reddit 主帖详情与热门评论（含嵌套回复），合并为完整讨论内容返回。
func (c *webClient) fetchEveryInfraReddit(ctx context.Context, canonicalURL string) (string, error) {
	var (
		postResults  map[string]json.RawMessage
		postErr      error
		commentsResp struct {
			Results []json.RawMessage `json:"results"`
		}
		commentsErr error
		waitGroup   sync.WaitGroup
	)
	waitGroup.Go(func() {
		postResults, postErr = c.fetchEveryInfraObject(ctx, "reddit", "post_detail", map[string]any{"url": canonicalURL})
	})
	waitGroup.Go(func() {
		commentsErr = c.postEveryInfra(ctx, "reddit", "comments", map[string]any{
			"url":   canonicalURL,
			"limit": redditFetchCommentsLimit,
		}, &commentsResp)
	})
	waitGroup.Wait()

	if postErr != nil {
		return "", postErr
	}
	if len(postResults) == 0 {
		return "", errors.New("EveryInfra returned no Reddit post content")
	}
	if commentsErr != nil {
		postResults["comments_error"], _ = json.Marshal(commentsErr.Error())
	} else if len(commentsResp.Results) > 0 {
		postResults["comments"], _ = json.Marshal(commentsResp.Results)
	}
	encoded, err := json.Marshal(postResults)
	return string(encoded), err
}

// fetchEveryInfraTaobao 用 EveryInfra 读取淘宝/天猫商品详情，剔除冗长的 description_html 后返回结构化价格、SKU 与评价。
func (c *webClient) fetchEveryInfraTaobao(ctx context.Context, productURL string) (string, error) {
	results, err := c.fetchEveryInfraObject(ctx, "taobao", "product_detail", map[string]any{"url": productURL})
	if err != nil {
		return "", err
	}
	if len(results) == 0 {
		return "", errors.New("EveryInfra returned no Taobao product content")
	}
	delete(results, "description_html")
	encoded, err := json.Marshal(results)
	return string(encoded), err
}

// fetchEveryInfraJD 用 EveryInfra 按数字 item_id 读取京东商品详情。
func (c *webClient) fetchEveryInfraJD(ctx context.Context, itemID string) (string, error) {
	results, err := c.fetchEveryInfraObject(ctx, "jd", "product_detail", map[string]any{"item_id": itemID})
	if err != nil {
		return "", err
	}
	if len(results) == 0 {
		return "", errors.New("EveryInfra returned no JD product content")
	}
	encoded, err := json.Marshal(results)
	return string(encoded), err
}

// fetchEveryInfraXianyu 按 xianyu/item_detail 的数组契约读取单条闲鱼商品详情并解包首条结果。
func (c *webClient) fetchEveryInfraXianyu(ctx context.Context, canonicalURL string) (string, error) {
	var response struct {
		Results []map[string]json.RawMessage `json:"results"`
	}
	if err := c.postEveryInfra(ctx, "xianyu", "item_detail", map[string]any{"urls": []string{canonicalURL}}, &response); err != nil {
		return "", err
	}
	if len(response.Results) == 0 || len(response.Results[0]) == 0 {
		return "", errors.New("EveryInfra returned no Xianyu item content")
	}
	encoded, err := json.Marshal(response.Results[0])
	return string(encoded), err
}

// fetchParallel 用 Parallel 提取普通网页内容：传了 objective 时只取目标相关摘录，未传时取完整正文交由上层渐进式披露处理。
func (c *webClient) fetchParallel(ctx context.Context, pageURL, objective string) (string, error) {
	credentials, err := c.services.Load(services.Parallel)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	var response struct {
		Results []struct {
			FullContent string   `json:"full_content"`
			Excerpts    []string `json:"excerpts"`
		} `json:"results"`
		Errors []struct {
			ErrorType      string `json:"error_type"`
			HTTPStatusCode *int   `json:"http_status_code"`
			Content        string `json:"content"`
		} `json:"errors"`
	}
	advanced := map[string]any{
		"fetch_policy": map[string]any{"max_age_seconds": 600, "timeout_seconds": 60, "disable_cache_fallback": true},
	}
	payload := map[string]any{
		"urls":              []string{pageURL},
		"advanced_settings": advanced,
	}
	if objective != "" {
		payload["objective"] = objective
		advanced["full_content"] = false
		advanced["excerpt_settings"] = map[string]any{"max_chars_per_result": parallelObjectiveMaxExcerptChars}
	} else {
		advanced["full_content"] = true
	}
	if err := c.postJSON(ctx, "https://api.parallel.ai/v1/extract", "x-api-key", credentials.APIKey, payload, &response); err != nil {
		return "", err
	}
	if len(response.Errors) > 0 {
		failure := response.Errors[0]
		status := ""
		if failure.HTTPStatusCode != nil {
			status = fmt.Sprintf(" HTTP %d", *failure.HTTPStatusCode)
		}
		return "", fmt.Errorf("Parallel extraction failed: %s%s %s", failure.ErrorType, status, boundedWebError(failure.Content))
	}
	if len(response.Results) > 0 {
		page := response.Results[0]
		if objective == "" && strings.TrimSpace(page.FullContent) != "" {
			return page.FullContent, nil
		}
		excerpts := []string{}
		for _, excerpt := range page.Excerpts {
			if strings.TrimSpace(excerpt) != "" {
				excerpts = append(excerpts, excerpt)
			}
		}
		if len(excerpts) > 0 {
			return strings.Join(excerpts, "\n\n"), nil
		}
		if objective != "" {
			return "", errors.New("Parallel returned no excerpts matching the objective; retry fetch_url without objective to read the full page")
		}
	}
	return "", errors.New("Parallel returned no page content")
}

// safePlatformURL 判断网址是否可交给平台专用通道：只接受无凭证、无显式端口的 HTTP(S) 地址。
func safePlatformURL(page *url.URL) bool {
	return (page.Scheme == "http" || page.Scheme == "https") && page.User == nil && page.Port() == ""
}

// rednotePath 匹配小红书笔记详情页的路径形状。
var rednotePath = regexp.MustCompile(`(?i)^/(explore|discovery/item)/[a-z0-9]+(/|$)`)

// rednoteHost 判断主机名是否为小红书自有域名。
func rednoteHost(host string) bool {
	switch host {
	case "xiaohongshu.com", "www.xiaohongshu.com", "rednote.com", "www.rednote.com":
		return true
	}
	return false
}

// rednoteURL 把小红书与 RedNote 域名的笔记链接归一到 xiaohongshu.com，不是笔记链接时返回 nil。
func rednoteURL(page *url.URL) *url.URL {
	if !safePlatformURL(page) || !rednotePath.MatchString(page.Path) || !rednoteHost(page.Hostname()) {
		return nil
	}
	note := *page
	note.Host = "www.xiaohongshu.com"
	note.Fragment = ""
	return &note
}

// digitsPattern 匹配纯数字 ID（用于抖音、淘宝、京东、闲鱼商品或视频编号）。
var digitsPattern = regexp.MustCompile(`^[0-9]+$`)

// douyinHost 判断主机名是否为抖音自有域名（含短链与分享域）。
func douyinHost(host string) bool {
	switch host {
	case "douyin.com", "www.douyin.com", "m.douyin.com", "v.douyin.com", "iesdouyin.com", "www.iesdouyin.com":
		return true
	}
	return false
}

// douyinVideoURL 从抖音视频或图文链接（含 modal_id 参数）提取规范地址 https://www.douyin.com/video/<id>。
func douyinVideoURL(page *url.URL) string {
	if !safePlatformURL(page) || !douyinHost(page.Hostname()) || page.Hostname() == "v.douyin.com" {
		return ""
	}
	parts := strings.FieldsFunc(page.Path, func(r rune) bool { return r == '/' })
	var id string
	switch {
	case len(parts) >= 2 && (parts[0] == "video" || parts[0] == "note"):
		id = parts[1]
	case len(parts) >= 3 && parts[0] == "share" && (parts[1] == "video" || parts[1] == "note"):
		id = parts[2]
	default:
		id = strings.TrimSpace(page.Query().Get("modal_id"))
	}
	if digitsPattern.MatchString(id) {
		return "https://www.douyin.com/video/" + id
	}
	return ""
}

// redditHost 判断主机名是否为 Reddit 自家域名。
func redditHost(host string) bool {
	switch host {
	case "reddit.com", "www.reddit.com", "old.reddit.com", "new.reddit.com", "np.reddit.com", "m.reddit.com":
		return true
	}
	return false
}

// redditID 匹配 Reddit 帖子 ID 的字符形状。
var redditID = regexp.MustCompile(`(?i)^[a-z0-9]+$`)

// redditShortID 从 redd.it 短链提取帖子 ID，供短链重定向前判定使用。
func redditShortID(page *url.URL) string {
	parts := strings.FieldsFunc(page.Path, func(r rune) bool { return r == '/' })
	if len(parts) > 0 && redditID.MatchString(parts[0]) {
		return strings.ToLower(parts[0])
	}
	return ""
}

// redditPostURL 从 Reddit 帖子链接提取规范地址，优先保留 /r/<subreddit>/comments/<id>/ 完整路径以匹配 EveryInfra 契约。
func redditPostURL(page *url.URL) string {
	if !safePlatformURL(page) || !redditHost(page.Hostname()) {
		return ""
	}
	parts := strings.FieldsFunc(page.Path, func(r rune) bool { return r == '/' })
	if len(parts) >= 4 && parts[0] == "r" && parts[2] == "comments" && redditID.MatchString(parts[3]) {
		return "https://www.reddit.com/r/" + parts[1] + "/comments/" + strings.ToLower(parts[3]) + "/"
	}
	if len(parts) >= 2 && (parts[0] == "comments" || parts[0] == "gallery") && redditID.MatchString(parts[1]) {
		return "https://www.reddit.com/comments/" + strings.ToLower(parts[1]) + "/"
	}
	return ""
}

// redditShareURL 判断链接是否为待解析的 Reddit 分享短链形状。
func redditShareURL(page *url.URL) bool {
	parts := strings.FieldsFunc(page.Path, func(r rune) bool { return r == '/' })
	return safePlatformURL(page) && redditHost(page.Hostname()) && len(parts) == 4 && parts[0] == "r" && parts[2] == "s"
}

// bilibiliBVID 匹配 B 站视频 BV 号。
var bilibiliBVID = regexp.MustCompile(`^BV[0-9A-Za-z]+$`)

// bilibiliHost 判断主机名是否为 B 站自有域名（含 b23.tv 短链域）。
func bilibiliHost(host string) bool {
	switch host {
	case "bilibili.com", "www.bilibili.com", "m.bilibili.com", "b23.tv":
		return true
	}
	return false
}

// bilibiliVideoURL 从 B 站视频链接提取规范地址 https://www.bilibili.com/video/<BVID>。
func bilibiliVideoURL(page *url.URL) string {
	if !safePlatformURL(page) || !bilibiliHost(page.Hostname()) || page.Hostname() == "b23.tv" {
		return ""
	}
	parts := strings.FieldsFunc(page.Path, func(r rune) bool { return r == '/' })
	if len(parts) >= 2 && parts[0] == "video" && bilibiliBVID.MatchString(parts[1]) {
		return "https://www.bilibili.com/video/" + parts[1]
	}
	return ""
}

// youtubeVideoIDPattern 匹配 YouTube 视频 ID 字符形状。
var youtubeVideoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{6,32}$`)

// youtubeVideoURL 从 YouTube 播放、短链、Shorts 与直播链接提取规范地址 https://www.youtube.com/watch?v=<id>。
func youtubeVideoURL(page *url.URL) string {
	if !safePlatformURL(page) {
		return ""
	}
	parts := strings.FieldsFunc(page.Path, func(r rune) bool { return r == '/' })
	var id string
	switch page.Hostname() {
	case "youtu.be":
		if len(parts) >= 1 {
			id = parts[0]
		}
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		switch {
		case page.Path == "/watch":
			id = strings.TrimSpace(page.Query().Get("v"))
		case len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "live" || parts[0] == "embed"):
			id = parts[1]
		}
	default:
		return ""
	}
	if youtubeVideoIDPattern.MatchString(id) {
		return "https://www.youtube.com/watch?v=" + id
	}
	return ""
}

// taobaoProductURL 识别淘宝、天猫商品页与 e.tb.cn / m.tb.cn 短链，去除了 fragment 后直接交给 EveryInfra 解析。
func taobaoProductURL(page *url.URL) string {
	if !safePlatformURL(page) {
		return ""
	}
	switch page.Hostname() {
	case "e.tb.cn", "m.tb.cn":
		if page.Path == "" || page.Path == "/" {
			return ""
		}
		clean := *page
		clean.Fragment = ""
		return clean.String()
	case "item.taobao.com", "item.m.taobao.com", "h5.m.taobao.com",
		"detail.tmall.com", "detail.m.tmall.com", "chaoshi.detail.tmall.com", "detail.tmall.hk":
		if id := strings.TrimSpace(page.Query().Get("id")); digitsPattern.MatchString(id) {
			clean := *page
			clean.Fragment = ""
			return clean.String()
		}
	}
	return ""
}

// jdItemPath 匹配京东 PC 与移动端商品页路径中的数字 SKU ID。
var jdItemPath = regexp.MustCompile(`^/(?:product/)?([0-9]+)\.html$`)

// jdItemID 从京东商品链接中提取纯数字 item_id。
func jdItemID(page *url.URL) string {
	if !safePlatformURL(page) {
		return ""
	}
	switch page.Hostname() {
	case "item.jd.com", "item.m.jd.com", "item.jd.hk", "npcitem.jd.hk", "item.yiyaojd.com":
		if match := jdItemPath.FindStringSubmatch(page.Path); len(match) == 2 {
			return match[1]
		}
	case "wqitem.jd.com":
		if sku := strings.TrimSpace(page.Query().Get("sku")); digitsPattern.MatchString(sku) {
			return sku
		}
	}
	return ""
}

// xianyuItemURL 从闲鱼（Goofish）商品链接提取规范地址 https://www.goofish.com/item?id=<digits>。
func xianyuItemURL(page *url.URL) string {
	if !safePlatformURL(page) {
		return ""
	}
	switch page.Hostname() {
	case "goofish.com", "www.goofish.com", "h5.m.goofish.com", "2.taobao.com":
		if id := strings.TrimSpace(page.Query().Get("id")); digitsPattern.MatchString(id) {
			return "https://www.goofish.com/item?id=" + id
		}
	}
	return ""
}
