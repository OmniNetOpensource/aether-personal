// 本文件实现 schedule 工具：让 Main 创建、查看、修改、暂停/恢复与删除一次性或周期定时安排，并集中维护系统级定时安排定义、新用户初始化与 cron 下次时间计算。

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/robfig/cron/v3"
)

// 系统级定时安排的默认定义：由迁移 00099、00104 为存量用户回填，并由 InitSystemSchedules 为新用户幂等创建。
const (
	// SystemScheduleDailyMorningBrief 标识面向所有用户的每日早 8 点主动晨报系统级定时安排。
	SystemScheduleDailyMorningBrief = "daily_morning_brief"
	dailyMorningBriefTitle          = "每日晨报：昨日复盘与今日三件事"
	dailyMorningBriefCron           = "0 8 * * *"
	dailyMorningBriefTimezone       = "Asia/Shanghai"
	dailyMorningBriefContext        = `每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：

1. 昨日复盘：
- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 调用 search_message（必要时 read_message）补全昨日讨论。
- 若触发事件标明有外部采集动态（has_recent_collector_events=true），调用 search_collector_events（since=yesterday_start, until=delivered_at）查看昨日消息。
- 按需读取 /memories/memory.md 及相关主题文件，把握用户在手项目与长期目标。
- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。

2. 今日最重要的三件事：
- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先调用 schedule(action="list") 核对今日日程与提醒。
- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。

表达要求：
- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。
- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。`
)

// InitSystemSchedules 在用户创建事务内幂等预置全部内置系统级定时安排，不覆盖用户后续修改或暂停状态。
func InitSystemSchedules(ctx context.Context, queries *database.Queries, userID uuid.UUID) error {
	nextRunAt, err := NextCronTime(dailyMorningBriefCron, dailyMorningBriefTimezone, time.Now().UTC())
	if err != nil {
		return err
	}
	systemKey := SystemScheduleDailyMorningBrief
	cronRule := dailyMorningBriefCron
	timezone := dailyMorningBriefTimezone
	if err := queries.InitSystemSchedule(ctx, database.InitSystemScheduleParams{
		UserID:    userID,
		SystemKey: &systemKey,
		Title:     dailyMorningBriefTitle,
		Context:   dailyMorningBriefContext,
		Cron:      &cronRule,
		Timezone:  &timezone,
		NextRunAt: nextRunAt,
	}); err != nil {
		return err
	}
	nextMemory, err := NextCronTime("0 3 * * *", "Asia/Shanghai", time.Now())
	if err != nil {
		return err
	}
	return queries.InitMemorySchedule(ctx, database.InitMemoryScheduleParams{UserID: userID, NextRunAt: nextMemory})
}

// ScheduleSystemKey 将独立游标标识的静默记忆安排与晨报统一呈现给模型和前端。
func ScheduleSystemKey(item database.Schedule) *string {
	if item.MemoryCursor != nil {
		return new("daily_memory")
	}
	return item.SystemKey
}

// scheduleTool 登记 schedule：安排的读写与回执同一事务提交，所以不设 OutsideTransaction。
var scheduleTool = Tool{
	Name:       "schedule",
	StatusText: "正在管理定时任务",
	Definition: functionDefinition(
		"schedule",
		"Arrange for saved context to be delivered back to you later, once or on a recurring basis, for example a reminder or a periodic check. The built-in daily_memory runs silently in the background with a fixed context. For other schedules, the context arrives as a schedule_event message and you act on it then. create needs title, context and exactly one of at (one-time) or cron with timezone (recurring). list returns all of this user's schedules with their paused status, next run time and optional system_key for built-in system schedules. update needs id plus only the fields to change; giving at turns a schedule into one-time, giving cron turns it into recurring, and setting paused to true or false pauses or resumes delivery. Resuming a recurring schedule recalculates next_run_at from now (skipping runs missed while paused); resuming a one-time schedule whose next_run_at has already passed requires giving a new future at. delete needs id. Built-in system schedules (non-empty system_key) cannot be deleted or changed to one-time (at); use update with paused=true to disable them or adjust cron/timezone/title/context. A one-time schedule is removed once delivered. Recurring runs missed during downtime are combined into one delivery.",
		toolParams{
			Properties: map[string]toolParam{
				"action": {
					Type: "string",
					Enum: []string{"create", "list", "update", "delete"},
				},
				"id": {
					Type:        "string",
					Description: "Schedule ID for update or delete, from create or list.",
				},
				"title": {
					Type:      "string",
					MaxLength: 160,
				},
				"context": {
					Type:        "string",
					MaxLength:   24000,
					Description: "Self-contained instructions for your future self: what to do, why, the background needed and how to deliver the result. When it fires you only have this context and the conversation.",
				},
				"at": {
					Type:        "string",
					Description: "One-time run time as an RFC3339 timestamp with an explicit offset, in the future. Mutually exclusive with cron.",
				},
				"cron": {
					Type:        "string",
					Description: "Recurring rule with five fields: minute hour day-of-month month day-of-week, e.g. 0 9 * * 1-5. Requires timezone. Mutually exclusive with at.",
				},
				"timezone": {
					Type:        "string",
					Description: "IANA timezone the cron rule is evaluated in, such as Asia/Shanghai.",
				},
				"paused": {
					Type:        "boolean",
					Description: "For update: set true to pause delivery or false to resume. Pausing freezes next_run_at; resuming a recurring schedule recalculates next_run_at from now, and resuming an expired one-time schedule requires a new future at.",
				},
			},
			Required: []string{"action"},
		},
	),
	Execute: executeSchedule,
}

