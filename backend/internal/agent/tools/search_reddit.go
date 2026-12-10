// 本文件实现 search_reddit 工具：通过 EveryInfra 搜索 Reddit 公开帖子，支持排序、时间窗口、正文附带与游标翻页。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchRedditTool 登记 search_reddit：联网请求在事务外执行，回执单独提交。
var searchRedditTool = Tool{
	Name:       "search_reddit",
	StatusText: "正在搜索 Reddit",
	Definition: functionDefinition(
		"search_reddit",
		"Search public Reddit posts via EveryInfra. Returns post titles, URLs, excerpts, subreddit names, authors, publication times, upvotes, comment counts, external links and an optional next_page_token for pagination. Defaults to relevance sorting over the past month (date_range=past_month); set date_range=all_time for broader history. Read relevant threads with fetch_url to get full post text and comments before using them as evidence.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"relevance", "newest", "top", "popular", "rising", "controversial"},
					Default: "relevance",
				},
				"date_range": {
					Type:    "string",
					Enum:    []string{"past_hour", "past_day", "past_week", "past_month", "past_year", "all_time"},
					Default: "past_month",
				},
				"include_post_text": {
					Type:        "boolean",
					Default:     false,
					Description: "When true, also reads text attached to image/video/link posts (same price, slightly slower).",
				},
				"limit": {
					Type:    "integer",
					Minimum: 1,
					Maximum: 100,
					Default: 20,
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
		return client.searchReddit(ctx, json.RawMessage(arguments))
	},
}

// redditSearchResult 保留 Reddit 帖子的核心字段与外链信息；互动计数用指针区分未知与零。
type redditSearchResult struct {
	ID             string   `json:"id,omitempty"`
	URL            string   `json:"url,omitempty"`
	Title          string   `json:"title,omitempty"`
	Text           string   `json:"text,omitempty"`
	Community      string   `json:"community,omitempty"`
	AuthorUsername string   `json:"author_username,omitempty"`
	PostedAt       string   `json:"posted_at,omitempty"`
	Flair          string   `json:"flair,omitempty"`
	LikeCount      *int64   `json:"like_count,omitempty"`
	CommentCount   *int64   `json:"comment_count,omitempty"`
	Domain         string   `json:"domain,omitempty"`
	ExternalLink   string   `json:"external_link,omitempty"`
	ImageURLs      []string `json:"image_urls,omitempty"`
}

// searchReddit 校验筛选参数并调用 EveryInfra 的 reddit/search，返回归一化帖子列表与翻页游标。
func (c *webClient) searchReddit(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query           string `json:"query"`
		Sort            string `json:"sort"`
		DateRange       string `json:"date_range"`
		IncludePostText *bool  `json:"include_post_text"`
		Limit           *int   `json:"limit"`
		PageToken       string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_reddit requires a non-empty query")
	}
	switch input.Sort {
	case "", "relevance", "newest", "top", "popular", "rising", "controversial":
	default:
		return "", errors.New("search_reddit sort must be relevance, newest, top, popular, rising, or controversial")
	}
	switch input.DateRange {
	case "", "past_hour", "past_day", "past_week", "past_month", "past_year", "all_time":
	default:
		return "", errors.New("search_reddit date_range must be past_hour, past_day, past_week, past_month, past_year, or all_time")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 100) {
		return "", errors.New("search_reddit limit must be between 1 and 100")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Sort != "" && input.Sort != "relevance" {
		params["sort"] = input.Sort
	}
	if input.DateRange != "" && input.DateRange != "past_month" {
		params["date_range"] = input.DateRange
	}
	if input.IncludePostText != nil && *input.IncludePostText {
		params["include_post_text"] = true
	}
	if input.Limit != nil {
		params["limit"] = *input.Limit
	}
	if pageToken := strings.TrimSpace(input.PageToken); pageToken != "" {
		params["page_token"] = pageToken
	}

	var response struct {
		Results       *[]redditSearchResult `json:"results"`
		NextPageToken string                `json:"next_page_token"`
	}
	if err := c.postEveryInfra(ctx, "reddit", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Reddit search response")
	}

	results := make([]redditSearchResult, 0, len(*response.Results))
	for _, item := range *response.Results {
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Text = strings.TrimSpace(item.Text)
		item.Community = strings.TrimSpace(item.Community)
		item.AuthorUsername = strings.TrimSpace(item.AuthorUsername)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		item.Flair = strings.TrimSpace(item.Flair)
		item.Domain = strings.TrimSpace(item.Domain)
		item.ExternalLink = strings.TrimSpace(item.ExternalLink)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results       []redditSearchResult `json:"results"`
		NextPageToken string               `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: strings.TrimSpace(response.NextPageToken),
	})
	return string(encoded), err
}
