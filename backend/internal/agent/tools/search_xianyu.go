// 本文件实现 search_xianyu 工具：通过 EveryInfra 搜索闲鱼二手商品，返回标题、价格、城市、想要数、标签与卖家信息。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// searchXianyuTool 登记 search_xianyu：联网请求在事务外执行，回执单独提交。
var searchXianyuTool = Tool{
	Name:               "search_xianyu",
	StatusText:         "正在搜索闲鱼",
	Definition:         json.RawMessage(`{"type":"function","function":{"name":"search_xianyu","description":"Search Xianyu (Goofish) secondhand listings via EveryInfra. Returns item IDs, URLs, titles, prices, original prices, locations, want counts, shipping/auction flags, tags, publication times and seller names. Use Chinese product terms or model numbers for best matches (1-100 chars). Read specific listings with fetch_url for full seller description, condition, SKUs and credit info.","parameters":{"type":"object","additionalProperties":false,"properties":{"query":{"type":"string","minLength":1,"maxLength":100},"limit":{"type":"integer","minimum":1,"maximum":50,"default":20}},"required":["query"]}}}`),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchXianyu(ctx, json.RawMessage(arguments))
	},
}

// xianyuSearchResult 保留闲鱼商品列表的核心价格、成色标签与热度信息；可空数值与标记用指针区分未知与零/假。
type xianyuSearchResult struct {
	ItemID            string   `json:"item_id,omitempty"`
	URL               string   `json:"url,omitempty"`
	Title             string   `json:"title,omitempty"`
	Price             *float64 `json:"price,omitempty"`
	OriginalPrice     *float64 `json:"original_price,omitempty"`
	Currency          string   `json:"currency,omitempty"`
	City              string   `json:"city,omitempty"`
	WantCount         *int64   `json:"want_count,omitempty"`
	Tags              []string `json:"tags,omitempty"`
	FreeShipping      *bool    `json:"free_shipping,omitempty"`
	IsAuction         *bool    `json:"is_auction,omitempty"`
	HasVideo          *bool    `json:"has_video,omitempty"`
	PostedAt          string   `json:"posted_at,omitempty"`
	SellerName        string   `json:"seller_name,omitempty"`
	SellerCreditLabel string   `json:"seller_credit_label,omitempty"`
	ImageURL          string   `json:"image_url,omitempty"`
}

// searchXianyu 校验关键词长度与条数限制并调用 EveryInfra 的 xianyu/search。
func (c *webClient) searchXianyu(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query string `json:"query"`
		Limit *int   `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	if queryLen := len([]rune(input.Query)); queryLen == 0 || queryLen > 100 {
		return "", errors.New("search_xianyu query must be between 1 and 100 characters")
	}
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 50) {
		return "", errors.New("search_xianyu limit must be between 1 and 50")
	}

	params := map[string]any{"keyword": input.Query}
	if input.Limit != nil {
		params["limit"] = *input.Limit
	}

	var response struct {
		Results *[]xianyuSearchResult `json:"results"`
	}
	if err := c.postEveryInfra(ctx, "xianyu", "search", params, &response); err != nil {
		return "", err
	}
	if response.Results == nil {
		return "", errors.New("EveryInfra returned an invalid Xianyu search response")
	}

	results := make([]xianyuSearchResult, 0, len(*response.Results))
	for _, item := range *response.Results {
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.City = strings.TrimSpace(item.City)
		item.PostedAt = strings.TrimSpace(item.PostedAt)
		item.SellerName = strings.TrimSpace(item.SellerName)
		item.SellerCreditLabel = strings.TrimSpace(item.SellerCreditLabel)
		results = append(results, item)
	}
	encoded, err := json.Marshal(struct {
		Results []xianyuSearchResult `json:"results"`
	}{Results: results})
	return string(encoded), err
}
