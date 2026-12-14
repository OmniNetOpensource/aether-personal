// 本文件实现用户端定时安排（schedule）只读查看 HTTP 接口：返回当前账号的全部定时安排快照与服务端当前时间。

package httpapi

import (
	"net/http"
	"time"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
)

// scheduleItem 是返回给前端定时安排看板的单条记录快照；内置系统安排带有非空的 system_key。
type scheduleItem struct {
	ID        uuid.UUID `json:"id"`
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

// newScheduleItem 将数据库行映射为前端 JSON 结构。
func newScheduleItem(row database.Schedule) scheduleItem {
	return scheduleItem{
		ID:        row.ID,
		SystemKey: tools.ScheduleSystemKey(row),
		Title:     row.Title,
		Context:   row.Context,
		Cron:      row.Cron,
		Timezone:  row.Timezone,
		NextRunAt: row.NextRunAt,
		Paused:    row.Paused,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

// listSchedules 处理 GET /api/schedules，返回当前用户的全部定时安排与服务端当前时间。
func (s *server) listSchedules(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	rows, err := s.queries.ListSchedules(r.Context(), userID)
	if err != nil {
		internalError(w, r, "list schedules", err)
		return
	}
	items := make([]scheduleItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, newScheduleItem(row))
	}
	writeAdminJSON(w, struct {
		CurrentTime time.Time      `json:"current_time"`
		Schedules   []scheduleItem `json:"schedules"`
	}{
		CurrentTime: time.Now().UTC(),
		Schedules:   items,
	})
}
