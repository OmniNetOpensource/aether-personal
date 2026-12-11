// 本文件实现高德地图工具 search_amap 与 plan_amap_route：调用高德开放平台 Web 服务 API 提供中国境内地点/周边搜索与多模式路线规划。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/services"
	"github.com/google/uuid"
)

const (
	// amapAPIBaseURL 是高德开放平台 Web 服务根地址。
	amapAPIBaseURL = "https://restapi.amap.com"
	// amapRequestTimeout 限制单次高德 HTTP 请求超时时间。
	amapRequestTimeout = 20 * time.Second
)

// amapCategoryCodes 将模型友好的英文品类枚举映射到高德标准 POI 分类编码。
var amapCategoryCodes = map[string]string{
	"food":     "050000",
	"cafe":     "050500",
	"hotel":    "100000",
	"shopping": "060000",
	"scenic":   "110000",
	"transit":  "150000",
	"medical":  "090000",
}

// searchAmapTool 登记 search_amap：联网请求在事务外执行，支持关键词搜索与坐标周边搜索。
var searchAmapTool = Tool{
	Name:       "search_amap",
	StatusText: "正在搜索高德地点",
	Definition: functionDefinition(
		"search_amap",
		"Search Chinese places and POIs via Amap (Gaode Maps), supporting keyword search and nearby search around coordinates. Returns Chinese names, categories, addresses, coordinates, distances, ratings, average cost per person, opening hours and phone numbers. Use this for domestic places, restaurants, shops, landmarks and transit stations in China.",
		toolParams{
			Properties: map[string]toolParam{
				"query": {
					Type:        "string",
					Description: "Keywords to search (e.g. '黄龙国际', '咖啡'). Required when location is omitted.",
				},
				"region": {
					Type:        "string",
					Description: "City or district name in China to scope keyword search (e.g. '杭州', '上海市静安区').",
				},
				"location": {
					Type:        "string",
					Description: "Center coordinates 'lng,lat' (e.g. '120.127984,30.275405') to switch to nearby search.",
				},
				"radius": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     50000,
					Description: "Search radius in meters for nearby search (1-50000, default 1000). Only used with location.",
				},
				"category": {
					Type:        "string",
					Enum:        []string{"food", "cafe", "hotel", "shopping", "scenic", "transit", "medical"},
					Description: "Optional POI category filter.",
				},
				"sort": {
					Type:        "string",
					Enum:        []string{"weight", "distance"},
					Description: "Sort order for nearby search: 'weight' (default, relevance) or 'distance'.",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     25,
					Description: "Maximum results to return (1-25, default 10).",
				},
			},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.searchAmap(ctx, json.RawMessage(arguments))
	},
}

// planAmapRouteTool 登记 plan_amap_route：按坐标规划中国境内驾车、公交地铁、步行或骑行路线。
var planAmapRouteTool = Tool{
	Name:       "plan_amap_route",
	StatusText: "正在规划高德路线",
	Definition: functionDefinition(
		"plan_amap_route",
		"Plan a route in China via Amap (Gaode Maps) for driving, public transit (subway/bus), walking, or bicycling. Pass coordinates ('lng,lat' from search_amap) for origin and destination. Returns distance, duration, estimated taxi fare (driving), or step-by-step transit lines and transfers (transit).",
		toolParams{
			Properties: map[string]toolParam{
				"origin": {
					Type:        "string",
					MinLength:   3,
					Description: "Origin coordinates 'lng,lat' (from search_amap).",
				},
				"destination": {
					Type:        "string",
					MinLength:   3,
					Description: "Destination coordinates 'lng,lat' (from search_amap).",
				},
				"mode": {
					Type:        "string",
					Enum:        []string{"driving", "transit", "walking", "bicycling"},
					Description: "Travel mode.",
				},
				"origin_city": {
					Type:        "string",
					Description: "Origin city code (e.g. '0571') for transit mode; auto-resolved via reverse geocoding when omitted.",
				},
				"destination_city": {
					Type:        "string",
					Description: "Destination city code (e.g. '0571') for transit mode; auto-resolved via reverse geocoding when omitted.",
				},
				"limit": {
					Type:        "integer",
					Minimum:     1,
					Maximum:     5,
					Description: "Maximum route options to return (1-5, default 3).",
				},
			},
			Required: []string{"origin", "destination", "mode"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, _ uuid.UUID, arguments string) (string, error) {
		client := newWebClient(deps)
		return client.planAmapRoute(ctx, json.RawMessage(arguments))
	},
}

// amapString 兼容高德部分空字段返回 [] 而非 "" 的实际响应形态，只保留字符串值。
type amapString string

// UnmarshalJSON 在高德字段为 JSON 字符串时解码其内容，为 null 或空数组等非字符串时视为空串。
func (s *amapString) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*s = amapString(strings.TrimSpace(value))
		return nil
	}
	*s = ""
	return nil
}

