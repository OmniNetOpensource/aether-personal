// 本文件实现 search_rednote 工具：通过 EveryInfra 搜索小红书笔记，支持排序、时间范围、形态筛选与游标翻页，并返回互动数据与商业标识。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchRednoteTool 登记 search_rednote：联网请求在事务外执行，回执单独提交。
var searchRednoteTool = Tool{
	Name:       "search_rednote",
	StatusText: "正在搜索小红书",
	Definition: functionDefinition(
		"search_rednote",
		"Search Xiaohongshu (RedNote) notes via EveryInfra. Returns note titles, URLs, short text snippets, authors, publication times, engagement counts, commercial flags (is_goods_note, is_cooperation_note), location names and an optional next_page_token for pagination. Missing counts are unknown, not zero. Search text may be truncated; read relevant notes with fetch_url for full text and images before using them as evidence.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"relevance", "newest", "most_liked", "most_commented", "most_collected"},
					Default: "relevance",
				},
				"date_range": {
					Type:    "string",
					Enum:    []string{"any_time", "last_24_hours", "last_7_days", "last_30_days", "last_6_months", "last_1_year"},
					Default: "any_time",
				},
				"content_type": {
					Type:    "string",
					Enum:    []string{"all", "image", "video"},
					Default: "all",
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
		return client.searchRednote(ctx, json.RawMessage(arguments))
	},
}

// rednoteSearchResult 保留小红书笔记的关键内容、互动计数与商业合作标识；可空计数与布尔标记用指针区分未知与零/假。
type rednoteSearchResult struct {
	ID                string `json:"id,omitempty"`
	URL               string `json:"url,omitempty"`
	Title             string `json:"title,omitempty"`
	Text              string `json:"text,omitempty"`
	PostedAt          string `json:"posted_at,omitempty"`
	AuthorName        string `json:"author_name,omitempty"`
	AuthorIsVerified  *bool  `json:"author_is_verified,omitempty"`
	LikeCount         *int64 `json:"like_count,omitempty"`
	CollectCount      *int64 `json:"collect_count,omitempty"`
	CommentCount      *int64 `json:"comment_count,omitempty"`
	ShareCount        *int64 `json:"share_count,omitempty"`
	IsVideo           *bool  `json:"is_video,omitempty"`
	IsGoodsNote       *bool  `json:"is_goods_note,omitempty"`
	IsCooperationNote *bool  `json:"is_cooperation_note,omitempty"`
	POIName           string `json:"poi_name,omitempty"`
}

// searchRednote 校验筛选参数并调用 EveryInfra 的 xiaohongshu/search，将每行重复的翻页游标收敛到顶层返回。
func (c *webClient) searchRednote(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query       string `json:"query"`
		Sort        string `json:"sort"`
		DateRange   string `json:"date_range"`
		ContentType string `json:"content_type"`
		PageToken   string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_rednote requires a non-empty query")
	}
	switch input.Sort {
	case "", "relevance", "newest", "most_liked", "most_commented", "most_collected":
	default:
		return "", errors.New("search_rednote sort must be relevance, newest, most_liked, most_commented, or most_collected")
	}
	switch input.DateRange {
	case "", "any_time", "last_24_hours", "last_7_days", "last_30_days", "last_6_months", "last_1_year":
	default:
		return "", errors.New("search_rednote date_range must be any_time, last_24_hours, last_7_days, last_30_days, last_6_months, or last_1_year")
	}
	switch input.ContentType {
	case "", "all", "image", "video":
	default:
		return "", errors.New("search_rednote content_type must be all, image, or video")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Sort != "" && input.Sort != "relevance" {
		params["sort"] = input.Sort
	}
	if input.DateRange != "" && input.DateRange != "any_time" {
		params["date_range"] = input.DateRange
	}
	if input.ContentType != "" && input.ContentType != "all" {
		params["content_type"] = input.ContentType
	}
	if pageToken := strings.TrimSpace(input.PageToken); pageToken != "" {
		params["page_token"] = pageToken
	}

	// 嵌入 rednoteSearchResult 顺带解码每行重复的 next_page_token，再提升到响应顶层减少上下文冗余。
	type rawRednoteResult struct {
		rednoteSearchResult
		NextPageToken string `json:"next_page_token"`
	}
	var response struct {
		Results *[]rawRednoteResult `json:"results"`
	}
	if err := c.postEveryInfra(ctx, "xiaohongshu", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid RedNote search response")
	}

	results := make([]rednoteSearchResult, 0, len(*response.Results))
	nextPageToken := ""
	for _, raw := range *response.Results {
		if nextPageToken == "" {
			nextPageToken = strings.TrimSpace(raw.NextPageToken)
		}
		item := raw.rednoteSearchResult
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Text = strings.TrimSpace(item.Text)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		item.AuthorName = strings.TrimSpace(item.AuthorName)
		item.POIName = strings.TrimSpace(item.POIName)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results       []rednoteSearchResult `json:"results"`
		NextPageToken string                `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: nextPageToken,
	})
	return string(encoded), err
}
