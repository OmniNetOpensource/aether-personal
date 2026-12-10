// 本文件实现 search_twitter 工具：通过 EveryInfra 搜索公开推文，保留正文、媒体与外链、来源、互动数据及翻页游标供模型引用。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchTwitterTool 登记 search_twitter：联网请求在事务外执行，回执单独提交。
var searchTwitterTool = Tool{
	Name:       "search_twitter",
	StatusText: "正在搜索 X",
	Definition: functionDefinition(
		"search_twitter",
		"Search public X (Twitter) posts via EveryInfra. Returns post text, source URLs, media URLs, expanded links, authors, publication times, engagement counts and an optional next_page_token for pagination. Query supports X search operators such as from:, since: and until:. Defaults to Top results (20 per page); latest is only a preference and does not guarantee chronological order. Results may be fewer than requested and are not a complete archive. Cite original post URLs inline where used; missing counts are unknown, not zero.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"limit": {
					Type:    "integer",
					Minimum: 1,
					Maximum: 200,
					Default: 20,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"top", "latest"},
					Default: "top",
				},
				"page_token": {
					Type:        "string",
					Description: "Pagination cursor from the previous response's next_page_token.",
				},
			},
			Required: []string{"query"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchTwitter(ctx, json.RawMessage(arguments))
	},
}

// twitterMedia 保留推文附带图片或视频封面的类型与直链，便于模型按需调用 read_image 查看原图。
type twitterMedia struct {
	Type string `json:"type,omitempty"`
	URL  string `json:"url,omitempty"`
}

// twitterSearchResult 保留推文的来源、正文、媒体外链与公开指标；可空计数与布尔标记使用指针，避免把未知值当成零或假。
type twitterSearchResult struct {
	ID                  string         `json:"id,omitempty"`
	URL                 string         `json:"url,omitempty"`
	Text                string         `json:"text,omitempty"`
	PostedAt            string         `json:"posted_at,omitempty"`
	AuthorUsername      string         `json:"author_username,omitempty"`
	AuthorName          string         `json:"author_name,omitempty"`
	AuthorURL           string         `json:"author_url,omitempty"`
	AuthorFollowerCount *int64         `json:"author_follower_count,omitempty"`
	LikeCount           *int64         `json:"like_count,omitempty"`
	RetweetCount        *int64         `json:"retweet_count,omitempty"`
	ReplyCount          *int64         `json:"reply_count,omitempty"`
	QuoteCount          *int64         `json:"quote_count,omitempty"`
	BookmarkCount       *int64         `json:"bookmark_count,omitempty"`
	ViewCount           *int64         `json:"view_count,omitempty"`
	IsReply             *bool          `json:"is_reply,omitempty"`
	IsQuote             *bool          `json:"is_quote,omitempty"`
	IsRepost            *bool          `json:"is_repost,omitempty"`
	Links               []string       `json:"links,omitempty"`
	Media               []twitterMedia `json:"media,omitempty"`
}

// searchTwitter 校验模型参数并执行一次同步搜索；将每行重复的翻页游标收敛到顶层返回，失败直接交回模型，不自动重试付费请求。
func (c *webClient) searchTwitter(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query     string `json:"query"`
		Limit     *int   `json:"limit"`
		Sort      string `json:"sort"`
		PageToken string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_twitter requires a non-empty query")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 200) {
		return "", errors.New("search_twitter limit must be between 1 and 200")
	}
	if input.Sort != "" && input.Sort != "top" && input.Sort != "latest" {
		return "", errors.New("search_twitter sort must be top or latest")
	}

	// top 沿用供应商默认值；latest 只表达排序偏好，不能保证结果严格按发布时间排列。
	params := map[string]any{"keyword": input.Query}
	if input.Limit != nil {
		params["limit"] = *input.Limit
	}
	if input.Sort == "latest" {
		params["sort"] = input.Sort
	}
	if pageToken := strings.TrimSpace(input.PageToken); pageToken != "" {
		params["page_token"] = pageToken
	}

	// 指针区分空列表与缺失列表；推文没有文章标题，不按文章标题规则过滤，同时提取顶层翻页游标。
	type rawTwitterResult struct {
		twitterSearchResult
		NextPageToken string `json:"next_page_token"`
	}
	var response struct {
		Results *[]rawTwitterResult `json:"results"`
	}
	if err := c.postEveryInfra(ctx, "twitter", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Twitter search response")
	}

	results := make([]twitterSearchResult, 0, len(*response.Results))
	nextPageToken := ""
	for _, raw := range *response.Results {
		if nextPageToken == "" {
			nextPageToken = strings.TrimSpace(raw.NextPageToken)
		}
		results = append(results, raw.twitterSearchResult)
	}
	encoded, err := json.Marshal(struct {
		Results       []twitterSearchResult `json:"results"`
		NextPageToken string                `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: nextPageToken,
	})
	return string(encoded), err
}
