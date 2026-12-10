// 本文件实现 search_taobao 工具：通过 EveryInfra 搜索淘宝与天猫商品，支持排序、价格区间、仅看天猫筛选与纯关键词翻页。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchTaobaoTool 登记 search_taobao：联网请求在事务外执行，回执单独提交。
var searchTaobaoTool = Tool{
	Name:       "search_taobao",
	StatusText: "正在搜索淘宝",
	Definition: functionDefinition(
		"search_taobao",
		"Search Taobao and Tmall products via EveryInfra. Returns titles, URLs, prices (with price_basis indicating page/list/promotion), shop names, locations, sales text, ratings and shipping flags. Only plain keyword searches (default relevance sort, no min_price/max_price/tmall_only) support page > 1 (20 per page); filtered or popular/price_desc searches return up to 10-20 items on page 1 only. Read specific products with fetch_url for SKU prices, attributes and sample reviews.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:      "string",
					MinLength: 1,
				},
				"sort": {
					Type:    "string",
					Enum:    []string{"relevance", "popular", "price_desc"},
					Default: "relevance",
				},
				"min_price": {
					Type:    "number",
					Minimum: 0,
				},
				"max_price": {
					Type:    "number",
					Minimum: 0,
				},
				"tmall_only": {
					Type:    "boolean",
					Default: false,
				},
				"page": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     50,
					Default:     1,
					Description: "Page number (1-50), allowed only when no price/tmall_only filter is set and sort is relevance.",
				},
			},
			Required: []string{"query"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchTaobao(ctx, json.RawMessage(arguments))
	},
}

// taobaoSearchResult 保留淘宝商品的核心比价与店铺指标；价格与计数用指针避免把缺失值当零。
type taobaoSearchResult struct {
	ID            string   `json:"id,omitempty"`
	URL           string   `json:"url,omitempty"`
	Title         string   `json:"title,omitempty"`
	Price         *float64 `json:"price,omitempty"`
	OriginalPrice *float64 `json:"original_price,omitempty"`
	CouponPrice   *float64 `json:"coupon_price,omitempty"`
	Currency      string   `json:"currency,omitempty"`
	PriceBasis    string   `json:"price_basis,omitempty"`
	DiscountType  string   `json:"discount_type,omitempty"`
	SoldText      string   `json:"sold_text,omitempty"`
	SoldCount     *int64   `json:"sold_count,omitempty"`
	Rating        *float64 `json:"rating,omitempty"`
	ReviewCount   *int64   `json:"review_count,omitempty"`
	Location      string   `json:"location,omitempty"`
	ShopName      string   `json:"shop_name,omitempty"`
	IsTmall       *bool    `json:"is_tmall,omitempty"`
	FreeShipping  *bool    `json:"free_shipping,omitempty"`
	ImageURL      string   `json:"image_url,omitempty"`
}

// searchTaobao 校验排序、价格与翻页组合约束后调用 EveryInfra 的 taobao/search。
func (c *webClient) searchTaobao(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query     string   `json:"query"`
		Sort      string   `json:"sort"`
		MinPrice  *float64 `json:"min_price"`
		MaxPrice  *float64 `json:"max_price"`
		TmallOnly *bool    `json:"tmall_only"`
		Page      *int     `json:"page"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return "", errors.New("search_taobao requires a non-empty query")
	}
	switch input.Sort {
	case "", "relevance", "popular", "price_desc":
	default:
		return "", errors.New("search_taobao sort must be relevance, popular, or price_desc")
	}
	if input.MinPrice != nil && *input.MinPrice < 0 {
		return "", errors.New("search_taobao min_price must be non-negative")
	}
	if input.MaxPrice != nil && *input.MaxPrice < 0 {
		return "", errors.New("search_taobao max_price must be non-negative")
	}
	if input.MinPrice != nil && input.MaxPrice != nil && *input.MinPrice > *input.MaxPrice {
		return "", errors.New("search_taobao min_price cannot exceed max_price")
	}
	if input.Page != nil && (*input.Page < 1 || *input.Page > 50) {
		return "", errors.New("search_taobao page must be between 1 and 50")
	}
	hasFilter := (input.Sort != "" && input.Sort != "relevance") ||
		input.MinPrice != nil ||
		input.MaxPrice != nil ||
		(input.TmallOnly != nil && *input.TmallOnly)
	if input.Page != nil && *input.Page > 1 && hasFilter {
		return "", errors.New("search_taobao page > 1 is only supported for plain keyword searches without sort/price/tmall_only filters")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Sort != "" && input.Sort != "relevance" {
		params["sort"] = input.Sort
	}
	if input.MinPrice != nil {
		params["min_price"] = *input.MinPrice
	}
	if input.MaxPrice != nil {
		params["max_price"] = *input.MaxPrice
	}
	if input.TmallOnly != nil && *input.TmallOnly {
		params["tmall_only"] = true
	}
	if input.Page != nil && *input.Page > 1 {
		params["page"] = *input.Page
	}

	var response struct {
		Results *[]taobaoSearchResult `json:"results"`
	}
	if err := c.postEveryInfra(ctx, "taobao", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Taobao search response")
	}

	results := make([]taobaoSearchResult, 0, len(*response.Results))
	for _, item := range *response.Results {
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Location = strings.TrimSpace(item.Location)
		item.ShopName = strings.TrimSpace(item.ShopName)
		item.SoldText = strings.TrimSpace(item.SoldText)
		item.DiscountType = strings.TrimSpace(item.DiscountType)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results []taobaoSearchResult `json:"results"`
	}{Results: results})
	return string(encoded), err
}
