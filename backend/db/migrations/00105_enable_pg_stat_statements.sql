-- 放行 PostgreSQL 原生 CREATE EXTENSION 内部升级（避免 pg_stat_statements 升级重置函数被 sql_drop 触发器误拦），再启用 pg_stat_statements 扩展。

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION forbid_non_temp_sql_drop() RETURNS event_trigger
LANGUAGE plpgsql AS $$
DECLARE
    obj record;
BEGIN
    IF tg_tag = 'CREATE EXTENSION' THEN
        RETURN;
    END IF;
    FOR obj IN SELECT * FROM pg_event_trigger_dropped_objects() LOOP
        IF NOT obj.is_temporary AND obj.schema_name IS DISTINCT FROM 'pg_temp' THEN
            RAISE EXCEPTION 'DROP operations are forbidden on non-temporary database objects (%: %)',
                obj.object_type, obj.object_identity;
        END IF;
    END LOOP;
END;
$$;
-- +goose StatementEnd

CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

-- +goose Down
-- 保留已启用的统计扩展与防删触发器函数。
SELECT 1;
