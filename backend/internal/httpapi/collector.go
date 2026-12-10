// 本文件实现通用外部消息采集的 HTTP 上报接口：供本地或外部采集器凭 Bearer 令牌批量幂等上报事件（采集令牌由维护者本地写库管理）。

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
	collectorMaxEventsPerBatch  = 100
	collectorMaxSourceRunes     = 64
	collectorMaxAppRunes        = 160
	collectorMaxChannelRunes    = 240
	collectorMaxSenderRunes     = 160
	collectorMaxExternalIDRunes = 240
	collectorMaxBodyRunes       = 8000
	collectorMaxMetadataBytes   = 8192
)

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

// ingestCollectorEvents 校验采集令牌后批量幂等写入外部事件，供后台决策模型紧急唤醒或累积汇总唤醒 Main，也可随时检索。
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
