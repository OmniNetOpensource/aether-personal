-- 本迁移创建沙箱只读 SQL 查询专用降权角色 aether_agent_reader 与按当前用户隔离的 agent_memories、agent_history 只读视图，不授予任何底表权限。

-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aether_agent_reader') THEN
        CREATE ROLE aether_agent_reader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOBYPASSRLS;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE VIEW agent_memories AS
SELECT
    mf.path,
    mf.content
FROM memory_files AS mf
WHERE mf.user_id = NULLIF(current_setting('app.current_user_id', true), '')::uuid;

CREATE OR REPLACE VIEW agent_history AS
SELECT
    m.id,
    m.sequence,
    CASE WHEN m.role = 'user' THEN 'user'::text ELSE 'main'::text END AS speaker,
    chat_message_text(m.content, m.role)::text AS content,
    m.created_at,
    COALESCE(
        (
            SELECT jsonb_agg(
                jsonb_build_object(
                    'source', COALESCE(p -> (p ->> 'type') ->> 'storage_url', ''),
                    'name', COALESCE(p -> (p ->> 'type') ->> 'name', ''),
                    'size', COALESCE((p -> (p ->> 'type') ->> 'size')::bigint, 0)
                )
            )
            FROM jsonb_array_elements(
                CASE
                    WHEN jsonb_typeof(m.content -> 'parts') = 'array' THEN m.content -> 'parts'
                    ELSE '[]'::jsonb
                END
            ) AS p
            WHERE p ->> 'type' IN ('file', 'image')
              AND COALESCE(p -> (p ->> 'type') ->> 'storage_url', '') <> ''
        ),
        '[]'::jsonb
    ) AS attachments
FROM messages AS m
WHERE m.user_id = NULLIF(current_setting('app.current_user_id', true), '')::uuid
  AND m.visible
  AND m.sequence <= COALESCE(
      (
          SELECT s.summary_through_sequence
          FROM messages AS s
          WHERE s.user_id = NULLIF(current_setting('app.current_user_id', true), '')::uuid
            AND s.is_summary
          ORDER BY s.sequence DESC
          LIMIT 1
      ),
      0
  );

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM aether_agent_reader;
GRANT USAGE ON SCHEMA public TO aether_agent_reader;
GRANT SELECT ON agent_memories, agent_history TO aether_agent_reader;

-- +goose Down
REVOKE SELECT ON agent_memories, agent_history FROM aether_agent_reader;
REVOKE USAGE ON SCHEMA public FROM aether_agent_reader;
