-- 为每位用户预置静默记忆安排。非空游标标识记忆任务，保留原 system_key 的晨报专用约束。

-- +goose Up
ALTER TABLE schedules
    ADD COLUMN memory_cursor bigint,
    ADD COLUMN memory_offset integer NOT NULL DEFAULT 0 CHECK (memory_offset >= 0),
    ADD COLUMN memory_retry_at timestamptz,
    ADD CHECK (memory_cursor IS NULL OR (memory_cursor >= 0 AND system_key IS NULL AND cron IS NOT NULL));

CREATE UNIQUE INDEX schedules_memory_user_idx ON schedules (user_id) WHERE memory_cursor IS NOT NULL;

-- 旧离线流程没有可靠的消息游标，从头分批合并，保留已有主题。
INSERT INTO schedules (user_id, title, context, cron, timezone, next_run_at, memory_cursor)
SELECT id, '每日记忆整理', '从新增对话中提炼长期偏好、重要背景与持续目标，静默更新记忆。', '0 3 * * *', 'Asia/Shanghai',
       (date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai' - interval '3 hours') + interval '27 hours') AT TIME ZONE 'Asia/Shanghai', 0
FROM users;

-- +goose Down
-- 保留已提炼的记忆与进度。
UPDATE schedules SET paused = true WHERE memory_cursor IS NOT NULL;
