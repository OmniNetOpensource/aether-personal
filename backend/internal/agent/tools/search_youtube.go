// 本文件实现 search_youtube 工具：通过 EveryInfra 搜索 YouTube 视频，支持排序、条数控制与游标翻页。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchYouTubeTool 登记 search_youtube：联网请求在事务外执行，回执单独提交。
var searchYouTubeTool = Tool{
	Name:       "search_youtube",
	StatusText: "正在搜索 YouTube",
	Definition: functionDefinition(
		"search_youtube",
		"Search YouTube videos via EveryInfra. Returns video titles, URLs, descriptions, durations, channels, publication times, view/like/comment counts and an optional next_page_token for pagination. Missing counts are unknown, not zero. Read relevant videos with fetch_url to get full metadata and transcripts before using them as evidence.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"relevance", "newest", "most_viewed", "top_rated"},
					Default: "relevance",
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
		return client.searchYouTube(ctx, json.RawMessage(arguments))
	},
}

// youtubeSearchResult 保留 YouTube 视频的核心内容、频道与公开计数；可空计数用指针区分未知与零。
type youtubeSearchResult struct {
	ID                  string   `json:"id,omitempty"`
	URL                 string   `json:"url,omitempty"`
	Title               string   `json:"title,omitempty"`
	Text                string   `json:"text,omitempty"`
	Duration            string   `json:"duration,omitempty"`
	PostedAt            string   `json:"posted_at,omitempty"`
	AuthorName          string   `json:"author_name,omitempty"`
	AuthorUsername      string   `json:"author_username,omitempty"`
	AuthorURL           string   `json:"author_url,omitempty"`
	AuthorFollowerCount *int64   `json:"author_follower_count,omitempty"`
	ViewCount           *int64   `json:"view_count,omitempty"`
	LikeCount           *int64   `json:"like_count,omitempty"`
	CommentCount        *int64   `json:"comment_count,omitempty"`
	Hashtags            []string `json:"hashtags,omitempty"`
}

// searchYouTube 校验筛选参数并调用 EveryInfra 的 youtube/search，返回归一化视频列表与翻页游标。
func (c *webClient) searchYouTube(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query     string `json:"query"`
		Sort      string `json:"sort"`
		Limit     *int   `json:"limit"`
		PageToken string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_youtube requires a non-empty query")
	}
	switch input.Sort {
	case "", "relevance", "newest", "most_viewed", "top_rated":
	default:
		return "", errors.New("search_youtube sort must be relevance, newest, most_viewed, or top_rated")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 50) {
		return "", errors.New("search_youtube limit must be between 1 and 50")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Sort != "" && input.Sort != "relevance" {
		params["sort"] = input.Sort
	}
	if input.Limit != nil {
		params["limit"] = *input.Limit
	}
	if pageToken := strings.TrimSpace(input.PageToken); pageToken != "" {
		params["page_token"] = pageToken
	}

	var response struct {
		Results       *[]youtubeSearchResult `json:"results"`
		NextPageToken string                 `json:"next_page_token"`
	}
	if err := c.postEveryInfra(ctx, "youtube", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid YouTube search response")
	}

	results := make([]youtubeSearchResult, 0, len(*response.Results))
	for _, item := range *response.Results {
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Text = strings.TrimSpace(item.Text)
		item.Duration = strings.TrimSpace(item.Duration)
		item.AuthorName = strings.TrimSpace(item.AuthorName)
		item.AuthorUsername = strings.TrimSpace(item.AuthorUsername)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results       []youtubeSearchResult `json:"results"`
		NextPageToken string                `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: strings.TrimSpace(response.NextPageToken),
	})
	return string(encoded), err
}
