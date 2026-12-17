-- 本文件是定时触发的查询集合：schedule 工具的增删改查、系统级安排幂等初始化、调度器扫描与活跃度判定、推进下次时间及触发消息写入（sqlc 据此生成代码）。

-- name: CreateSchedule :one
INSERT INTO schedules (user_id, title, context, cron, timezone, next_run_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: InitSystemSchedule :exec
-- 为新用户或首次开发登录账号幂等预置系统级周期安排，已存在时不覆盖用户的修改或暂停状态。
INSERT INTO schedules (user_id, system_key, title, context, cron, timezone, next_run_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (user_id, system_key) WHERE system_key IS NOT NULL DO NOTHING;

-- name: ListSchedules :many
SELECT * FROM schedules WHERE user_id = $1 ORDER BY paused, next_run_at, id;

-- name: LockSchedule :one
SELECT * FROM schedules WHERE user_id = $1 AND id = $2 FOR UPDATE;

-- name: UpdateSchedule :one
UPDATE schedules SET title = $3, context = $4, cron = $5, timezone = $6, next_run_at = $7, paused = $8, updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: DeleteSchedule :execrows
DELETE FROM schedules WHERE user_id = $1 AND id = $2;

-- name: ListDueSchedules :many
SELECT id, user_id FROM schedules WHERE NOT paused AND next_run_at <= now() ORDER BY next_run_at, id LIMIT 100;

-- name: LockDueSchedule :one
-- 投递事务先取用户消息锁再锁这一行，与工具修改安排的加锁顺序一致；扫描后已被暂停、修改到未来或删除的安排不再返回。
SELECT * FROM schedules WHERE id = $1 AND NOT paused AND next_run_at <= now() FOR UPDATE SKIP LOCKED;

-- name: AdvanceSchedule :exec
UPDATE schedules SET next_run_at = $2, updated_at = now() WHERE id = $1;

-- name: CheckDailyMorningBriefActivity :one
-- 每日晨报触发前的活跃度判定：单次查询合并三项索引 EXISTS，确认昨日有发言、昨日有外部采集或今日有其他未暂停安排。
SELECT
    EXISTS (
        SELECT 1
        FROM messages
        WHERE user_id = sqlc.arg(user_id)::uuid
          AND role = 'user'
          AND sender = 'user'
          AND visible
          AND created_at >= sqlc.arg(yesterday_start)::timestamptz
          AND created_at < sqlc.arg(delivered_at)::timestamptz
    )::boolean AS has_recent_messages,
    EXISTS (
        SELECT 1
        FROM collector_events
        WHERE user_id = sqlc.arg(user_id)::uuid
          AND occurred_at >= sqlc.arg(yesterday_start)::timestamptz
          AND occurred_at < sqlc.arg(delivered_at)::timestamptz
    )::boolean AS has_recent_collector_events,
    EXISTS (
        SELECT 1
        FROM schedules
        WHERE user_id = sqlc.arg(user_id)::uuid
          AND id <> sqlc.arg(schedule_id)::uuid
          AND NOT paused
          AND next_run_at >= sqlc.arg(today_start)::timestamptz
          AND next_run_at < sqlc.arg(tomorrow_start)::timestamptz
    )::boolean AS has_today_schedules;

-- name: CheckDailyWikiMaintenanceActivity :one
-- 每日 Wiki 静默整理触发前的活跃度判定：检查窗口内是否有用户可见发言或外部采集动态，二者皆无时跳过当晚整理。
SELECT
    EXISTS (
        SELECT 1
        FROM messages
        WHERE user_id = sqlc.arg(user_id)::uuid
          AND role = 'user'
          AND sender = 'user'
          AND visible
          AND created_at >= sqlc.arg(since)::timestamptz
          AND created_at < sqlc.arg(delivered_at)::timestamptz
    )::boolean AS has_recent_messages,
    EXISTS (
        SELECT 1
        FROM collector_events
        WHERE user_id = sqlc.arg(user_id)::uuid
          AND occurred_at >= sqlc.arg(since)::timestamptz
          AND occurred_at < sqlc.arg(delivered_at)::timestamptz
    )::boolean AS has_recent_collector_events;

-- name: InsertTriggerMessage :one
-- 定时投递使用：不可见的 user 消息，由系统发出，入库即成为 Main 的新输入。
INSERT INTO messages (user_id, role, content, sender, visible)
VALUES ($1, 'user', $2, 'system', false)
RETURNING sequence;
