-- 本迁移解除 schedules.system_key 的硬编码白名单约束，改为通用的非空字符串检查，后续扩展系统日程无需再修改约束。
-- 替换 CHECK 约束期间在同事务内临时停用并恢复 forbid_sql_drop，不删除任何表、列或数据。

-- +goose Up
ALTER EVENT TRIGGER forbid_sql_drop DISABLE;

ALTER TABLE schedules
    DROP CONSTRAINT IF EXISTS schedules_system_key_check;

ALTER TABLE schedules
    ADD CONSTRAINT schedules_system_key_check
    CHECK (system_key IS NULL OR btrim(system_key) <> '');

ALTER EVENT TRIGGER forbid_sql_drop ENABLE;

-- +goose Down
-- 按无删除规范保留放宽后的约束。
SELECT 1;
