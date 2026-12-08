// 本文件实现 search_google 工具：调用 Serper 搜索 Google 网页，并把结果裁剪成模型可用的标题、链接与摘要。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
)

// searchGoogleTool 登记 search_google：联网请求在事务外执行，回执单独提交。
var searchGoogleTool = Tool{
	Name:               "search_google",
	StatusText:         "正在搜索网页",
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"search_google","description":"Search Google for general web pages. Returns titles, URLs and snippets. Read relevant pages with fetch_url before using them as evidence.","parameters":{"type":"object","additionalProperties":false,"properties":{"query":{"type":"string","minLength":1}},"required":["query"]}}}`),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchGoogle(ctx, json.RawMessage(arguments))
	},
}

// googleSearchResult 是 search_google 对外返回的一条网页搜索结果：标题、链接与摘要。
type googleSearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

// searchGoogle 校验查询词并调用 Serper 执行一次 Google 搜索，过滤缺失链接的条目。
func (c *webClient) searchGoogle(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query string `json:"query"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_google requires a non-empty query")
	}

	credentials, err := c.services.Load(services.Serper)
	if err != nil {
		return "", err
	}
	requestContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var response struct {
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"organic"`
	}
	if err := c.postJSON(requestContext, "https://google.serper.dev/search", "X-API-KEY", credentials.APIKey, map[string]string{"q": input.Query}, &response); err != nil {
		return "", err
	}

	results := make([]googleSearchResult, 0, len(response.Organic))
	for _, item := range response.Organic {
		link := strings.TrimSpace(item.Link)
		if link == "" {
			continue
		}
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = link
		}
		results = append(results, googleSearchResult{
			Title:       title,
			URL:         link,
			Description: strings.TrimSpace(item.Snippet),
		})
	}
	encoded, err := json.Marshal(struct {
		Results []googleSearchResult `json:"results"`
	}{Results: results})
	return string(encoded), err
}