// getAmap 向高德 Web 服务发起一次 GET 请求：注入部署凭证、限制响应大小并校验业务 status 字段。
func (c *webClient) getAmap(ctx context.Context, path string, params url.Values, result any) error {
	credentials, err := c.services.Load(services.Amap)
	if err != nil {
		return err
	}
	requestContext, cancel := context.WithTimeout(ctx, amapRequestTimeout)
	defer cancel()

	query := url.Values{}
	for key, values := range params {
		query[key] = values
	}
	query.Set("key", credentials.APIKey)

	endpoint := amapAPIBaseURL + path + "?" + query.Encode()
	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	response, err := c.noRedirectClient().Do(request)
	if err != nil {
		return fmt.Errorf("amap request failed: %w", err)
	}
	defer response.Body.Close()

	data, err := io.ReadAll(io.LimitReader(response.Body, maxWebResponseBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxWebResponseBytes {
		return errors.New("amap response exceeds 8 MiB")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("restapi.amap.com HTTP %d: %s", response.StatusCode, boundedWebError(string(data)))
	}

	var envelope struct {
		Status   amapString `json:"status"`
		Info     amapString `json:"info"`
		Infocode amapString `json:"infocode"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("restapi.amap.com returned invalid JSON: %w", err)
	}
	if envelope.Status != "1" {
		return fmt.Errorf("restapi.amap.com error (%s): %s", envelope.Infocode, boundedWebError(string(envelope.Info)))
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("restapi.amap.com decode failed: %w", err)
	}
	return nil
}

// amapPlace 是 search_amap 裁剪后返回给模型的单条地点信息。
type amapPlace struct {
	Name         string `json:"name"`
	Type         string `json:"type,omitempty"`
	District     string `json:"district,omitempty"`
	Address      string `json:"address,omitempty"`
	Location     string `json:"location,omitempty"`
	CityCode     string `json:"city_code,omitempty"`
	DistanceM    int    `json:"distance_m,omitempty"`
	Rating       string `json:"rating,omitempty"`
	AvgCost      string `json:"avg_cost,omitempty"`
	OpeningHours string `json:"opening_hours,omitempty"`
	Phone        string `json:"phone,omitempty"`
	Tags         string `json:"tags,omitempty"`
}

// searchAmap 校验参数并按是否提供中心点坐标分发到高德 POI 2.0 关键词或周边搜索接口。
func (c *webClient) searchAmap(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Query    string `json:"query"`
		Region   string `json:"region"`
		Location string `json:"location"`
		Radius   *int   `json:"radius"`
		Category string `json:"category"`
		Sort     string `json:"sort"`
		Limit    *int   `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Query = strings.TrimSpace(input.Query)
	input.Region = strings.TrimSpace(input.Region)
	input.Location = strings.TrimSpace(input.Location)
	input.Category = strings.TrimSpace(input.Category)
	input.Sort = strings.TrimSpace(input.Sort)

	if input.Query == "" && input.Location == "" {
		return "", errors.New("search_amap requires query or location")
	}
	limit := 10
	if input.Limit != nil {
		if *input.Limit < 1 || *input.Limit > 25 {
			return "", errors.New("search_amap limit must be between 1 and 25")
		}
		limit = *input.Limit
	}

	params := url.Values{
		"page_size":   {strconv.Itoa(limit)},
		"show_fields": {"business"},
	}
	if input.Category != "" {
		code, ok := amapCategoryCodes[input.Category]
		if !ok {
			return "", fmt.Errorf("search_amap unsupported category %q", input.Category)
		}
		params.Set("types", code)
	}

	endpoint := "/v5/place/text"
	if input.Location != "" {
		if !validAmapCoordinate(input.Location) {
			return "", errors.New("search_amap location must be 'lng,lat'")
		}
		endpoint = "/v5/place/around"
		params.Set("location", input.Location)
		radius := 1000
		if input.Radius != nil {
			if *input.Radius < 1 || *input.Radius > 50000 {
				return "", errors.New("search_amap radius must be between 1 and 50000")
			}
			radius = *input.Radius
		}
		params.Set("radius", strconv.Itoa(radius))
		if input.Query != "" {
			params.Set("keywords", input.Query)
		}
		if input.Sort != "" {
			if input.Sort != "weight" && input.Sort != "distance" {
				return "", errors.New("search_amap sort must be weight or distance")
			}
			params.Set("sortrule", input.Sort)
		}
	} else {
		params.Set("keywords", input.Query)
		if input.Region != "" {
			params.Set("region", input.Region)
			params.Set("city_limit", "true")
		}
	}

	var response struct {
		POIs []struct {
			Name     amapString `json:"name"`
			Type     amapString `json:"type"`
			AdName   amapString `json:"adname"`
			CityName amapString `json:"cityname"`
			CityCode amapString `json:"citycode"`
			Address  amapString `json:"address"`
			Location amapString `json:"location"`
			Distance amapString `json:"distance"`
			Business struct {
				Rating        amapString `json:"rating"`
				Cost          amapString `json:"cost"`
				OpentimeToday amapString `json:"opentime_today"`
				OpentimeWeek  amapString `json:"opentime_week"`
				Tel           amapString `json:"tel"`
				KeyTag        amapString `json:"keytag"`
				Tag           amapString `json:"tag"`
			} `json:"business"`
		} `json:"pois"`
	}
	if err := c.getAmap(ctx, endpoint, params, &response); err != nil {
		return "", err
	}

	results := make([]amapPlace, 0, len(response.POIs))
	for _, poi := range response.POIs {
		openingHours := string(poi.Business.OpentimeToday)
		if openingHours == "" {
			openingHours = string(poi.Business.OpentimeWeek)
		}
		tags := string(poi.Business.KeyTag)
		if tags == "" {
			tags = string(poi.Business.Tag)
		}
		district := strings.TrimSpace(string(poi.CityName) + string(poi.AdName))
		distanceM, _ := strconv.Atoi(string(poi.Distance))
		results = append(results, amapPlace{
			Name:         string(poi.Name),
			Type:         string(poi.Type),
			District:     district,
			Address:      string(poi.Address),
			Location:     string(poi.Location),
			CityCode:     string(poi.CityCode),
			DistanceM:    distanceM,
			Rating:       string(poi.Business.Rating),
			AvgCost:      string(poi.Business.Cost),
			OpeningHours: openingHours,
			Phone:        string(poi.Business.Tel),
			Tags:         tags,
		})
	}
	encoded, err := json.Marshal(struct {
		Results []amapPlace `json:"results"`
	}{Results: results})
	return string(encoded), err
}

// planAmapRoute 校验起终点坐标与出行方式，调用高德 V5 路径规划并返回裁剪后的方案摘要。
func (c *webClient) planAmapRoute(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Origin          string `json:"origin"`
		Destination     string `json:"destination"`
		Mode            string `json:"mode"`
		OriginCity      string `json:"origin_city"`
		DestinationCity string `json:"destination_city"`
		Limit           *int   `json:"limit"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "", err
	}
	input.Origin = strings.TrimSpace(input.Origin)
	input.Destination = strings.TrimSpace(input.Destination)
	input.Mode = strings.TrimSpace(input.Mode)
	input.OriginCity = strings.TrimSpace(input.OriginCity)
	input.DestinationCity = strings.TrimSpace(input.DestinationCity)

	if !validAmapCoordinate(input.Origin) || !validAmapCoordinate(input.Destination) {
		return "", errors.New("plan_amap_route requires valid 'lng,lat' coordinates for origin and destination")
	}
	limit := 3
	if input.Limit != nil {
		if *input.Limit < 1 || *input.Limit > 5 {
			return "", errors.New("plan_amap_route limit must be between 1 and 5")
		}
		limit = *input.Limit
	}

	switch input.Mode {
	case "driving", "walking", "bicycling":
		return c.planAmapStandardRoute(ctx, input.Mode, input.Origin, input.Destination, limit)
	case "transit":
		return c.planAmapTransitRoute(ctx, input.Origin, input.Destination, input.OriginCity, input.DestinationCity, limit)
	default:
		return "", errors.New("plan_amap_route mode must be driving, transit, walking, or bicycling")
	}
}

// planAmapStandardRoute 处理高德驾车、步行与骑行规划，返回距离、耗时、费用与前 12 条导航指引。
func (c *webClient) planAmapStandardRoute(ctx context.Context, mode, origin, destination string, limit int) (string, error) {
	params := url.Values{
		"origin":      {origin},
		"destination": {destination},
		"show_fields": {"cost"},
	}
	var response struct {
		Route struct {
			TaxiCost amapString `json:"taxi_cost"`
			Paths    []struct {
				Distance amapString `json:"distance"`
				Duration amapString `json:"duration"`
				Cost     struct {
					Duration      amapString `json:"duration"`
					Tolls         amapString `json:"tolls"`
					TrafficLights amapString `json:"traffic_lights"`
				} `json:"cost"`
				Steps []struct {
					Instruction amapString `json:"instruction"`
				} `json:"steps"`
			} `json:"paths"`
		} `json:"route"`
	}
	if err := c.getAmap(ctx, "/v5/direction/"+mode, params, &response); err != nil {
		return "", err
	}

	type routeOption struct {
		DistanceM     int      `json:"distance_m"`
		DurationMin   int      `json:"duration_min"`
		TollsCNY      string   `json:"tolls_cny,omitempty"`
		TrafficLights int      `json:"traffic_lights,omitempty"`
		Steps         []string `json:"steps,omitempty"`
	}
	paths := response.Route.Paths
	if len(paths) > limit {
		paths = paths[:limit]
	}
	options := make([]routeOption, 0, len(paths))
	for _, path := range paths {
		distanceM, _ := strconv.Atoi(string(path.Distance))
		durationStr := string(path.Cost.Duration)
		if durationStr == "" {
			durationStr = string(path.Duration)
		}
		durationSec, _ := strconv.Atoi(durationStr)
		lights, _ := strconv.Atoi(string(path.Cost.TrafficLights))

		stepLimit := len(path.Steps)
		if stepLimit > 12 {
			stepLimit = 12
		}
		steps := make([]string, 0, stepLimit)
		for _, step := range path.Steps[:stepLimit] {
			if text := string(step.Instruction); text != "" {
				steps = append(steps, text)
			}
		}
		options = append(options, routeOption{
			DistanceM:     distanceM,
			DurationMin:   secondsToMinutes(durationSec),
			TollsCNY:      string(path.Cost.Tolls),
			TrafficLights: lights,
			Steps:         steps,
		})
	}
	encoded, err := json.Marshal(struct {
		Mode        string        `json:"mode"`
		TaxiCostCNY string        `json:"taxi_cost_cny,omitempty"`
		Routes      []routeOption `json:"routes"`
	}{
		Mode:        mode,
		TaxiCostCNY: string(response.Route.TaxiCost),
		Routes:      options,
	})
	return string(encoded), err
}

// planAmapTransitRoute 处理高德公交地铁综合规划，缺少城市区号时自动通过逆地理编码补全。
func (c *webClient) planAmapTransitRoute(ctx context.Context, origin, destination, originCity, destinationCity string, limit int) (string, error) {
	var err error
	if originCity == "" {
		originCity, err = c.lookupAmapCityCode(ctx, origin)
		if err != nil {
			return "", fmt.Errorf("resolve origin city code: %w", err)
		}
	}
	if destinationCity == "" {
		destinationCity, err = c.lookupAmapCityCode(ctx, destination)
		if err != nil {
			return "", fmt.Errorf("resolve destination city code: %w", err)
		}
	}

	params := url.Values{
		"origin":      {origin},
		"destination": {destination},
		"city1":       {originCity},
		"city2":       {destinationCity},
		"show_fields": {"cost"},
	}
	var response struct {
		Route struct {
			Transits []struct {
				Distance        amapString `json:"distance"`
				WalkingDistance amapString `json:"walking_distance"`
				Cost            struct {
					Duration   amapString `json:"duration"`
					TransitFee amapString `json:"transit_fee"`
				} `json:"cost"`
				Segments []struct {
					Walking struct {
						Distance amapString `json:"distance"`
					} `json:"walking"`
					Bus struct {
						Buslines []struct {
							Name          amapString `json:"name"`
							Type          amapString `json:"type"`
							ViaNum        amapString `json:"via_num"`
							DepartureStop struct {
								Name     amapString `json:"name"`
								Entrance struct {
									Name amapString `json:"name"`
								} `json:"entrance"`
							} `json:"departure_stop"`
							ArrivalStop struct {
								Name amapString `json:"name"`
								Exit struct {
									Name amapString `json:"name"`
								} `json:"exit"`
							} `json:"arrival_stop"`
						} `json:"buslines"`
					} `json:"bus"`
				} `json:"segments"`
			} `json:"transits"`
		} `json:"route"`
	}
	if err := c.getAmap(ctx, "/v5/direction/transit/integrated", params, &response); err != nil {
		return "", err
	}

	type transitSegment struct {
		Kind      string `json:"kind"`
		Line      string `json:"line,omitempty"`
		From      string `json:"from,omitempty"`
		To        string `json:"to,omitempty"`
		Stops     int    `json:"stops,omitempty"`
		DistanceM int    `json:"distance_m,omitempty"`
	}
	type transitOption struct {
		DistanceM     int              `json:"distance_m"`
		DurationMin   int              `json:"duration_min"`
		WalkingM      int              `json:"walking_m"`
		TransitFeeCNY string           `json:"transit_fee_cny,omitempty"`
		Segments      []transitSegment `json:"segments"`
	}

	transits := response.Route.Transits
	if len(transits) > limit {
		transits = transits[:limit]
	}
	options := make([]transitOption, 0, len(transits))
	for _, transit := range transits {
		distanceM, _ := strconv.Atoi(string(transit.Distance))
		walkingM, _ := strconv.Atoi(string(transit.WalkingDistance))
		durationSec, _ := strconv.Atoi(string(transit.Cost.Duration))

		segments := make([]transitSegment, 0, len(transit.Segments)*2)
		for _, segment := range transit.Segments {
			if walkM, _ := strconv.Atoi(string(segment.Walking.Distance)); walkM > 0 {
				segments = append(segments, transitSegment{Kind: "walk", DistanceM: walkM})
			}
			if len(segment.Bus.Buslines) > 0 {
				line := segment.Bus.Buslines[0]
				from := string(line.DepartureStop.Name)
				if entrance := string(line.DepartureStop.Entrance.Name); entrance != "" {
					from += "(" + entrance + ")"
				}
				to := string(line.ArrivalStop.Name)
				if exit := string(line.ArrivalStop.Exit.Name); exit != "" {
					to += "(" + exit + ")"
				}
				viaNum, _ := strconv.Atoi(string(line.ViaNum))
				segments = append(segments, transitSegment{
					Kind:  string(line.Type),
					Line:  string(line.Name),
					From:  from,
					To:    to,
					Stops: viaNum + 1,
				})
			}
		}
		options = append(options, transitOption{
			DistanceM:     distanceM,
			DurationMin:   secondsToMinutes(durationSec),
			WalkingM:      walkingM,
			TransitFeeCNY: string(transit.Cost.TransitFee),
			Segments:      segments,
		})
	}
	encoded, err := json.Marshal(struct {
		Mode   string          `json:"mode"`
		Routes []transitOption `json:"routes"`
	}{Mode: "transit", Routes: options})
	return string(encoded), err
}

// lookupAmapCityCode 通过高德逆地理编码从经纬度解析城市区号（供公交规划的 city1/city2 使用）。
func (c *webClient) lookupAmapCityCode(ctx context.Context, location string) (string, error) {
	var response struct {
		Regeocode struct {
			AddressComponent struct {
				CityCode amapString `json:"citycode"`
			} `json:"addressComponent"`
		} `json:"regeocode"`
	}
	if err := c.getAmap(ctx, "/v3/geocode/regeo", url.Values{"location": {location}}, &response); err != nil {
		return "", err
	}
	cityCode := string(response.Regeocode.AddressComponent.CityCode)
	if cityCode == "" {
		return "", fmt.Errorf("no city code found for coordinates %s", location)
	}
	return cityCode, nil
}

// validAmapCoordinate 校验坐标字符串是否为合法的 "lng,lat" 浮点数对。
func validAmapCoordinate(value string) bool {
	parts := strings.Split(value, ",")
	if len(parts) != 2 {
		return false
	}
	lng, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lat, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	return err1 == nil && err2 == nil && lng >= -180 && lng <= 180 && lat >= -90 && lat <= 90
}

// secondsToMinutes 将高德返回的秒级耗时四舍五入为至少 1 分钟的整数分钟数。
func secondsToMinutes(seconds int) int {
	if seconds <= 0 {
		return 0
	}
	return int(math.Max(1, math.Round(float64(seconds)/60)))
}
