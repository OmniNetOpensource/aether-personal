// 本文件实现飞猪旅行工具（机票、火车票、酒店、景点）：使用 Go 标准库按 FlyAI MCP 签名协议直连飞猪开放平台，不依赖外部 Node CLI。

package tools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
)

const (
	// flyAIMCPEndpoint 是飞猪 AI 开放平台的 Streamable HTTP MCP 入口。
	flyAIMCPEndpoint = "https://flyai.open.fliggy.com/mcp"
	// flyAIMCPPath 参与 HMAC 签名拼串，必须与请求 URL 路径保持一致。
	flyAIMCPPath = "/mcp"
	// flyAISignSecret 是官方 @fly-ai/flyai-cli 公开内置的请求体 HMAC 签名密钥。
	flyAISignSecret = "XSbdYnucPARDc9knhD8+X6hxdD1Nh6ZGI6Hadg25kBw="
	// flyAISignVersion 与 flyAITTID 对应官方 CLI 协议头。
	flyAISignVersion = "7"
	flyAITTID        = "ai2c(sk.clawhub)"
	// flyAIRequestTimeout 限制单次飞猪实时库存检索超时时间。
	flyAIRequestTimeout = 30 * time.Second
)

// fliggySortTypes 将直观排序枚举映射到飞猪机票与火车票接口的数字 sortType。
var fliggySortTypes = map[string]int{
	"price_desc":   1,
	"recommended":  2,
	"price_asc":    3,
	"duration_asc": 4,
	"dep_earliest": 6,
	"dep_latest":   7,
	"direct_first": 8,
}

// fliggyFlightCabins 将舱位枚举映射到飞猪接口要求的中文名称。
var fliggyFlightCabins = map[string]string{
	"economy":         "经济舱",
	"premium_economy": "超级经济舱",
	"business":        "公务舱",
	"first":           "头等舱",
}

// fliggyTrainTypes 将车型枚举映射到飞猪接口要求的中文名称。
var fliggyTrainTypes = map[string]string{
	"high_speed": "高铁",
	"emu":        "动车",
	"regular":    "火车",
}

// fliggyTrainSeats 将席别枚举映射到飞猪接口要求的中文名称。
var fliggyTrainSeats = map[string]string{
	"second":    "二等座",
	"first":     "一等座",
	"business":  "商务座",
	"hard_seat": "硬座",
}

// fliggyHotelTypes 与 fliggyBedTypes 将酒店类型与床型枚举映射到飞猪接口要求的中文名称。
var (
	fliggyHotelTypes = map[string]string{
		"hotel":    "酒店",
		"homestay": "民宿",
		"inn":      "客栈",
	}
	fliggyBedTypes = map[string]string{
		"king":  "大床房",
		"twin":  "双床房",
		"multi": "多床房",
	}
)

