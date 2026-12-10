// 本文件实现 search_weixin 工具：通过 EveryInfra 搜索微信公众号文章，返回标题、链接、摘要、公众号名与发布时间。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchWeixinTool 登记 search_weixin：联网请求在事务外执行，回执单独提交。
var searchWeixinTool = Tool{
	Name:       "search_weixin",
	StatusText: "正在搜索微信文章",
	Definition: functionDefinition(
		"search_weixin",
		"Search Weixin (WeChat) Official Account articles via EveryInfra. Returns titles, URLs, summaries, account names and publication times. Supports category (ALL, LATEST, HOT) and limit (1-100, default 20). Read relevant articles with fetch_url before using them as evidence.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"category": {
					Type:    "string",
					Enum:    []string{"ALL", "LATEST", "HOT"},
					Default: "ALL",
				},
				"limit": {
					Type:    "integer",
					Minimum: 1,
					Maximum: 100,
					Default: 20,
				},
			},
			Required: []string{"query"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchWeixin(ctx, json.RawMessage(arguments))
	},
}

// weixinSearchResult 保留微信公众号文章的核心检索字段，供模型筛选后再用 fetch_url 读正文。
type weixinSearchResult struct {
	Title       string `json:"title,omitempty"`
	URL         string `json:"url,omitempty"`
	Summary     string `json:"summary,omitempty"`
	AccountName string `json:"account_name,omitempty"`
	PostedAt    string `json:"posted_at,omitempty"`
}

// searchWeixin 校验模型参数并调用 EveryInfra 的 wechat_oa/article_search；不暴露依赖个人登录态的栏目。
func (c *webClient) searchWeixin(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query    string `json:"query"`
		Category string `json:"category"`
		Limit    *int   `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_weixin requires a non-empty query")
	}
	if input.Category != "" && input.Category != "ALL" && input.Category != "LATEST" && input.Category != "HOT" {
		return "", errors.New("search_weixin category must be ALL, LATEST, or HOT")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 100) {
		return "", errors.New("search_weixin limit must be between 1 and 100")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Category != "" && input.Category != "ALL" {
		params["category"] = input.Category
	}
	if input.Limit != nil {
		params["limit"] = *input.Limit
	}

	// 指针区分空列表与字段缺失，避免把供应商畸形响应误判为无结果。
	var response struct {
		Results *[]weixinSearchResult `json:"results"`
	}
	if err := c.postEveryInfra(ctx, "wechat_oa", "article_search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Weixin search response")
	}

	results := make([]weixinSearchResult, 0, len(*response.Results))
	for _, item := range *response.Results {
		item.Title = strings.TrimSpace(item.Title)
		item.URL = strings.TrimSpace(item.URL)
		if item.Title == "" || item.URL == "" {
			continue
		}
		item.Summary = strings.TrimSpace(item.Summary)
		item.AccountName = strings.TrimSpace(item.AccountName)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results []weixinSearchResult `json:"results"`
	}{Results: results})
	return string(encoded), err
}
