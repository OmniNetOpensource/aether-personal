-- 本迁移为 collector_events 增加决策模型评估与退避字段，支持按 1 分钟窗口触发决策模型及按累积时间/长度/条数唤醒 Main。

-- +goose Up
ALTER TABLE collector_events
    ADD COLUMN triaged_at timestamptz,
    ADD COLUMN triage_attempts smallint NOT NULL DEFAULT 0 CHECK (triage_attempts >= 0),
    ADD COLUMN triage_retry_at timestamptz;

-- 仅覆盖尚未决策的待处理事件，使 10 秒轮询扫描在无新消息时几乎零开销。
CREATE INDEX collector_events_untriaged_pending_idx
    ON collector_events (user_id, received_at, id)
    WHERE status = 'pending' AND triaged_at IS NULL;

-- +goose Down
DROP INDEX collector_events_untriaged_pending_idx;

ALTER TABLE collector_events
    DROP COLUMN triage_retry_at,
    DROP COLUMN triage_attempts,
    DROP COLUMN triaged_at;
