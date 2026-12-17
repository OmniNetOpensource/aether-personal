// 本文件实现管理看板的定时安排（schedule）只读观测接口：支持全站或按账号查看全部定时安排与服务端当前时间。

package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// adminScheduleItem 是返回给管理看板的单条定时安排快照，携带归属账号信息与内置系统标记。
type adminScheduleItem struct {
	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"user_id"`
	Username  string    `json:"username"`
	SystemKey *string   `json:"system_key"`
	Title     string    `json:"title"`
	Context   string    `json:"context"`
	Cron      *string   `json:"cron"`
	Timezone  *string   `json:"timezone"`
	NextRunAt time.Time `json:"next_run_at"`
	Paused    bool      `json:"paused"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// adminSchedulesResponse 是 GET /admin/schedules 的完整只读响应。
type adminSchedulesResponse struct {
	CurrentTime time.Time           `json:"current_time"`
	Schedules   []adminScheduleItem `json:"schedules"`
}

// adminSchedules 处理 GET /admin/schedules（可选 user_id=<uuid>），只读返回全站或指定账号的全部定时安排。
func (s *server) adminSchedules(w http.ResponseWriter, r *http.Request) {
	var userID *uuid.UUID
	if rawUserID := strings.TrimSpace(r.URL.Query().Get("user_id")); rawUserID != "" {
		parsed, err := uuid.Parse(rawUserID)
		if err != nil {
			http.Error(w, "user_id must be a valid UUID", http.StatusBadRequest)
			return
		}
		userID = &parsed
	}

	tx, err := s.beginAdminRead(r.Context())
	if err != nil {
		internalError(w, r, "begin admin schedules read", err)
		return
	}
	defer tx.Rollback(r.Context())

	rows, err := database.New(tx).ListAdminSchedules(r.Context(), userID)
	if err != nil {
		internalError(w, r, "list admin schedules", err)
		return
	}

	items := make([]adminScheduleItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminScheduleItem{
			ID:        row.ID,
			UserID:    row.UserID,
			Username:  row.Username,
			SystemKey: row.SystemKey,
			Title:     row.Title,
			Context:   row.Context,
			Cron:      row.Cron,
			Timezone:  row.Timezone,
			NextRunAt: row.NextRunAt,
			Paused:    row.Paused,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	writeAdminJSON(w, adminSchedulesResponse{
		CurrentTime: time.Now().UTC(),
		Schedules:   items,
	})
}