// scheduleInput 是工具参数；指针区分没给的字段与要改成的值，update 只改给出的字段。
type scheduleInput struct {
	Action   string  `json:"action"`
	ID       string  `json:"id"`
	Title    *string `json:"title"`
	Context  *string `json:"context"`
	At       *string `json:"at"`
	Cron     *string `json:"cron"`
	Timezone *string `json:"timezone"`
	Paused   *bool   `json:"paused"`
}

// scheduleView 是工具返回给模型的安排快照；一次性安排的 cron 与 timezone 为空，内置系统安排带有 system_key。
type scheduleView struct {
	ID        uuid.UUID `json:"id"`
	SystemKey *string   `json:"system_key,omitempty"`
	Title     string    `json:"title"`
	Context   string    `json:"context"`
	Cron      *string   `json:"cron"`
	Timezone  *string   `json:"timezone"`
	NextRunAt time.Time `json:"next_run_at"`
	Paused    bool      `json:"paused"`
}

// newScheduleView 把数据库行转成工具返回的快照。
func newScheduleView(item database.Schedule) scheduleView {
	return scheduleView{ID: item.ID, SystemKey: ScheduleSystemKey(item), Title: item.Title, Context: item.Context, Cron: item.Cron, Timezone: item.Timezone, NextRunAt: item.NextRunAt, Paused: item.Paused}
}

