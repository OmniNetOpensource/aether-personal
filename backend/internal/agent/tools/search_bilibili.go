// 本文件实现 search_bilibili 工具：通过 EveryInfra 搜索 B 站视频，支持排序、发布日期范围筛选、条数控制与游标翻页。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchBilibiliTool 登记 search_bilibili：联网请求在事务外执行，回执单独提交。
var searchBilibiliTool = Tool{
	Name:       "search_bilibili",
	StatusText: "正在搜索 B 站",
	Definition: functionDefinition(
		"search_bilibili",
		"Search Bilibili videos via EveryInfra. Returns video titles, URLs, descriptions, durations, authors, publication times, engagement counts, tags and an optional next_page_token for pagination. Date filters (since/until in YYYY-MM-DD, UTC+8) cannot be combined with sort=most_commented. Missing counts are unknown, not zero. Read relevant videos with fetch_url to get full details and subtitles/transcripts before using them as evidence.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"relevance", "newest", "most_viewed", "most_commented", "most_liked"},
					Default: "relevance",
				},
				"since": {
					Type:        "string",
					Description: "Inclusive start publish date in YYYY-MM-DD (Beijing time, UTC+8).",
				},
				"until": {
					Type:        "string",
					Description: "Inclusive end publish date in YYYY-MM-DD (Beijing time, UTC+8).",
				},
				"limit": {
					Type:    "integer",
					Minimum: 1,
					Maximum: 50,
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
		return client.searchBilibili(ctx, json.RawMessage(arguments))
	},
}

// bilibiliSearchResult 保留 B 站视频的核心检索字段与互动指标；可空计数用指针区分未知与零。
type bilibiliSearchResult struct {
	ID              string   `json:"id,omitempty"`
	URL             string   `json:"url,omitempty"`
	Title           string   `json:"title,omitempty"`
	Text            string   `json:"text,omitempty"`
	DurationSeconds *int64   `json:"duration_seconds,omitempty"`
	DurationText    string   `json:"duration_text,omitempty"`
	PostedAt        string   `json:"posted_at,omitempty"`
	Category        string   `json:"category,omitempty"`
	AuthorName      string   `json:"author_name,omitempty"`
	AuthorID        string   `json:"author_id,omitempty"`
	AuthorURL       string   `json:"author_url,omitempty"`
	ViewCount       *int64   `json:"view_count,omitempty"`
	LikeCount       *int64   `json:"like_count,omitempty"`
	CommentCount    *int64   `json:"comment_count,omitempty"`
	DanmakuCount    *int64   `json:"danmaku_count,omitempty"`
	FavoriteCount   *int64   `json:"favorite_count,omitempty"`
	CoinCount       *int64   `json:"coin_count,omitempty"`
	ShareCount      *int64   `json:"share_count,omitempty"`
	Tags            []string `json:"tags,omitempty"`
}

// searchBilibili 校验排序与日期约束并调用 EveryInfra 的 bilibili/search，将翻页游标收敛到顶层返回。
func (c *webClient) searchBilibili(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query     string `json:"query"`
		Sort      string `json:"sort"`
		Since     string `json:"since"`
		Until     string `json:"until"`
		Limit     *int   `json:"limit"`
		PageToken string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_bilibili requires a non-empty query")
	}
	switch input.Sort {
	case "", "relevance", "newest", "most_viewed", "most_commented", "most_liked":
	default:
		return "", errors.New("search_bilibili sort must be relevance, newest, most_viewed, most_commented, or most_liked")
	}
	since := strings.TrimSpace(input.Since)
	until := strings.TrimSpace(input.Until)
	var sinceDate, untilDate time.Time
	var err error
	if since != "" {
		sinceDate, err = time.Parse("2006-01-02", since)
		if err != nil {
			return "", errors.New("search_bilibili since must be YYYY-MM-DD")
		}
	}
	if until != "" {
		untilDate, err = time.Parse("2006-01-02", until)
		if err != nil {
			return "", errors.New("search_bilibili until must be YYYY-MM-DD")
		}
	}
	if since != "" && until != "" && untilDate.Before(sinceDate) {
		return "", errors.New("search_bilibili until cannot be earlier than since")
	}
	if (since != "" || until != "") && input.Sort == "most_commented" {
		return "", errors.New("search_bilibili cannot combine since/until with sort=most_commented")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 50) {
		return "", errors.New("search_bilibili limit must be between 1 and 50")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Sort != "" && input.Sort != "relevance" {
		params["sort"] = input.Sort
	}
	if since != "" {
		params["since"] = since
	}
	if until != "" {
		params["until"] = until
	}
	if input.Limit != nil {
		params["limit"] = *input.Limit
	}
	if pageToken := strings.TrimSpace(input.PageToken); pageToken != "" {
		params["page_token"] = pageToken
	}

	type rawBilibiliResult struct {
		bilibiliSearchResult
		NextPageToken string `json:"next_page_token"`
	}
	var response struct {
		Results       *[]rawBilibiliResult `json:"results"`
		NextPageToken string               `json:"next_page_token"`
	}
	if err := c.postEveryInfra(ctx, "bilibili", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Bilibili search response")
	}

	results := make([]bilibiliSearchResult, 0, len(*response.Results))
	nextPageToken := strings.TrimSpace(response.NextPageToken)
	for _, raw := range *response.Results {
		if nextPageToken == "" {
			nextPageToken = strings.TrimSpace(raw.NextPageToken)
		}
		item := raw.bilibiliSearchResult
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Text = strings.TrimSpace(item.Text)
		item.AuthorName = strings.TrimSpace(item.AuthorName)
		item.Category = strings.TrimSpace(item.Category)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results       []bilibiliSearchResult `json:"results"`
		NextPageToken string                 `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: nextPageToken,
	})
	return string(encoded), err
}
