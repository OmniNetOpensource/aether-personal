// 本文件实现 search_jd 工具：通过 EveryInfra 搜索京东商品，支持条数控制与游标顺序翻页，并返回价格、店铺、自营与评价信息。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchJDTool 登记 search_jd：联网请求在事务外执行，回执单独提交。
var searchJDTool = Tool{
	Name:       "search_jd",
	StatusText: "正在搜索京东",
	Definition: functionDefinition(
		"search_jd",
		"Search JD.com products via EveryInfra. Returns item IDs, URLs, titles, prices, shop names, JD self-operated flags, review counts, good rates and an optional next_page_token for sequential pagination. Defaults to 10 items per call (max 30). Read specific products with fetch_url for detailed specs, stock and variants.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"limit": {
					Type:    "integer",
					Minimum: 1,
					Maximum: 30,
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
		return client.searchJD(ctx, json.RawMessage(arguments))
	},
}

// jdSearchResult 保留京东商品的核心比价与店铺信息；可空数字与原始混合字段保持与上游契约一致。
type jdSearchResult struct {
	ItemID             string          `json:"item_id,omitempty"`
	URL                string          `json:"url,omitempty"`
	Title              string          `json:"title,omitempty"`
	ShortTitle         string          `json:"short_title,omitempty"`
	Price              *float64        `json:"price,omitempty"`
	Currency           string          `json:"currency,omitempty"`
	SoldCount          json.RawMessage `json:"sold_count,omitempty"`
	ReviewCount        *int64          `json:"review_count,omitempty"`
	ReviewCountDisplay string          `json:"review_count_display,omitempty"`
	GoodRate           json.RawMessage `json:"good_rate,omitempty"`
	ShopID             string          `json:"shop_id,omitempty"`
	ShopName           string          `json:"shop_name,omitempty"`
	IsJDSelf           *bool           `json:"is_jd_self,omitempty"`
	Promotion          json.RawMessage `json:"promotion,omitempty"`
	SellPoint          string          `json:"sell_point,omitempty"`
	ImageURL           string          `json:"image_url,omitempty"`
}

// searchJD 校验参数并调用 EveryInfra 的 jd/search；默认 limit 为 10 控成本，只通过 page_token 顺序翻页避免跳页 N 倍计费。
func (c *webClient) searchJD(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query     string `json:"query"`
		Limit     *int   `json:"limit"`
		PageToken string `json:"page_token"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_jd requires a non-empty query")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 30) {
		return "", errors.New("search_jd limit must be between 1 and 30")
	}

	limit := 10
	if input.Limit != nil {
		limit = *input.Limit
	}
	params := map[string]any{
		"keyword": input.Query,
		"limit":   limit,
	}
	if pageToken := strings.TrimSpace(input.PageToken); pageToken != "" {
		params["page_token"] = pageToken
	}

	var response struct {
		Results       *[]jdSearchResult `json:"results"`
		NextPageToken string            `json:"next_page_token"`
	}
	if err := c.postEveryInfra(ctx, "jd", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid JD search response")
	}

	results := make([]jdSearchResult, 0, len(*response.Results))
	for _, item := range *response.Results {
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.ShortTitle = strings.TrimSpace(item.ShortTitle)
		item.ShopName = strings.TrimSpace(item.ShopName)
		item.ReviewCountDisplay = strings.TrimSpace(item.ReviewCountDisplay)
		item.SellPoint = strings.TrimSpace(item.SellPoint)
		if string(item.SoldCount) == "null" {
			item.SoldCount = nil
		}
		if string(item.GoodRate) == "null" {
			item.GoodRate = nil
		}
		if string(item.Promotion) == "null" {
			item.Promotion = nil
		}
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results       []jdSearchResult `json:"results"`
		NextPageToken string           `json:"next_page_token,omitempty"`
	}{
		Results:       results,
		NextPageToken: strings.TrimSpace(response.NextPageToken),
	})
	return string(encoded), err
}
