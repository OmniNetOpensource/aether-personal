// 本文件实现 search_douyin 工具：通过 EveryInfra 搜索抖音视频，支持排序、发布时间筛选、条数控制与游标翻页，并返回正文、互动数据与视频链接。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchDouyinTool 登记 search_douyin：联网请求在事务外执行，回执单独提交。
var searchDouyinTool = Tool{
	Name:       "search_douyin",
	StatusText: "正在搜索抖音",
	Definition: functionDefinition(
		"search_douyin",
		"Search Douyin (Chinese TikTok) videos via EveryInfra. Returns video URLs, titles/captions, authors, publication times, durations, engagement counts, hashtags and an optional next_page_token for pagination. Missing counts are unknown, not zero. Read relevant videos with fetch_url to get full details and spoken transcripts before using them as evidence.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"relevance", "newest", "most_liked"},
					Default: "relevance",
				},
				"publish_time": {
					Type:    "string",
					Enum:    []string{"unlimited", "one_day", "one_week", "half_year"},
					Default: "unlimited",
				},
				"limit": {
					Type:    "integer",
					Minimum: 1,
					Maximum: 50,
					Default: 10,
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
		return client.searchDouyin(ctx, json.RawMessage(arguments))
	},
}

// douyinSearchResult 保留抖音视频的核心内容、作者与互动指标；可空计数与布尔标记用指针区分未知与零/假。
type douyinSearchResult struct {
	ID                  string   `json:"id,omitempty"`
	URL                 string   `json:"url,omitempty"`
	Title               string   `json:"title,omitempty"`
	Text                string   `json:"text,omitempty"`
	MediaType           string   `json:"media_type,omitempty"`
	PostedAt            string   `json:"posted_at,omitempty"`
	DurationSeconds     *int64   `json:"duration_seconds,omitempty"`
	AuthorName          string   `json:"author_name,omitempty"`
	AuthorID            string   `json:"author_id,omitempty"`
	AuthorDouyinID      string   `json:"author_douyin_id,omitempty"`
	AuthorIsVerified    *bool    `json:"author_is_verified,omitempty"`
	AuthorFollowerCount *int64   `json:"author_follower_count,omitempty"`
	LikeCount           *int64   `json:"like_count,omitempty"`
	CommentCount        *int64   `json:"comment_count,omitempty"`
	CollectCount        *int64   `json:"collect_count,omitempty"`
	ShareCount          *int64   `json:"share_count,omitempty"`
	ViewCount           *int64   `json:"view_count,omitempty"`
	Hashtags            []string `json:"hashtags,omitempty"`
	IsAd                *bool    `json:"is_ad,omitempty"`
	CoverImageURL       string   `json:"cover_image_url,omitempty"`
	VideoURL            string   `json:"video_url,omitempty"`
}

// searchDouyin 校验筛选参数并调用 EveryInfra 的 douyin/search；默认传空 page_token 开启单页翻页游标，显式指定大于 10 的 limit 时按批抓取。
func (c *webClient) searchDouyin(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query       string `json:"query"`
		Sort        string `json:"sort"`
		PublishTime string `json:"publish_time"`
		Limit       *int   `json:"limit"`
		PageToken   string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_douyin requires a non-empty query")
	}
	switch input.Sort {
	case "", "relevance", "newest", "most_liked":
	default:
		return "", errors.New("search_douyin sort must be relevance, newest, or most_liked")
	}
	switch input.PublishTime {
	case "", "unlimited", "one_day", "one_week", "half_year":
	default:
		return "", errors.New("search_douyin publish_time must be unlimited, one_day, one_week, or half_year")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 50) {
		return "", errors.New("search_douyin limit must be between 1 and 50")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Sort != "" && input.Sort != "relevance" {
		params["sort"] = input.Sort
	}
	if input.PublishTime != "" && input.PublishTime != "unlimited" {
		params["publish_time"] = input.PublishTime
	}
	pageToken := strings.TrimSpace(input.PageToken)
	if pageToken != "" {
		params["page_token"] = pageToken
	} else if input.Limit != nil && *input.Limit > 10 {
		params["limit"] = *input.Limit
	} else {
		// douyin/search 仅在显式传 page_token="" 时返回下一页游标，且单页约 10 条。
		params["page_token"] = ""
	}

	type rawDouyinResult struct {
		douyinSearchResult
		DurationSec   *int64 `json:"duration_sec"`
		NextPageToken string `json:"next_page_token"`
	}
	var response struct {
		Results       *[]rawDouyinResult `json:"results"`
		NextPageToken string             `json:"next_page_token"`
	}
	if err := c.postEveryInfra(ctx, "douyin", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Douyin search response")
	}

	results := make([]douyinSearchResult, 0, len(*response.Results))
	nextPageToken := strings.TrimSpace(response.NextPageToken)
	for _, raw := range *response.Results {
		if nextPageToken == "" {
			nextPageToken = strings.TrimSpace(raw.NextPageToken)
		}
		item := raw.douyinSearchResult
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		if item.DurationSeconds == nil {
			item.DurationSeconds = raw.DurationSec
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Text = strings.TrimSpace(item.Text)
		item.AuthorName = strings.TrimSpace(item.AuthorName)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results       []douyinSearchResult `json:"results"`
		NextPageToken string               `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: nextPageToken,
	})
	return string(encoded), err
}
