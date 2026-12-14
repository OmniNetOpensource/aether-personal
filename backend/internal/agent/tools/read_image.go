// 本文件实现统一的 read_image 工具：读取公网直接图片地址或沙箱 /mnt/workspace 内的图片文件，校验真实字节后写入该用户的 OSS，回执只保存对象引用。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
)

// readImageTool 登记 read_image：支持公网 HTTP(S) 图片与 /mnt/workspace 工作区图片；读取发生在事务外，回执单独提交。
var readImageTool = Tool{
	Name:       "read_image",
	StatusText: "正在查看图片",
	Definition: functionDefinition(
		"read_image",
		"Read the visual content of one JPEG, PNG, GIF, or WebP image (up to 20 MiB) from either a direct HTTP(S) URL or an absolute file path inside /mnt/workspace. Returns the image for inspection and a persistent oss:// source for OpenUI Image or ImageGallery. This tool does not post to chat. Use fetch_url for webpages.",
		toolParams{
			Properties: map[string]toolParam{
				"source": {
					Type:        "string",
					Description: "Direct HTTP(S) image URL, or an absolute file path inside /mnt/workspace (for example /mnt/workspace/preview/thumbnails.png)",
				},
			},
			Required: []string{"source"},
		},
	),
	OutsideTransaction: true,
	ContentArray:       true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return readImage(ctx, deps, userID, json.RawMessage(arguments))
	},
}

// readImage 按来源分派读取：工作区绝对路径交给沙箱只读接口，公网地址走防 SSRF 下载并校验魔数，统一落 OSS 返回文本段加 oss:// 图片段。
func readImage(ctx context.Context, deps Dependencies, userID uuid.UUID, args json.RawMessage) (string, error) {
	var input struct {
		Source string `json:"source"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	source := strings.TrimSpace(input.Source)
	if source == "" {
		return "", errors.New("read_image requires an HTTP(S) image URL or an absolute path inside /mnt/workspace")
	}
	if strings.HasPrefix(source, "/") {
		return deps.Sandbox.ReadImage(ctx, userID, source)
	}
	page, err := url.Parse(source)
	if err != nil || page.Hostname() == "" || (page.Scheme != "http" && page.Scheme != "https") || page.User != nil {
		return "", errors.New("read_image requires an HTTP(S) image URL without credentials or an absolute path inside /mnt/workspace")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, page.String(), nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AetherBot/1.0)")
	response, err := imageClient.Do(request)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return "", errors.New("image request timed out")
		}
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("image HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, storage.MaxImageBytes+1))
	if err != nil {
		return "", err
	}
	mime, err := storage.ValidateBytes(data)
	if err != nil {
		return "", err
	}
	image, err := deps.Storage.Put(ctx, userID, "image", data)
	if err != nil {
		return "", err
	}
	fetchedFrom := request.URL.String()
	text := fmt.Sprintf("Image fetched from %s. MIME %s, %d bytes.", fetchedFrom, mime, image.Size)
	if response.Request != nil && response.Request.URL != nil && response.Request.URL.String() != fetchedFrom {
		text = fmt.Sprintf("Image fetched from %s (redirected to %s). MIME %s, %d bytes.", fetchedFrom, response.Request.URL.String(), mime, image.Size)
	}
	encoded, err := json.Marshal([]any{
		map[string]string{"type": "text", "text": text + " OpenUI source: " + image.StorageURL},
		map[string]any{"type": "image_url", "image_url": map[string]string{"url": image.StorageURL}},
	})
	return string(encoded), err
}

// imageClient 只连接公网地址，最多跟随 3 次跳转；不走环境代理，避免代理绕过地址检查。
var imageClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           dialPublicImage,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	},
	CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errors.New("image URL exceeded 3 redirects")
		}
		if request.URL == nil || request.URL.Hostname() == "" || request.URL.User != nil || (request.URL.Scheme != "http" && request.URL.Scheme != "https") {
			return errors.New("image URL redirected to an unsupported URL")
		}
		return nil
	},
}

// dialPublicImage 在真正连接前解析地址，只拨公网 IP，拒绝本机、内网和链路本地地址。
func dialPublicImage(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("image URL lookup failed: %w", err)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var dialErr error
	denied := false
	for _, ip := range ips {
		if !publicImageIP(ip.IP) {
			denied = true
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err != nil {
			dialErr = err
			continue
		}
		return conn, nil
	}
	if dialErr != nil {
		return nil, dialErr
	}
	if denied {
		return nil, errors.New("image URL resolves to a non-public address")
	}
	return nil, errors.New("image URL has no address")
}

// publicImageIP 接受全球单播地址，排除私网。Go 的 IsGlobalUnicast 仍会把私网当成单播。
func publicImageIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate()
}
