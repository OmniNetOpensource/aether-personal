// 本文件在来源气泡展开时读取公开网页的标题、摘要和小图，不转发登录凭证，也不把网页内容写入消息。

package httpapi

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// linkPreviewData 只返回可直接显示的文字与可选图片，点击地址始终由正文原链接决定。
type linkPreviewData struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Image       string `json:"image,omitempty"`
}

// 先收集文档基址和图片引用，读完 head 后再解析，避免依赖 base 和 meta 的先后顺序。
type previewImageRef struct {
	base   string
	source string
}

// 除 Go 已识别的私网、本地和组播地址外，排除共享、文档、过渡和保留网段。
// IPv6 只允许已分配给全球单播的 2000::/3，避免地址转换前缀绕过 IPv4 限制。
var previewIPv6 = netip.MustParsePrefix("2000::/3")
var blockedPreviewNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

// checkPreviewAddress 在 DNS 解析之后、每个 TCP 连接发出之前检查同一个地址，避免二次解析。
func checkPreviewAddress(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := target.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !previewIPv6.Contains(ip)) {
		return errors.New("非公网预览地址")
	}
	for _, prefix := range blockedPreviewNetworks {
		if prefix.Contains(ip) {
			return errors.New("保留预览地址")
		}
	}
	return nil
}

// allowedPreviewURL 对网页、图片和每次跳转都只开放 HTTP(S) 的标准端口。
func allowedPreviewURL(u *url.URL) bool {
	if u.User != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") {
		return false
	}
	port := u.Port()
	return (u.Scheme == "https" && (port == "" || port == "443")) ||
		(u.Scheme == "http" && (port == "" || port == "80"))
}

// fetchPreviewResource 新建匿名 GET 请求，成功时由调用方按资源类型限制读取量并关闭响应体。
func (s *server) fetchPreviewResource(ctx context.Context, target *url.URL) (*http.Response, error) {
	if !allowedPreviewURL(target) {
		return nil, errors.New("不支持的预览地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.previewClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, errors.New(resp.Status)
	}
	return resp, nil
}

// previewText 合并网页排版空白，避免超长元数据进入卡片和浏览器缓存。
func previewText(value string, limit int) string {
	text := strings.Join(strings.Fields(value), " ")
	for i := range text {
		if limit == 0 {
			return text[:i]
		}
		limit--
	}
	return text
}

// readPreviewHead 只扫描文档头，优先采用分享元数据，普通网页仍可使用 title 和 description。
func readPreviewHead(resp *http.Response) (linkPreviewData, previewImageRef, error) {
	defer resp.Body.Close()
	contentType := resp.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || (mediaType != "text/html" && mediaType != "application/xhtml+xml") {
		return linkPreviewData{}, previewImageRef{}, errors.New("非 HTML 网页")
	}
	reader, err := charset.NewReader(io.LimitReader(resp.Body, 256<<10), contentType)
	if err != nil {
		return linkPreviewData{}, previewImageRef{}, err
	}

	// 跳过脚本和样式正文，遇到正文或读取上限就停止，不构建整棵 DOM。
	tokens := html.NewTokenizer(reader)
	var image previewImageRef
	meta := make(map[string]string)
scan:
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			if tokens.Err() != io.EOF {
				return linkPreviewData{}, previewImageRef{}, tokens.Err()
			}
			break scan
		case html.EndTagToken:
			if name, _ := tokens.TagName(); string(name) == "head" {
				break scan
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := tokens.Token()
			switch tag.Data {
			case "body":
				break scan
			case "title":
				if tokens.Next() == html.TextToken {
					meta["title"] = string(tokens.Text())
				}
			case "base":
				for _, attr := range tag.Attr {
					if attr.Key == "href" && image.base == "" {
						image.base = strings.TrimSpace(attr.Val)
					}
				}
			case "meta":
				var key, value string
				for _, attr := range tag.Attr {
					switch attr.Key {
					case "property", "name":
						key = strings.ToLower(attr.Val)
					case "content":
						value = strings.TrimSpace(attr.Val)
					}
				}
				if meta[key] == "" {
					meta[key] = value
				}
			}
		}
	}

	image.source = cmp.Or(meta["og:image"], meta["twitter:image"])
	return linkPreviewData{
		Title:       previewText(cmp.Or(meta["og:title"], meta["twitter:title"], meta["title"]), 200),
		Description: previewText(cmp.Or(meta["og:description"], meta["description"], meta["twitter:description"]), 400),
	}, image, nil
}

// previewImage 从最终网页地址和文档基址解析配图，限制图片体积和格式，浏览器无需直连第三方。
func (s *server) previewImage(ctx context.Context, page *url.URL, image previewImageRef) (string, error) {
	base, err := page.Parse(image.base)
	if err != nil {
		return "", err
	}
	target, err := base.Parse(image.source)
	if err != nil {
		return "", err
	}
	resp, err := s.fetchPreviewResource(ctx, target)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	const imageLimit = 512 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, imageLimit+1))
	if err != nil {
		return "", err
	}
	if len(data) > imageLimit {
		return "", errors.New("预览图过大")
	}
	mediaType := http.DetectContentType(data)
	switch mediaType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data), nil
	default:
		return "", errors.New("不支持的预览图格式")
	}
}

// linkPreview 为悬停请求设定总预算。预览不可用时前端保留原始来源，图片失败不影响已取得的文字。
func (s *server) linkPreview(w http.ResponseWriter, r *http.Request, _ uuid.UUID) {
	var input struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&input); err != nil {
		http.Error(w, "链接无效", http.StatusBadRequest)
		return
	}
	target, err := url.Parse(input.URL)
	if err != nil || !target.IsAbs() {
		http.Error(w, "链接无效", http.StatusBadRequest)
		return
	}

	// 达到并发上限时直接结束，避免为已移出视口的气泡排队。
	select {
	case s.previewSlots <- struct{}{}:
		defer func() { <-s.previewSlots }()
	default:
		http.Error(w, "预览请求过多", http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	resp, err := s.fetchPreviewResource(ctx, target)
	if err != nil {
		http.Error(w, "网页暂不可用", http.StatusBadGateway)
		return
	}
	preview, image, err := readPreviewHead(resp)
	if err != nil {
		http.Error(w, "无法读取网页信息", http.StatusUnprocessableEntity)
		return
	}

	// 配图只占用剩余时间中的一小段，不让慢图拖住文字预览。
	if image.source != "" {
		imageCtx, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
		defer stop()
		if data, err := s.previewImage(imageCtx, resp.Request.URL, image); err == nil {
			preview.Image = data
		}
	}
	writeAdminJSON(w, preview)
}
