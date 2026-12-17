// 本文件实现定时安排业务操作（list/create/update/delete），并集中维护系统级定时安排定义、新用户初始化与 cron 下次时间计算。

package scheduler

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

// 系统级定时安排的默认定义：由对应迁移为存量用户回填，并由 InitSystemSchedules 为新用户幂等创建。
const (
	// SystemScheduleDailyMorningBrief 标识面向所有用户的每日早 8 点主动晨报系统级定时安排。
	SystemScheduleDailyMorningBrief = "daily_morning_brief"
	dailyMorningBriefTitle          = "每日晨报：昨日复盘与今日三件事"
	dailyMorningBriefCron           = "0 8 * * *"
	dailyMorningBriefTimezone       = "Asia/Shanghai"
	dailyMorningBriefContext        = `每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：

1. 昨日复盘：
- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全昨日讨论。
- 若触发事件标明有外部采集动态（has_recent_collector_events=true），在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since=yesterday_start, until=delivered_at）查看昨日消息。
- 按需在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/memories（如 ?path=/memories/memory.md 及相关主题文件），把握用户在手项目与长期目标。
- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。

2. 今日最重要的三件事：
- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先在 bash 中调用 POST $AETHER_API_URL/api/agent/v1/schedules（{"action":"list"}）核对今日日程与提醒。
- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。

表达要求：
- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。
- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。`

	// SystemScheduleDailyWikiMaintenance 标识面向所有用户的每日凌晨 2 点 Personal Wiki 静默整理系统级定时安排。
	SystemScheduleDailyWikiMaintenance = "daily_wiki_maintenance"
	dailyWikiMaintenanceTitle          = "每日 Wiki 整理：沉淀当日对话与维护索引"
	dailyWikiMaintenanceCron           = "0 2 * * *"
	dailyWikiMaintenanceTimezone       = "Asia/Shanghai"
	dailyWikiMaintenanceContext        = `每日个人 Wiki 静默整理任务，基于过去一天的新对话与外部动态维护用户的 /memories 个人知识库：

1. 收集当日新增素材：
- 结合当前对话上下文中的近期记录；若存在已归档历史且触发事件标明有新对话（has_recent_messages=true），按事件提供的 since 与 delivered_at 调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全过去一天的讨论。
- 若触发事件标明有外部采集动态（has_recent_collector_events=true），调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since 与 until=delivered_at）查看值得沉淀的事实或进展。

2. 增量整理 Personal Wiki：
- 调用 GET $AETHER_API_URL/api/agent/v1/memories 查看全部页面路径、字符数与更新时间，只读取本次需要核对或更新的相关页面。
- 通过 POST $AETHER_API_URL/api/agent/v1/memories（write / edit / rename / delete）把真正具备长期价值的信息增量合入对应专题页：人物关系、在手项目与决策、明确表达的偏好与边界、深度调研结论或新掌握的方法事实；已经即时写过的内容不要重复堆砌，一次性琐事、寒暄与临时状态不要入库，严禁写入任何密码、API Key 或凭据。
- 顺手做轻度体检：修正已被最新事实推翻的旧说法，清理失效或重复条目，把接近上限（>= 9600 字符）的页面拆分为更聚焦的子页，并保持页面间的 Markdown 内链（[标题](/memories/...)）准确。
- 仅在新增、重命名、删除页面或核心约定发生变化时更新总索引 /memories/memory.md；普通子页的常规补充无需改动 memory.md。

3. 输出要求：
- 本任务默认静默执行：整理完成后（或确认过去一天没有值得入库的新增内容时），直接静默结束，不要向用户发汇报消息。
- 仅当发现需要用户本人拍板的重大信息冲突，或用户曾明确要求汇总时，才发一条简短消息说明。`
)

// systemScheduleDefaults 汇总所有内置系统级周期安排的定义，供新用户注册时统一幂等初始化。
var systemScheduleDefaults = []struct {
	systemKey string
	title     string
	context   string
	cron      string
	timezone  string
}{
	{
		systemKey: SystemScheduleDailyMorningBrief,
		title:     dailyMorningBriefTitle,
		context:   dailyMorningBriefContext,
		cron:      dailyMorningBriefCron,
		timezone:  dailyMorningBriefTimezone,
	},
	{
		systemKey: SystemScheduleDailyWikiMaintenance,
		title:     dailyWikiMaintenanceTitle,
		context:   dailyWikiMaintenanceContext,
		cron:      dailyWikiMaintenanceCron,
		timezone:  dailyWikiMaintenanceTimezone,
	},
}

// InitSystemSchedules 在用户创建事务内幂等预置全部内置系统级定时安排，不覆盖用户后续修改或暂停状态。
func InitSystemSchedules(ctx context.Context, queries *database.Queries, userID uuid.UUID) error {
	now := time.Now().UTC()
	for _, spec := range systemScheduleDefaults {
		nextRunAt, err := NextCronTime(spec.cron, spec.timezone, now)
		if err != nil {
			return err
		}
		systemKey := spec.systemKey
		cronRule := spec.cron
		timezone := spec.timezone
		if err := queries.InitSystemSchedule(ctx, database.InitSystemScheduleParams{
			UserID:    userID,
			SystemKey: &systemKey,
			Title:     spec.title,
			Context:   spec.context,
			Cron:      &cronRule,
			Timezone:  &timezone,
			NextRunAt: nextRunAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// scheduleInput 是业务参数；指针区分没给的字段与要改成的值，update 只改给出的字段。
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

// scheduleView 是返回给 Agent HTTP 接口的安排快照；一次性安排的 cron 与 timezone 为空，内置系统安排带有 system_key。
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

// newScheduleView 把数据库行转成返回快照。
func newScheduleView(item database.Schedule) scheduleView {
	return scheduleView{ID: item.ID, SystemKey: item.SystemKey, Title: item.Title, Context: item.Context, Cron: item.Cron, Timezone: item.Timezone, NextRunAt: item.NextRunAt, Paused: item.Paused}
}

// Execute 按 action 读写当前用户的安排；供 Agent HTTP 接口调用，写操作应由调用方包在事务内。
func Execute(ctx context.Context, queries *database.Queries, userID uuid.UUID, arguments string) (string, error) {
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
			if item.SystemKey != nil {
				return "Error: built-in system schedules cannot be deleted; use update with paused=true to pause it instead", nil
			}
			if _, err := queries.DeleteSchedule(ctx, database.DeleteScheduleParams{UserID: userID, ID: id}); err != nil {
				return "", err
			}
			result, err := json.Marshal(map[string]any{"id": id, "deleted": true})
			return string(result), err
		}
		if item.SystemKey != nil && input.At != nil {
			return "Error: built-in system schedules must remain recurring and cannot be changed to one-time (at)", nil
		}
	}
	// 把给出的字段叠加到原安排上（新建时原安排为空），再整体检查标题与上下文。
	if input.Title != nil {
		item.Title = strings.TrimSpace(*input.Title)
	}
	if input.Context != nil {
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
// 保存周期安排与调度器投递后推进周期安排都用它；从投递时刻往后算，停机期间错过的多次触发因此合并成一次。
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
