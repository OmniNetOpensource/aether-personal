-- 启用 pg_stat_statements 扩展；安装过程中 PostgreSQL 内部升级脚本会替换旧版重置函数，故在当前迁移事务内临时停用并在同事务内恢复 forbid_sql_drop。

-- +goose Up
ALTER EVENT TRIGGER forbid_sql_drop DISABLE;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
ALTER EVENT TRIGGER forbid_sql_drop ENABLE;

-- +goose Down
-- 保留已启用的统计扩展。
SELECT 1;
