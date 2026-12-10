-- 本迁移在数据库引擎层安装事件触发器，拒绝针对非临时对象的任何 DROP 操作，与 CI/部署脚本构成多层防误删护栏。

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION forbid_non_temp_sql_drop() RETURNS event_trigger
LANGUAGE plpgsql AS $$
DECLARE
    obj record;
BEGIN
    FOR obj IN SELECT * FROM pg_event_trigger_dropped_objects() LOOP
        IF NOT obj.is_temporary AND obj.schema_name IS DISTINCT FROM 'pg_temp' THEN
            RAISE EXCEPTION 'DROP operations are forbidden on non-temporary database objects (%: %)',
                obj.object_type, obj.object_identity;
        END IF;
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_event_trigger WHERE evtname = 'forbid_sql_drop') THEN
        CREATE EVENT TRIGGER forbid_sql_drop ON sql_drop
        EXECUTE FUNCTION forbid_non_temp_sql_drop();
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- 按无删除规范不移除数据库层防删保护；如需极端人工维护须由维护者在库内显式停用事件触发器。
SELECT 1;
