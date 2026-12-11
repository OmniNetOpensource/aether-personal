-- 本迁移为 collector_events 新增决策模型审计与投递原因字段，并补充全站时间倒序索引，供管理看板 Collector 视图观测分流决策与队列状态。

-- +goose Up
ALTER TABLE collector_events
    ADD COLUMN triage_model text,
    ADD COLUMN triage_decision text
        CHECK (triage_decision IS NULL OR triage_decision IN ('wake', 'defer', 'fallback')),
    ADD COLUMN triage_category text,
    ADD COLUMN triage_score double precision
        CHECK (triage_score IS NULL OR (triage_score >= 0 AND triage_score <= 1)),
    ADD COLUMN triage_confidence double precision
        CHECK (triage_confidence IS NULL OR (triage_confidence >= 0 AND triage_confidence <= 1)),
    ADD COLUMN delivery_reason text
        CHECK (delivery_reason IS NULL OR delivery_reason IN ('urgent', 'max_wait', 'max_runes', 'max_count'));

-- 支撑管理看板在「全部账号」视图下按事件发生时间倒序分页，避免全表排序扫描。
CREATE INDEX collector_events_occurred_idx
    ON collector_events (occurred_at DESC, id DESC);

-- +goose Down
-- 按无删除规范（00097+）不执行列或索引删除，保留幂等空操作。
SELECT 1;
