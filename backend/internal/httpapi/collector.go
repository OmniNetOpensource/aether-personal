// 本文件实现通用外部消息采集的 HTTP 接口：供用户在聊天端创建、查看与撤销采集令牌，以及供本地或外部采集器凭 Bearer 令牌批量幂等上报事件。

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	collectorMaxBodyBytes       = 1 << 20
	collectorMaxTokenBodyBytes  = 8 << 10
	collectorMaxEventsPerBatch  = 100
	collectorMaxTokenNameRunes  = 80
	collectorMaxSourceRunes     = 64
	collectorMaxAppRunes        = 160
	collectorMaxChannelRunes    = 240
	collectorMaxSenderRunes     = 160
	collectorMaxExternalIDRunes = 240
	collectorMaxBodyRunes       = 8000
	collectorMaxMetadataBytes   = 8192
)

// collectorTokenSummary 描述前端展示的一条已创建采集令牌，不含明文或哈希。
type collectorTokenSummary struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// collectorEventInput 描述采集器批量上报请求中的单条通用外部事件。
type collectorEventInput struct {
	Source     string          `json:"source"`
	App        string          `json:"app"`
	Channel    string          `json:"channel"`
	Sender     string          `json:"sender"`
	Body       string          `json:"body"`
	Metadata   json.RawMessage `json:"metadata"`
	ExternalID string          `json:"external_id"`
	OccurredAt string          `json:"occurred_at"`
}

// collectorIngestURL 返回供采集端配置的完整事件上报地址；未配置 PUBLIC_ORIGIN 时回退相对路径。
func (s *server) collectorIngestURL() string {
	if s.appConfig.PublicOrigin == "" {
		return "/api/collector/events"
	}
	return s.appConfig.PublicOrigin + "/api/collector/events"
}

// listCollectorTokens 返回当前用户的上报地址与全部采集令牌清单。
func (s *server) listCollectorTokens(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	rows, err := s.queries.ListCollectorTokens(r.Context(), userID)
	if err != nil {
		internalError(w, r, "list collector tokens", err)
		return
	}
	tokens := make([]collectorTokenSummary, 0, len(rows))
	for _, row := range rows {
		tokens = append(tokens, collectorTokenSummary{
			ID:         row.ID,
			Name:       row.Name,
			CreatedAt:  row.CreatedAt,
			LastUsedAt: row.LastUsedAt,
		})
	}
	writeAdminJSON(w, struct {
		IngestURL string                  `json:"ingest_url"`
		Tokens    []collectorTokenSummary `json:"tokens"`
	}{
		IngestURL: s.collectorIngestURL(),
		Tokens:    tokens,
	})
}

