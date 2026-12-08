-- 本迁移为 schedules 增加 paused 状态列，并将到期扫描索引改为排除暂停项的部分索引，同时按暂停状态优先排序用户列表索引。

-- +goose Up
ALTER TABLE schedules
    ADD COLUMN paused boolean NOT NULL DEFAULT false;

DROP INDEX schedules_user_id_idx;
CREATE INDEX schedules_user_id_idx ON schedules (user_id, paused, next_run_at, id);

DROP INDEX schedules_due_idx;
CREATE INDEX schedules_due_idx ON schedules (next_run_at, id) WHERE NOT paused;

-- +goose Down
DROP INDEX schedules_due_idx;
CREATE INDEX schedules_due_idx ON schedules (next_run_at);

DROP INDEX schedules_user_id_idx;
CREATE INDEX schedules_user_id_idx ON schedules (user_id, next_run_at);

ALTER TABLE schedules
    DROP COLUMN paused;
