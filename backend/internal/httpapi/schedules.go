// 本文件实现用户端定时安排（schedule）看板的增删改查 HTTP 接口：复用 schedule 工具的 cron 推算逻辑，并在更新时行级加锁避免与后台调度器并发冲突。

package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/agent/tools"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	scheduleMaxBodyBytes    = 128 << 10
	scheduleMaxTitleRunes   = 160
	scheduleMaxContextRunes = 24000
)

// scheduleItem 是返回给前端定时安排看板的单条记录快照。
type scheduleItem struct {
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Context   string    `json:"context"`
	Cron      *string   `json:"cron"`
	Timezone  *string   `json:"timezone"`
	NextRunAt time.Time `json:"next_run_at"`
	Paused    bool      `json:"paused"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// scheduleInput 接收新建与编辑定时安排的请求体；指针字段用于区分未传字段与待更新值。
type scheduleInput struct {
	Title    *string `json:"title"`
	Context  *string `json:"context"`
	At       *string `json:"at"`
	Cron     *string `json:"cron"`
	Timezone *string `json:"timezone"`
	Paused   *bool   `json:"paused"`
}

// scheduleValidationError 表示用户提交的定时安排字段未通过校验，用于事务回滚后向前端返回 400。
type scheduleValidationError struct {
	message string
}

func (e scheduleValidationError) Error() string {
	return e.message
}

// errScheduleNotFound 表示目标定时安排不存在或已被一次性触发删除。
var errScheduleNotFound = errors.New("schedule not found")

// newScheduleItem 将数据库行映射为前端 JSON 结构。
func newScheduleItem(row database.Schedule) scheduleItem {
	return scheduleItem{
		ID:        row.ID,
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

// applyScheduleInput 将请求字段叠加到目标安排并校验全部约束；时间字段变更时重算下次触发时间。
func applyScheduleInput(item *database.Schedule, input scheduleInput, isCreate bool, now time.Time) string {
	if input.Title != nil {
		item.Title = strings.TrimSpace(*input.Title)
	}
	if input.Context != nil {
		item.Context = strings.TrimSpace(*input.Context)
	}
	if length := utf8.RuneCountInString(item.Title); length < 1 || length > scheduleMaxTitleRunes {
		return "标题不能为空且不超过 160 字"
	}
	if length := utf8.RuneCountInString(item.Context); length < 1 || length > scheduleMaxContextRunes {
		return "执行上下文不能为空且不超过 24000 字"
	}
	if strings.ContainsRune(item.Title, 0) || strings.ContainsRune(item.Context, 0) {
		return "标题与执行上下文不能包含空字符"
	}
	if input.At != nil && input.Cron != nil {
		return "一次性时间与周期 Cron 规则不能同时填写"
	}
	if isCreate && input.Paused != nil && *input.Paused {
		return "新建定时安排不能直接设为暂停"
	}

	wasPaused := item.Paused
	timingUpdated := false
	switch {
	case input.At != nil:
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(*input.At))
		if err != nil {
			return "一次性触发时间格式无效，请重新选择时间"
		}
		if !at.After(now) {
			return "一次性触发时间必须晚于当前时间"
		}
		item.Cron, item.Timezone, item.NextRunAt = nil, nil, at.UTC()
		timingUpdated = true
	case input.Cron != nil || input.Timezone != nil:
		cronRule, timezone := item.Cron, item.Timezone
		if input.Cron != nil {
			expression := strings.Join(strings.Fields(*input.Cron), " ")
			cronRule = &expression
		}
		if input.Timezone != nil {
			name := strings.TrimSpace(*input.Timezone)
			timezone = &name
		}
		if cronRule == nil || *cronRule == "" {
			return "周期安排请填写五段 Cron 表达式（分 时 日 月 周）"
		}
		if timezone == nil || *timezone == "" {
			return "周期安排请填写有效的 IANA 时区（如 Asia/Shanghai）"
		}
		next, err := tools.NextCronTime(*cronRule, *timezone, now)
		if err != nil {
			return "Cron 表达式或时区无效：" + err.Error()
		}
		item.Cron, item.Timezone, item.NextRunAt = cronRule, timezone, next
		timingUpdated = true
	case isCreate:
		return "请指定一次性触发时间，或填写周期 Cron 规则与时区"
	}

	if input.Paused != nil {
		item.Paused = *input.Paused
	}
	// 由暂停恢复生效且本次未显式修改时间规则时：周期安排按当前时刻跳过暂停期间，已过期的一次性安排拒绝直接恢复。
	if wasPaused && !item.Paused && !timingUpdated {
		if item.Cron != nil {
			next, err := tools.NextCronTime(*item.Cron, *item.Timezone, now)
			if err != nil {
				return "Cron 表达式或时区无效：" + err.Error()
			}
			item.NextRunAt = next
		} else if !item.NextRunAt.After(now) {
			return "该一次性安排的原定触发时间已过，请重新选择未来时间后再恢复"
		}
	}
	return ""
}

// listSchedules 处理 GET /api/schedules，返回当前用户的全部生效定时安排与服务端当前时间。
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

// createSchedule 处理 POST /api/schedules，为当前用户新建一次性或周期定时安排。
func (s *server) createSchedule(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	var input scheduleInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, scheduleMaxBodyBytes)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}
	var item database.Schedule
	if message := applyScheduleInput(&item, input, true, time.Now().UTC()); message != "" {
		http.Error(w, message, http.StatusBadRequest)
		return
	}
	created, err := s.queries.CreateSchedule(r.Context(), database.CreateScheduleParams{
		UserID:    userID,
		Title:     item.Title,
		Context:   item.Context,
		Cron:      item.Cron,
		Timezone:  item.Timezone,
		NextRunAt: item.NextRunAt,
	})
	if err != nil {
		internalError(w, r, "create schedule", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(newScheduleItem(created))
}

// updateSchedule 处理 PATCH /api/schedules/{id}，在行锁事务内更新当前用户的指定定时安排。
func (s *server) updateSchedule(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	scheduleID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "定时安排标识无效", http.StatusBadRequest)
		return
	}
	var input scheduleInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, scheduleMaxBodyBytes)).Decode(&input); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	var updated database.Schedule
	err = pgx.BeginFunc(ctx, s.databasePool, func(tx pgx.Tx) error {
		queries := database.New(tx)
		// 只锁定时安排目标行而不申请用户消息锁，与调度器「消息锁 -> 行锁」之间不形成死锁环路。
		item, err := queries.LockSchedule(ctx, database.LockScheduleParams{UserID: userID, ID: scheduleID})
		if errors.Is(err, pgx.ErrNoRows) {
			return errScheduleNotFound
		}
		if err != nil {
			return err
		}
		if message := applyScheduleInput(&item, input, false, time.Now().UTC()); message != "" {
			return scheduleValidationError{message: message}
		}
		updated, err = queries.UpdateSchedule(ctx, database.UpdateScheduleParams{
			UserID:    userID,
			ID:        item.ID,
			Title:     item.Title,
			Context:   item.Context,
			Cron:      item.Cron,
			Timezone:  item.Timezone,
			NextRunAt: item.NextRunAt,
			Paused:    item.Paused,
		})
		return err
	})
	if errors.Is(err, errScheduleNotFound) {
		http.Error(w, "未找到该定时安排，可能已触发完成或已被删除", http.StatusNotFound)
		return
	}
	var validationErr scheduleValidationError
	if errors.As(err, &validationErr) {
		http.Error(w, validationErr.message, http.StatusBadRequest)
		return
	}
	if err != nil {
		internalError(w, r, "update schedule", err)
		return
	}
	writeAdminJSON(w, newScheduleItem(updated))
}

// deleteSchedule 处理 DELETE /api/schedules/{id}，删除当前用户的指定定时安排。
func (s *server) deleteSchedule(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	scheduleID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "定时安排标识无效", http.StatusBadRequest)
		return
	}
	deleted, err := s.queries.DeleteSchedule(r.Context(), database.DeleteScheduleParams{
		UserID: userID,
		ID:     scheduleID,
	})
	if err != nil {
		internalError(w, r, "delete schedule", err)
		return
	}
	if deleted == 0 {
		http.Error(w, "未找到该定时安排，可能已触发完成或已被删除", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