// searchFliggyFlightsTool 登记 search_fliggy_flights：查询国内与国际实时机票。
var searchFliggyFlightsTool = Tool{
	Name:       "search_fliggy_flights",
	StatusText: "正在查询飞猪机票",
	Definition: functionDefinition(
		"search_fliggy_flights",
		"Search real-time domestic and international flights via Fliggy. Returns airlines, flight numbers, airports/terminals, departure and arrival times, durations, cabin classes, remaining seats, CNY prices and booking links.",
		toolParams{
			Properties: map[string]toolParam{
				"origin": {
					Type:        "string",
					MinLength:   1,
					Description: "Departure city, airport name, or IATA code (e.g. '上海', 'PVG').",
				},
				"destination": {
					Type:        "string",
					MinLength:   1,
					Description: "Arrival city, airport name, or IATA code (e.g. '北京', '东京').",
				},
				"departure_date": {
					Type:        "string",
					MinLength:   10,
					Description: "Departure date in YYYY-MM-DD format.",
				},
				"return_date": {
					Type:        "string",
					Description: "Optional return date in YYYY-MM-DD format for round trips.",
				},
				"direct_only": {
					Type:        "boolean",
					Description: "When true, return nonstop flights only.",
				},
				"cabin": {
					Type:        "string",
					Enum:        []string{"economy", "premium_economy", "business", "first"},
					Description: "Optional cabin class filter.",
				},
				"max_price": {
					Type:        "number",
					Minimum:     1,
					Description: "Maximum ticket price in CNY.",
				},
				"dep_hour_start": {
					Type:        "integer",
					Minimum:     0,
					Maximum:     23,
					Description: "Earliest departure hour (0-23).",
				},
				"dep_hour_end": {
					Type:        "integer",
					Minimum:     0,
					Maximum:     23,
					Description: "Latest departure hour (0-23).",
				},
				"sort": {
					Type:        "string",
					Enum:        []string{"recommended", "price_asc", "price_desc", "duration_asc", "dep_earliest", "dep_latest", "direct_first"},
					Description: "Sort order (default 'recommended').",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     20,
					Description: "Maximum itineraries to return (1-20, default 10).",
				},
			},
			Required: []string{"origin", "destination", "departure_date"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchFliggyFlights(ctx, json.RawMessage(arguments))
	},
}

// searchFliggyTrainsTool 登记 search_fliggy_trains：查询国内高铁与火车实时车次票价。
var searchFliggyTrainsTool = Tool{
	Name:       "search_fliggy_trains",
	StatusText: "正在查询飞猪火车票",
	Definition: functionDefinition(
		"search_fliggy_trains",
		"Search real-time domestic China train and high-speed rail tickets via Fliggy. Returns train numbers, stations, departure and arrival times, durations, seat classes, CNY prices and booking links.",
		toolParams{
			Properties: map[string]toolParam{
				"origin": {
					Type:        "string",
					MinLength:   1,
					Description: "Departure city or station name (e.g. '上海', '杭州东').",
				},
				"destination": {
					Type:        "string",
					MinLength:   1,
					Description: "Arrival city or station name (e.g. '北京').",
				},
				"departure_date": {
					Type:        "string",
					MinLength:   10,
					Description: "Departure date in YYYY-MM-DD format.",
				},
				"direct_only": {
					Type:        "boolean",
					Description: "When true, return direct trains only.",
				},
				"in_stock_only": {
					Type:        "boolean",
					Description: "When true, return trains with available tickets only.",
				},
				"train_type": {
					Type:        "string",
					Enum:        []string{"high_speed", "emu", "regular"},
					Description: "Optional train type filter: high_speed (高铁), emu (动车), or regular (普通火车).",
				},
				"seat_class": {
					Type:        "string",
					Enum:        []string{"second", "first", "business", "hard_seat"},
					Description: "Optional seat class filter.",
				},
				"max_price": {
					Type:        "number",
					Minimum:     1,
					Description: "Maximum ticket price in CNY.",
				},
				"dep_hour_start": {
					Type:        "integer",
					Minimum:     0,
					Maximum:     23,
					Description: "Earliest departure hour (0-23).",
				},
				"dep_hour_end": {
					Type:        "integer",
					Minimum:     0,
					Maximum:     23,
					Description: "Latest departure hour (0-23).",
				},
				"sort": {
					Type:        "string",
					Enum:        []string{"recommended", "price_asc", "price_desc", "duration_asc", "dep_earliest", "dep_latest", "direct_first"},
					Description: "Sort order (default 'recommended').",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     20,
					Description: "Maximum trains to return (1-20, default 10).",
				},
			},
			Required: []string{"origin", "destination", "departure_date"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchFliggyTrains(ctx, json.RawMessage(arguments))
	},
}

// searchFliggyHotelsTool 登记 search_fliggy_hotels：查询国内与海外酒店、民宿及客栈实时价格。
var searchFliggyHotelsTool = Tool{
	Name:       "search_fliggy_hotels",
	StatusText: "正在搜索飞猪酒店",
	Definition: functionDefinition(
		"search_fliggy_hotels",
		"Search hotels, homestays and inns via Fliggy with live CNY prices. Returns hotel names, prices, star ratings, scores, addresses, coordinates, nearby landmarks and detail links.",
		toolParams{
			Properties: map[string]toolParam{
				"destination": {
					Type:        "string",
					MinLength:   1,
					Description: "Destination city, district, or country (e.g. '杭州', '东京').",
				},
				"check_in_date": {
					Type:        "string",
					MinLength:   10,
					Description: "Check-in date in YYYY-MM-DD format.",
				},
				"check_out_date": {
					Type:        "string",
					MinLength:   10,
					Description: "Check-out date in YYYY-MM-DD format.",
				},
				"query": {
					Type:        "string",
					Description: "Optional keywords, brand, or business area (e.g. '黄龙国际', '亚朵').",
				},
				"landmark": {
					Type:        "string",
					Description: "Optional nearby landmark or attraction name (e.g. '西湖', '外滩').",
				},
				"hotel_type": {
					Type:        "string",
					Enum:        []string{"hotel", "homestay", "inn"},
					Description: "Optional property type filter.",
				},
				"stars": {
					Type:        "string",
					Description: "Optional comma-separated star ratings 1-5 (e.g. '4,5').",
				},
				"bed_type": {
					Type:        "string",
					Enum:        []string{"king", "twin", "multi"},
					Description: "Optional bed type filter.",
				},
				"max_price": {
					Type:        "integer",
					Minimum:     1,
					Description: "Maximum nightly price in CNY.",
				},
				"sort": {
					Type:        "string",
					Enum:        []string{"price_asc", "price_desc", "rate_desc", "distance_asc"},
					Description: "Optional sort order.",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     20,
					Description: "Maximum hotels to return (1-20, default 10).",
				},
			},
			Required: []string{"destination", "check_in_date", "check_out_date"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchFliggyHotels(ctx, json.RawMessage(arguments))
	},
}

// searchFliggyAttractionsTool 登记 search_fliggy_attractions：查询景区、主题乐园、博物馆与门票信息。
var searchFliggyAttractionsTool = Tool{
	Name:       "search_fliggy_attractions",
	StatusText: "正在搜索飞猪景点",
	Definition: functionDefinition(
		"search_fliggy_attractions",
		"Search tourist attractions, parks, museums and tickets via Fliggy. Returns attraction names, levels, ratings, addresses, ticket info and booking links.",
		toolParams{
			Properties: map[string]toolParam{
				"city": {
					Type:        "string",
					Description: "City name (e.g. '杭州', '上海').",
				},
				"keyword": {
					Type:        "string",
					Description: "Attraction keyword (e.g. '西湖', '迪士尼').",
				},
				"category": {
					Type:        "string",
					Description: "Optional category in Chinese (e.g. '自然风光', '人文古迹', '主题乐园', '博物馆', '温泉').",
				},
				"tag": {
					Type:        "string",
					Description: "Optional preference tag for ranking (e.g. '适合亲子', '经典必去', '冷门小众').",
				},
				"show_ticket": {
					Type:        "boolean",
					Description: "Whether to include ticket pricing info (default true).",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     20,
					Description: "Maximum attractions to return (1-20, default 10).",
				},
			},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchFliggyAttractions(ctx, json.RawMessage(arguments))
	},
}

// callFlyAI 按 FlyAI MCP 签名协议向飞猪开放平台发起一次 tools/call 请求，并解包返回业务 JSON 载荷。
func (c *webClient) callFlyAI(ctx context.Context, toolName string, arguments map[string]any, result any) error {
	credentials, err := c.services.Load(services.FlyAI)
	if err != nil {
		return err
	}
	requestContext, cancel := context.WithTimeout(ctx, flyAIRequestTimeout)
	defer cancel()

	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolName,
			"arguments": arguments,
		},
	})
	if err != nil {
		return err
	}

	auth := "Bearer " + credentials.APIKey
	timestampMs := strconv.FormatInt(time.Now().UnixMilli(), 10)
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	nonce := hex.EncodeToString(nonceBytes)

	bodyHash := sha256Hex(body)
	authHash := sha256Hex([]byte(auth))
	signMessage := strings.Join([]string{http.MethodPost, flyAIMCPPath, timestampMs, nonce, bodyHash, authHash}, "\n")
	mac := hmac.New(sha256.New, []byte(flyAISignSecret))
	mac.Write([]byte(signMessage))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, flyAIMCPEndpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Authorization", auth)
	request.Header.Set("x-ttid", flyAITTID)
	request.Header.Set("User-Agent", "flyai-cli/1.0.6 (Go; aether-personal)")
	request.Header.Set("x-flyai-sign-ver", flyAISignVersion)
	request.Header.Set("x-flyai-sign-alg", "hmac-sha256")
	request.Header.Set("x-flyai-ts", timestampMs)
	request.Header.Set("x-flyai-nonce", nonce)
	request.Header.Set("x-flyai-sign", signature)

	response, err := c.noRedirectClient().Do(request)
	if err != nil {
		return fmt.Errorf("flyai request failed: %w", err)
	}
	defer response.Body.Close()

	data, err := io.ReadAll(io.LimitReader(response.Body, maxWebResponseBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxWebResponseBytes {
		return errors.New("flyai response exceeds 8 MiB")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("flyai.open.fliggy.com HTTP %d: %s", response.StatusCode, boundedWebError(string(data)))
	}

	rawResult, err := extractFlyAIMCPResult(response.Header.Get("Content-Type"), data)
	if err != nil {
		return err
	}

	var toolResult struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(rawResult, &toolResult); err != nil {
		return fmt.Errorf("flyai returned invalid MCP result: %w", err)
	}
	payloadText := ""
	for _, item := range toolResult.Content {
		if item.Text != "" {
			payloadText = item.Text
			break
		}
	}
	if toolResult.IsError {
		return fmt.Errorf("flyai %s error: %s", toolName, boundedWebError(payloadText))
	}
	if payloadText == "" {
		return fmt.Errorf("flyai %s returned empty content", toolName)
	}

	var business struct {
		Status  any             `json:"status"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(payloadText), &business); err != nil {
		return fmt.Errorf("flyai %s returned invalid payload JSON: %w", toolName, err)
	}
	if len(business.Data) == 0 || string(bytes.TrimSpace(business.Data)) == "null" {
		if business.Message != "" {
			return fmt.Errorf("flyai %s error: %s", toolName, boundedWebError(business.Message))
		}
		return nil
	}
	if err := json.Unmarshal(business.Data, result); err != nil {
		return fmt.Errorf("flyai %s decode failed: %w", toolName, err)
	}
	return nil
}

// extractFlyAIMCPResult 从普通 JSON 或 SSE 事件流响应中提取 JSON-RPC result 载荷。
func extractFlyAIMCPResult(contentType string, data []byte) (json.RawMessage, error) {
	type rpcEnvelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 0, 64*1024), maxWebResponseBytes)
		var lastResult json.RawMessage
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			chunk := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if chunk == "" || chunk == "[DONE]" {
				continue
			}
			var env rpcEnvelope
			if err := json.Unmarshal([]byte(chunk), &env); err != nil {
				continue
			}
			if env.Error != nil {
				return nil, fmt.Errorf("flyai MCP error %d: %s", env.Error.Code, boundedWebError(env.Error.Message))
			}
			if len(env.Result) > 0 {
				lastResult = env.Result
			}
		}
		if len(lastResult) == 0 {
			return nil, errors.New("flyai SSE stream contained no result")
		}
		return lastResult, nil
	}

	var env rpcEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("flyai returned invalid JSON-RPC: %w", err)
	}
	if env.Error != nil {
		return nil, fmt.Errorf("flyai MCP error %d: %s", env.Error.Code, boundedWebError(env.Error.Message))
	}
	if len(env.Result) == 0 {
		return nil, errors.New("flyai JSON-RPC response missing result")
	}
	return env.Result, nil
}

// sha256Hex 返回输入字节序列的小写十六进制 SHA-256 摘要，用于 FlyAI 请求签名。
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fliggyTransportResponse 对应飞猪 search_flight 与 search_domestic_train 共用的行程返回结构。
type fliggyTransportResponse struct {
	ItemList []struct {
		Price         string `json:"price"`
		TicketPrice   string `json:"ticketPrice"`
		TotalDuration string `json:"totalDuration"`
		JumpURL       string `json:"jumpUrl"`
		Journeys      []struct {
			JourneyType string `json:"journeyType"`
			Segments    []struct {
				MarketingTransportName string `json:"marketingTransportName"`
				MarketingTransportNo   string `json:"marketingTransportNo"`
				DepStationName         string `json:"depStationName"`
				DepTerm                string `json:"depTerm"`
				DepDateTime            string `json:"depDateTime"`
				ArrStationName         string `json:"arrStationName"`
				ArrTerm                string `json:"arrTerm"`
				ArrDateTime            string `json:"arrDateTime"`
				Duration               string `json:"duration"`
				SeatClassName          string `json:"seatClassName"`
				Quantity               string `json:"quantity"`
			} `json:"segments"`
		} `json:"journeys"`
	} `json:"itemList"`
}

// formatFliggyItineraries 将飞猪机票或火车票原始结果裁剪为紧凑的行程数组 JSON。
func formatFliggyItineraries(response fliggyTransportResponse, limit int) (string, error) {
	type segmentOut struct {
		Carrier   string `json:"carrier,omitempty"`
		Number    string `json:"number,omitempty"`
		From      string `json:"from,omitempty"`
		Departure string `json:"departure,omitempty"`
		To        string `json:"to,omitempty"`
		Arrival   string `json:"arrival,omitempty"`
		DurationM int    `json:"duration_min,omitempty"`
		SeatClass string `json:"seat_class,omitempty"`
		Remaining string `json:"remaining,omitempty"`
	}
	type itineraryOut struct {
		PriceCNY       string       `json:"price_cny,omitempty"`
		TotalDurationM int          `json:"total_duration_min,omitempty"`
		JourneyType    string       `json:"journey_type,omitempty"`
		Segments       []segmentOut `json:"segments"`
		BookingURL     string       `json:"booking_url,omitempty"`
	}

	items := response.ItemList
	if len(items) > limit {
		items = items[:limit]
	}
	results := make([]itineraryOut, 0, len(items))
	for _, item := range items {
		price := strings.TrimSpace(item.TicketPrice)
		if price == "" {
			price = strings.TrimSpace(item.Price)
		}
		totalMin, _ := strconv.Atoi(strings.TrimSpace(item.TotalDuration))
		journeyType := ""
		segments := make([]segmentOut, 0, 2)
		for _, journey := range item.Journeys {
			if journeyType == "" {
				journeyType = strings.TrimSpace(journey.JourneyType)
			}
			for _, seg := range journey.Segments {
				from := strings.TrimSpace(seg.DepStationName)
				if term := strings.TrimSpace(seg.DepTerm); term != "" {
					from += " " + term
				}
				to := strings.TrimSpace(seg.ArrStationName)
				if term := strings.TrimSpace(seg.ArrTerm); term != "" {
					to += " " + term
				}
				durMin, _ := strconv.Atoi(strings.TrimSpace(seg.Duration))
				segments = append(segments, segmentOut{
					Carrier:   strings.TrimSpace(seg.MarketingTransportName),
					Number:    strings.TrimSpace(seg.MarketingTransportNo),
					From:      from,
					Departure: strings.TrimSpace(seg.DepDateTime),
					To:        to,
					Arrival:   strings.TrimSpace(seg.ArrDateTime),
					DurationM: durMin,
					SeatClass: strings.TrimSpace(seg.SeatClassName),
					Remaining: strings.TrimSpace(seg.Quantity),
				})
			}
		}
		results = append(results, itineraryOut{
			PriceCNY:       price,
			TotalDurationM: totalMin,
			JourneyType:    journeyType,
			Segments:       segments,
			BookingURL:     strings.TrimSpace(item.JumpURL),
		})
	}
	encoded, err := json.Marshal(struct {
		Results []itineraryOut `json:"results"`
	}{Results: results})
	return string(encoded), err
}

// searchFliggyFlights 校验航班筛选参数并调用飞猪 search_flight 返回实时机票列表。
func (c *webClient) searchFliggyFlights(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Origin        string   `json:"origin"`
		Destination   string   `json:"destination"`
		DepartureDate string   `json:"departure_date"`
		ReturnDate    string   `json:"return_date"`
		DirectOnly    bool     `json:"direct_only"`
		Cabin         string   `json:"cabin"`
		MaxPrice      *float64 `json:"max_price"`
		DepHourStart  *int     `json:"dep_hour_start"`
		DepHourEnd    *int     `json:"dep_hour_end"`
		Sort          string   `json:"sort"`
		Limit         *int     `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Origin = strings.TrimSpace(input.Origin)
	input.Destination = strings.TrimSpace(input.Destination)
	input.DepartureDate = strings.TrimSpace(input.DepartureDate)
	input.ReturnDate = strings.TrimSpace(input.ReturnDate)
	input.Cabin = strings.TrimSpace(input.Cabin)
	input.Sort = strings.TrimSpace(input.Sort)

	if input.Origin == "" || input.Destination == "" {
		return "", errors.New("search_fliggy_flights requires origin and destination")
	}
	if !validISODate(input.DepartureDate) {
		return "", errors.New("search_fliggy_flights departure_date must be YYYY-MM-DD")
	}
	if input.ReturnDate != "" && !validISODate(input.ReturnDate) {
		return "", errors.New("search_fliggy_flights return_date must be YYYY-MM-DD")
	}
	limit := 10
	if input.Limit != nil {
		if *input.Limit < 1 || *input.Limit > 20 {
			return "", errors.New("search_fliggy_flights limit must be between 1 and 20")
		}
		limit = *input.Limit
	}

	params := map[string]any{
		"origin":      input.Origin,
		"destination": input.Destination,
		"depDate":     input.DepartureDate,
		"limit":       limit,
	}
	if input.ReturnDate != "" {
		params["backDate"] = input.ReturnDate
	}
	if input.DirectOnly {
		params["journeyType"] = 1
	}
	if input.Cabin != "" {
		cabin, ok := fliggyFlightCabins[input.Cabin]
		if !ok {
			return "", fmt.Errorf("search_fliggy_flights unsupported cabin %q", input.Cabin)
		}
		params["seatClassName"] = cabin
	}
	if input.MaxPrice != nil {
		if *input.MaxPrice <= 0 {
			return "", errors.New("search_fliggy_flights max_price must be positive")
		}
		params["maxPrice"] = *input.MaxPrice
	}
	if input.DepHourStart != nil {
		if *input.DepHourStart < 0 || *input.DepHourStart > 23 {
			return "", errors.New("search_fliggy_flights dep_hour_start must be between 0 and 23")
		}
		params["depHourStart"] = strconv.Itoa(*input.DepHourStart)
	}
	if input.DepHourEnd != nil {
		if *input.DepHourEnd < 0 || *input.DepHourEnd > 23 {
			return "", errors.New("search_fliggy_flights dep_hour_end must be between 0 and 23")
		}
		params["depHourEnd"] = strconv.Itoa(*input.DepHourEnd)
	}
	if input.Sort != "" {
		sortType, ok := fliggySortTypes[input.Sort]
		if !ok {
			return "", fmt.Errorf("search_fliggy_flights unsupported sort %q", input.Sort)
		}
		params["sortType"] = sortType
	}

	var response fliggyTransportResponse
	if err := c.callFlyAI(ctx, "search_flight", params, &response); err != nil {
		return "", err
	}
	return formatFliggyItineraries(response, limit)
}

// searchFliggyTrains 校验车次筛选参数并调用飞猪 search_domestic_train 返回国内火车票列表。
func (c *webClient) searchFliggyTrains(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Origin        string   `json:"origin"`
		Destination   string   `json:"destination"`
		DepartureDate string   `json:"departure_date"`
		DirectOnly    bool     `json:"direct_only"`
		InStockOnly   bool     `json:"in_stock_only"`
		TrainType     string   `json:"train_type"`
		SeatClass     string   `json:"seat_class"`
		MaxPrice      *float64 `json:"max_price"`
		DepHourStart  *int     `json:"dep_hour_start"`
		DepHourEnd    *int     `json:"dep_hour_end"`
		Sort          string   `json:"sort"`
		Limit         *int     `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Origin = strings.TrimSpace(input.Origin)
	input.Destination = strings.TrimSpace(input.Destination)
	input.DepartureDate = strings.TrimSpace(input.DepartureDate)
	input.TrainType = strings.TrimSpace(input.TrainType)
	input.SeatClass = strings.TrimSpace(input.SeatClass)
	input.Sort = strings.TrimSpace(input.Sort)

	if input.Origin == "" || input.Destination == "" {
		return "", errors.New("search_fliggy_trains requires origin and destination")
	}
	if !validISODate(input.DepartureDate) {
		return "", errors.New("search_fliggy_trains departure_date must be YYYY-MM-DD")
	}
	limit := 10
	if input.Limit != nil {
		if *input.Limit < 1 || *input.Limit > 20 {
			return "", errors.New("search_fliggy_trains limit must be between 1 and 20")
		}
		limit = *input.Limit
	}

	params := map[string]any{
		"origin":      input.Origin,
		"destination": input.Destination,
		"depDate":     input.DepartureDate,
		"limit":       limit,
	}
	if input.DirectOnly {
		params["journeyType"] = 1
	}
	if input.InStockOnly {
		params["limitHasStock"] = true
	}
	if input.TrainType != "" {
		trainType, ok := fliggyTrainTypes[input.TrainType]
		if !ok {
			return "", fmt.Errorf("search_fliggy_trains unsupported train_type %q", input.TrainType)
		}
		params["trafficModel"] = trainType
	}
	if input.SeatClass != "" {
		seatClass, ok := fliggyTrainSeats[input.SeatClass]
		if !ok {
			return "", fmt.Errorf("search_fliggy_trains unsupported seat_class %q", input.SeatClass)
		}
		params["seatClassName"] = seatClass
	}
	if input.MaxPrice != nil {
		if *input.MaxPrice <= 0 {
			return "", errors.New("search_fliggy_trains max_price must be positive")
		}
		params["maxPrice"] = *input.MaxPrice
	}
	if input.DepHourStart != nil {
		if *input.DepHourStart < 0 || *input.DepHourStart > 23 {
			return "", errors.New("search_fliggy_trains dep_hour_start must be between 0 and 23")
		}
		params["depHourStart"] = *input.DepHourStart
	}
	if input.DepHourEnd != nil {
		if *input.DepHourEnd < 0 || *input.DepHourEnd > 23 {
			return "", errors.New("search_fliggy_trains dep_hour_end must be between 0 and 23")
		}
		params["depHourEnd"] = *input.DepHourEnd
	}
	if input.Sort != "" {
		sortType, ok := fliggySortTypes[input.Sort]
		if !ok {
			return "", fmt.Errorf("search_fliggy_trains unsupported sort %q", input.Sort)
		}
		params["sortType"] = sortType
	}

	var response fliggyTransportResponse
	if err := c.callFlyAI(ctx, "search_domestic_train", params, &response); err != nil {
		return "", err
	}
	return formatFliggyItineraries(response, limit)
}

// searchFliggyHotels 校验住宿筛选参数并调用飞猪 search_hotels 返回实时酒店与民宿列表。
func (c *webClient) searchFliggyHotels(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Destination  string `json:"destination"`
		CheckInDate  string `json:"check_in_date"`
		CheckOutDate string `json:"check_out_date"`
		Query        string `json:"query"`
		Landmark     string `json:"landmark"`
		HotelType    string `json:"hotel_type"`
		Stars        string `json:"stars"`
		BedType      string `json:"bed_type"`
		MaxPrice     *int   `json:"max_price"`
		Sort         string `json:"sort"`
		Limit        *int   `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Destination = strings.TrimSpace(input.Destination)
	input.CheckInDate = strings.TrimSpace(input.CheckInDate)
	input.CheckOutDate = strings.TrimSpace(input.CheckOutDate)
	input.Query = strings.TrimSpace(input.Query)
	input.Landmark = strings.TrimSpace(input.Landmark)
	input.HotelType = strings.TrimSpace(input.HotelType)
	input.Stars = strings.TrimSpace(input.Stars)
	input.BedType = strings.TrimSpace(input.BedType)
	input.Sort = strings.TrimSpace(input.Sort)

	if input.Destination == "" {
		return "", errors.New("search_fliggy_hotels requires destination")
	}
	if !validISODate(input.CheckInDate) || !validISODate(input.CheckOutDate) {
		return "", errors.New("search_fliggy_hotels check_in_date and check_out_date must be YYYY-MM-DD")
	}
	if input.CheckOutDate <= input.CheckInDate {
		return "", errors.New("search_fliggy_hotels check_out_date must be after check_in_date")
	}
	limit := 10
	if input.Limit != nil {
		if *input.Limit < 1 || *input.Limit > 20 {
			return "", errors.New("search_fliggy_hotels limit must be between 1 and 20")
		}
		limit = *input.Limit
	}

	params := map[string]any{
		"destName":     input.Destination,
		"checkInDate":  input.CheckInDate,
		"checkOutDate": input.CheckOutDate,
		"limit":        limit,
	}
	if input.Query != "" {
		params["keyWords"] = input.Query
	}
	if input.Landmark != "" {
		params["poiName"] = input.Landmark
	}
	if input.HotelType != "" {
		hotelType, ok := fliggyHotelTypes[input.HotelType]
		if !ok {
			return "", fmt.Errorf("search_fliggy_hotels unsupported hotel_type %q", input.HotelType)
		}
		params["hotelTypes"] = hotelType
	}
	if input.Stars != "" {
		params["hotelStars"] = input.Stars
	}
	if input.BedType != "" {
		bedType, ok := fliggyBedTypes[input.BedType]
		if !ok {
			return "", fmt.Errorf("search_fliggy_hotels unsupported bed_type %q", input.BedType)
		}
		params["hotelBedTypes"] = bedType
	}
	if input.MaxPrice != nil {
		if *input.MaxPrice <= 0 {
			return "", errors.New("search_fliggy_hotels max_price must be positive")
		}
		params["maxPrice"] = *input.MaxPrice
	}
	if input.Sort != "" {
		switch input.Sort {
		case "price_asc", "price_desc", "rate_desc", "distance_asc":
			params["sort"] = input.Sort
		default:
			return "", fmt.Errorf("search_fliggy_hotels unsupported sort %q", input.Sort)
		}
	}

	var response struct {
		ItemList []struct {
			Name           string `json:"name"`
			BrandName      string `json:"brandName"`
			Price          string `json:"price"`
			Star           string `json:"star"`
			Rate           string `json:"rate"`
			Address        string `json:"address"`
			Latitude       string `json:"latitude"`
			Longitude      string `json:"longitude"`
			InterestsPOI   string `json:"interestsPoi"`
			DecorationTime string `json:"decorationTime"`
			DetailURL      string `json:"detailUrl"`
		} `json:"itemList"`
	}
	if err := c.callFlyAI(ctx, "search_hotels", params, &response); err != nil {
		return "", err
	}

	type hotelOut struct {
		Name           string `json:"name"`
		Brand          string `json:"brand,omitempty"`
		Price          string `json:"price,omitempty"`
		Star           string `json:"star,omitempty"`
		Rating         string `json:"rating,omitempty"`
		Address        string `json:"address,omitempty"`
		Location       string `json:"location,omitempty"`
		Landmark       string `json:"landmark,omitempty"`
		DecorationTime string `json:"decoration_time,omitempty"`
		DetailURL      string `json:"detail_url,omitempty"`
	}
	items := response.ItemList
	if len(items) > limit {
		items = items[:limit]
	}
	results := make([]hotelOut, 0, len(items))
	for _, item := range items {
		location := ""
		if item.Longitude != "" && item.Latitude != "" {
			location = strings.TrimSpace(item.Longitude) + "," + strings.TrimSpace(item.Latitude)
		}
		results = append(results, hotelOut{
			Name:           strings.TrimSpace(item.Name),
			Brand:          strings.TrimSpace(item.BrandName),
			Price:          strings.TrimSpace(item.Price),
			Star:           strings.TrimSpace(item.Star),
			Rating:         strings.TrimSpace(item.Rate),
			Address:        strings.TrimSpace(item.Address),
			Location:       location,
			Landmark:       strings.TrimSpace(item.InterestsPOI),
			DecorationTime: strings.TrimSpace(item.DecorationTime),
			DetailURL:      strings.TrimSpace(item.DetailURL),
		})
	}
	encoded, err := json.Marshal(struct {
		Results []hotelOut `json:"results"`
	}{Results: results})
	return string(encoded), err
}

// searchFliggyAttractions 校验景点查询参数并调用飞猪 search_poi 返回景区与门票信息。
func (c *webClient) searchFliggyAttractions(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		City       string `json:"city"`
		Keyword    string `json:"keyword"`
		Category   string `json:"category"`
		Tag        string `json:"tag"`
		ShowTicket *bool  `json:"show_ticket"`
		Limit      *int   `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.City = strings.TrimSpace(input.City)
	input.Keyword = strings.TrimSpace(input.Keyword)
	input.Category = strings.TrimSpace(input.Category)
	input.Tag = strings.TrimSpace(input.Tag)

	if input.City == "" && input.Keyword == "" {
		return "", errors.New("search_fliggy_attractions requires city or keyword")
	}
	limit := 10
	if input.Limit != nil {
		if *input.Limit < 1 || *input.Limit > 20 {
			return "", errors.New("search_fliggy_attractions limit must be between 1 and 20")
		}
		limit = *input.Limit
	}
	showTicket := true
	if input.ShowTicket != nil {
		showTicket = *input.ShowTicket
	}

	params := map[string]any{
		"showTicket": showTicket,
		"limit":      limit,
	}
	if input.City != "" {
		params["cityName"] = input.City
	}
	if input.Keyword != "" {
		params["keyword"] = input.Keyword
	}
	if input.Category != "" {
		params["category"] = input.Category
	}
	if input.Tag != "" {
		params["customTag"] = input.Tag
	}

	var response struct {
		ItemList []struct {
			Name          string `json:"name"`
			Category      string `json:"category"`
			Address       string `json:"address"`
			Latitude      string `json:"latitude"`
			Longitude     string `json:"longitude"`
			POILevel      string `json:"poiLevel"`
			FreePOIStatus string `json:"freePoiStatus"`
			ListRank      string `json:"listRank"`
			Description   string `json:"description"`
			JumpURL       string `json:"jumpUrl"`
			TicketInfo    *struct {
				TicketName string `json:"ticketName"`
				Price      string `json:"price"`
			} `json:"ticketInfo"`
		} `json:"itemList"`
	}
	if err := c.callFlyAI(ctx, "search_poi", params, &response); err != nil {
		return "", err
	}

	type attractionOut struct {
		Name        string `json:"name"`
		Category    string `json:"category,omitempty"`
		Level       string `json:"level,omitempty"`
		Address     string `json:"address,omitempty"`
		Location    string `json:"location,omitempty"`
		FreeStatus  string `json:"free_status,omitempty"`
		Rank        string `json:"rank,omitempty"`
		TicketName  string `json:"ticket_name,omitempty"`
		TicketPrice string `json:"ticket_price,omitempty"`
		Summary     string `json:"summary,omitempty"`
		BookingURL  string `json:"booking_url,omitempty"`
	}
	items := response.ItemList
	if len(items) > limit {
		items = items[:limit]
	}
	results := make([]attractionOut, 0, len(items))
	for _, item := range items {
		location := ""
		if item.Longitude != "" && item.Latitude != "" {
			location = strings.TrimSpace(item.Longitude) + "," + strings.TrimSpace(item.Latitude)
		}
		summary := strings.TrimSpace(item.Description)
		if runes := []rune(summary); len(runes) > 160 {
			summary = string(runes[:160]) + "..."
		}
		out := attractionOut{
			Name:       strings.TrimSpace(item.Name),
			Category:   strings.TrimSpace(item.Category),
			Level:      strings.TrimSpace(item.POILevel),
			Address:    strings.TrimSpace(item.Address),
			Location:   location,
			FreeStatus: strings.TrimSpace(item.FreePOIStatus),
			Rank:       strings.TrimSpace(item.ListRank),
			Summary:    summary,
			BookingURL: strings.TrimSpace(item.JumpURL),
		}
		if item.TicketInfo != nil {
			out.TicketName = strings.TrimSpace(item.TicketInfo.TicketName)
			out.TicketPrice = strings.TrimSpace(item.TicketInfo.Price)
		}
		results = append(results, out)
	}
	encoded, err := json.Marshal(struct {
		Results []attractionOut `json:"results"`
	}{Results: results})
	return string(encoded), err
}

// validISODate 校验 YYYY-MM-DD 格式的合法日历日期。
func validISODate(value string) bool {
	if len(value) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", value)
	return err == nil
}