// createCollectorToken 为当前用户签发一枚新的采集令牌，仅本次响应返回明文，数据库只存 SHA-256 哈希。
func (s *server) createCollectorToken(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, collectorMaxTokenBodyBytes)).Decode(&body); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > collectorMaxTokenNameRunes {
		http.Error(w, "令牌名称不能为空且不超过 80 字", http.StatusBadRequest)
		return
	}

	rawToken, tokenHash := generateOpaqueToken()
	row, err := s.queries.CreateCollectorToken(r.Context(), database.CreateCollectorTokenParams{
		UserID:    userID,
		Name:      name,
		TokenHash: tokenHash[:],
	})
	if err != nil {
		internalError(w, r, "create collector token", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(struct {
		Token     string                `json:"token"`
		IngestURL string                `json:"ingest_url"`
		Item      collectorTokenSummary `json:"item"`
	}{
		Token:     rawToken,
		IngestURL: s.collectorIngestURL(),
		Item: collectorTokenSummary{
			ID:         row.ID,
			Name:       row.Name,
			CreatedAt:  row.CreatedAt,
			LastUsedAt: row.LastUsedAt,
		},
	})
}

// deleteCollectorToken 撤销当前用户指定的一枚采集令牌，撤销后对应采集器立即失去上报权限。
func (s *server) deleteCollectorToken(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	tokenID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "无效的令牌编号", http.StatusBadRequest)
		return
	}
	deleted, err := s.queries.DeleteCollectorToken(r.Context(), database.DeleteCollectorTokenParams{
		UserID: userID,
		ID:     tokenID,
	})
	if err != nil {
		internalError(w, r, "delete collector token", err)
		return
	}
	if deleted == 0 {
		http.Error(w, "令牌不存在", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ingestCollectorEvents 校验采集令牌后批量幂等写入外部事件，供每日 10:00/13:00/16:00/19:00/22:00 汇总唤醒 Main 或随时检索。
func (s *server) ingestCollectorEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	rawToken, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || rawToken == "" {
		http.Error(w, "missing collector token", http.StatusUnauthorized)
		return
	}
	tokenHash := sha256.Sum256([]byte(rawToken))
	tokenRow, err := s.queries.GetCollectorTokenByHash(ctx, tokenHash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "invalid collector token", http.StatusUnauthorized)
		return
	}
	if err != nil {
		internalError(w, r, "lookup collector token", err)
		return
	}

	var payload struct {
		Events []collectorEventInput `json:"events"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, collectorMaxBodyBytes)).Decode(&payload); err != nil {
		http.Error(w, "invalid json payload", http.StatusBadRequest)
		return
	}
	if len(payload.Events) == 0 || len(payload.Events) > collectorMaxEventsPerBatch {
		http.Error(w, "events must contain between 1 and 100 items", http.StatusBadRequest)
		return
	}

	paramsList := make([]database.InsertCollectorEventParams, 0, len(payload.Events))
	for _, input := range payload.Events {
		params, validationErr := normalizeCollectorEvent(tokenRow.UserID, input)
		if validationErr != "" {
			http.Error(w, validationErr, http.StatusBadRequest)
			return
		}
		paramsList = append(paramsList, params)
	}

	var insertedCount int
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		for _, params := range paramsList {
			rowsAffected, err := queries.InsertCollectorEvent(ctx, params)
			if err != nil {
				return err
			}
			insertedCount += int(rowsAffected)
		}
		return queries.TouchCollectorTokenUsed(ctx, tokenRow.ID)
	})
	if err != nil {
		internalError(w, withChatUserID(r, tokenRow.UserID), "ingest collector events", err)
		return
	}

	writeAdminJSON(w, struct {
		Received   int `json:"received"`
		Inserted   int `json:"inserted"`
		Duplicates int `json:"duplicates"`
	}{
		Received:   len(paramsList),
		Inserted:   insertedCount,
		Duplicates: len(paramsList) - insertedCount,
	})
}

// normalizeCollectorEvent 校验并规整单条上报事件，确保必填键、时间格式、长度与 JSON 元信息均合法。
func normalizeCollectorEvent(userID uuid.UUID, input collectorEventInput) (database.InsertCollectorEventParams, string) {
	source := strings.TrimSpace(input.Source)
	app := strings.TrimSpace(input.App)
	channel := strings.TrimSpace(input.Channel)
	sender := strings.TrimSpace(input.Sender)
	body := strings.TrimSpace(input.Body)
	externalID := strings.TrimSpace(input.ExternalID)

	if source == "" || utf8.RuneCountInString(source) > collectorMaxSourceRunes {
		return database.InsertCollectorEventParams{}, "source is required and must be <= 64 chars"
	}
	if externalID == "" || utf8.RuneCountInString(externalID) > collectorMaxExternalIDRunes {
		return database.InsertCollectorEventParams{}, "external_id is required and must be <= 240 chars"
	}
	if utf8.RuneCountInString(app) > collectorMaxAppRunes ||
		utf8.RuneCountInString(channel) > collectorMaxChannelRunes ||
		utf8.RuneCountInString(sender) > collectorMaxSenderRunes ||
		utf8.RuneCountInString(body) > collectorMaxBodyRunes {
		return database.InsertCollectorEventParams{}, "event field exceeds length limit"
	}
	if channel == "" && body == "" {
		return database.InsertCollectorEventParams{}, "channel or body is required"
	}

	occurredAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(input.OccurredAt))
	if err != nil {
		return database.InsertCollectorEventParams{}, "occurred_at must be valid RFC3339 timestamp"
	}

	metadata := []byte("{}")
	if len(input.Metadata) > 0 {
		trimmed := strings.TrimSpace(string(input.Metadata))
		if trimmed != "" && trimmed != "null" {
			if len(trimmed) > collectorMaxMetadataBytes || !json.Valid([]byte(trimmed)) || trimmed[0] != '{' {
				return database.InsertCollectorEventParams{}, "metadata must be a JSON object <= 8192 bytes"
			}
			metadata = []byte(trimmed)
		}
	}

	return database.InsertCollectorEventParams{
		UserID:     userID,
		Source:     source,
		App:        app,
		Channel:    channel,
		Sender:     sender,
		Body:       body,
		Metadata:   metadata,
		ExternalID: externalID,
		OccurredAt: occurredAt.UTC(),
	}, ""
}