// executeSchedule 按 action 读写当前用户的安排；参数错误以工具错误回执返回，让模型自己修正。
func executeSchedule(ctx context.Context, _ Dependencies, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
	var input scheduleInput
	if err := json.Unmarshal([]byte(arguments), &input); err != nil {
		return "Error: schedule arguments must be valid JSON", nil
	}
	now := time.Now().UTC()
	// list 附上当前时间，方便模型把 next_run_at 换算成离现在多久。
	if input.Action == "list" {
		rows, err := queries.ListSchedules(ctx, userID)
		if err != nil {
			return "", err
		}
		views := make([]scheduleView, 0, len(rows))
		for _, row := range rows {
			views = append(views, newScheduleView(row))
		}
		result, err := json.Marshal(map[string]any{"current_time": now, "schedules": views})
		return string(result), err
	}
	if input.Action != "create" && input.Action != "update" && input.Action != "delete" {
		return "Error: action must be create, list, update or delete", nil
	}
	// update 与 delete 先锁住这位用户自己的目标行，既与调度器保持一致加锁顺序，也能在删除前准确拦截内置系统安排。
	var item database.Schedule
	if input.Action != "create" {
		id, err := uuid.Parse(input.ID)
		if err != nil {
			return "Error: id must be a schedule ID from create or list", nil
		}
		item, err = queries.LockSchedule(ctx, database.LockScheduleParams{UserID: userID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return "Error: schedule not found for this user; a one-time schedule is removed once delivered", nil
		}
		if err != nil {
			return "", err
		}
		if input.Action == "delete" {
			if ScheduleSystemKey(item) != nil {
				return "Error: built-in system schedules cannot be deleted; use update with paused=true to pause it instead", nil
			}
			if _, err := queries.DeleteSchedule(ctx, database.DeleteScheduleParams{UserID: userID, ID: id}); err != nil {
				return "", err
			}
			result, err := json.Marshal(map[string]any{"id": id, "deleted": true})
			return string(result), err
		}
		if ScheduleSystemKey(item) != nil && input.At != nil {
			return "Error: built-in system schedules must remain recurring and cannot be changed to one-time (at)", nil
		}
	}
	// 把给出的字段叠加到原安排上（新建时原安排为空），再整体检查标题与上下文。
	if input.Title != nil {
		item.Title = strings.TrimSpace(*input.Title)
	}
	if input.Context != nil {
		if item.MemoryCursor != nil && strings.TrimSpace(*input.Context) != item.Context {
			return "Error: daily_memory has a fixed context", nil
		}
		item.Context = strings.TrimSpace(*input.Context)
	}
	if length := utf8.RuneCountInString(item.Title); length < 1 || length > 160 {
		return "Error: title must contain 1 to 160 characters", nil
	}
	if length := utf8.RuneCountInString(item.Context); length < 1 || length > 24000 {
		return "Error: context must contain 1 to 24000 characters, including what to do and the background needed", nil
	}
	if strings.ContainsRune(item.Title, 0) || strings.ContainsRune(item.Context, 0) {
		return "Error: title and context cannot contain a null character", nil
	}
	if input.At != nil && input.Cron != nil {
		return "Error: give either at or cron, not both", nil
	}
	if input.Action == "create" && input.Paused != nil && *input.Paused {
		return "Error: cannot create a schedule in paused state; use update to pause an existing schedule", nil
	}
	wasPaused := item.Paused
	timingUpdated := false
	// 时间相关的字段一变就重新算下次触发时间；只改标题或上下文时保持原来的时间。
	switch {
	case input.At != nil:
		at, err := time.Parse(time.RFC3339, *input.At)
		if err != nil {
			return "Error: at must be an RFC3339 timestamp with an explicit offset", nil
		}
		if !at.After(now) {
			return "Error: at must be in the future; current UTC time is " + now.Format(time.RFC3339), nil
		}
		item.Cron, item.Timezone, item.NextRunAt = nil, nil, at.UTC()
		timingUpdated = true
	case input.Cron != nil || input.Timezone != nil:
		// 改周期规则或时区都要重算；没给的那一项沿用原安排。
		cronRule, timezone := item.Cron, item.Timezone
		if input.Cron != nil {
			expression := strings.Join(strings.Fields(*input.Cron), " ")
			cronRule = &expression
		}
		if input.Timezone != nil {
			name := strings.TrimSpace(*input.Timezone)
			timezone = &name
		}
		if cronRule == nil {
			return "Error: timezone only applies to a recurring schedule; give cron as well, or use at for a one-time schedule", nil
		}
		if timezone == nil {
			return "Error: cron requires timezone, an IANA name such as Asia/Shanghai", nil
		}
		next, err := NextCronTime(*cronRule, *timezone, now)
		if err != nil {
			return "Error: " + err.Error(), nil
		}
		item.Cron, item.Timezone, item.NextRunAt = cronRule, timezone, next
		timingUpdated = true
	case input.Action == "create":
		return "Error: create needs at (one-time) or cron with timezone (recurring)", nil
	}
	if input.Paused != nil {
		item.Paused = *input.Paused
	}
	// 仅在由暂停切回生效且本次未重写时间规则时处理恢复时间：周期安排跳过暂停期间，已过期的一次性安排要求附带新的未来 at。
	if wasPaused && !item.Paused && !timingUpdated {
		if item.Cron != nil {
			next, err := NextCronTime(*item.Cron, *item.Timezone, now)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			item.NextRunAt = next
		} else if !item.NextRunAt.After(now) {
			return "Error: this one-time schedule's scheduled time (" + item.NextRunAt.Format(time.RFC3339) + ") has already passed; provide a new future at along with paused=false to resume it", nil
		}
	}
	var err error
	if input.Action == "create" {
		item, err = queries.CreateSchedule(ctx, database.CreateScheduleParams{UserID: userID, Title: item.Title, Context: item.Context, Cron: item.Cron, Timezone: item.Timezone, NextRunAt: item.NextRunAt})
	} else {
		item, err = queries.UpdateSchedule(ctx, database.UpdateScheduleParams{UserID: userID, ID: item.ID, Title: item.Title, Context: item.Context, Cron: item.Cron, Timezone: item.Timezone, NextRunAt: item.NextRunAt, Paused: item.Paused})
	}
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(newScheduleView(item))
	return string(result), err
}

// NextCronTime 计算五段 cron 规则在指定时区里 after 之后的下一次触发时间（UTC）。
// 工具保存周期安排、调度器投递后推进周期安排都用它；从投递时刻往后算，停机期间错过的多次触发因此合并成一次。
func NextCronTime(expression, timezone string, after time.Time) (time.Time, error) {
	if len(strings.Fields(expression)) != 5 {
		return time.Time{}, errors.New("cron must have five fields: minute hour day-of-month month day-of-week")
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "" || timezone == "Local" {
		return time.Time{}, errors.New("timezone must be an IANA name such as Asia/Shanghai or UTC")
	}
	rule, err := cron.ParseStandard("CRON_TZ=" + timezone + " " + expression)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cron: %w", err)
	}
	next := rule.Next(after)
	if next.IsZero() {
		return time.Time{}, errors.New("cron has no upcoming run")
	}
	return next.UTC(), nil
}
