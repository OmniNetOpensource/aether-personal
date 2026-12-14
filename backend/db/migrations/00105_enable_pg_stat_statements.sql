-- 启用 PostgreSQL 内置 pg_stat_statements 扩展，按 SQL 模板聚合耗时、调用次数与缓冲区命中统计，用于排查慢查询。

-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

-- +goose Down
-- 保留已启用的统计扩展。
SELECT 1;
