-- 本文件提供 Main 的消息写入、上下文读取、步骤记账、租约代数和持久待办查询。

-- name: LockUserMessages :exec
-- 事务内持有，提交时释放：同一用户的插入与代数校验排队进行，保证顺序一致且不死锁。
SELECT pg_advisory_xact_lock(hashtextextended('messages:' || sqlc.arg(user_id)::uuid::text, 0));

-- name: ClaimUserLeaseEpoch :one
-- 新实例接管用户执行权时原子递增代数，使此前任何旧实例的后续写库事务在校验阶段被拒绝。
UPDATE users SET main_lease_epoch = main_lease_epoch + 1 WHERE id = sqlc.arg(user_id)::uuid RETURNING main_lease_epoch;

-- name: GetUserLeaseEpoch :one
SELECT main_lease_epoch FROM users WHERE id = sqlc.arg(user_id)::uuid;

-- name: InsertUserMessage :one
-- 重发返回已存在的原消息行，使 POST /messages 幂等返回同一条记录并避免重复入库。
WITH inserted AS (
INSERT INTO messages (user_id, role, content, sender, client_message_id, visible)
VALUES (
    sqlc.arg(user_id),
    'user',
    sqlc.arg(content)::jsonb,
    'user',
    sqlc.arg(client_message_id),
    true
)
ON CONFLICT (user_id, client_message_id) DO NOTHING
RETURNING id, role, sender, client_message_id, content, created_at,
    coalesce(chat_updated_sequence, sequence)::bigint AS change_cursor
), superseded AS (
    -- 用户从聊天框直接回答或更正时，收起上一问。重发同一条消息不会关闭后来出现的新问题。
    UPDATE form_requests f SET status = 'superseded', resolved_at = now()
    WHERE f.user_id = sqlc.arg(user_id) AND f.status = 'pending'
      AND f.component <> 'Form' AND EXISTS (SELECT 1 FROM inserted)
), replaced_login AS (
    -- 用户改用文字回复时收起消息内的登录请求，保留升级前未完成的独立抽屉。
    UPDATE credential_requests c SET status = 'superseded', resolved_at = now()
    WHERE c.user_id = sqlc.arg(user_id) AND c.status = 'pending'
      AND c.message_id IS NOT NULL AND EXISTS (SELECT 1 FROM inserted)
)
SELECT id, role, sender, client_message_id, content, created_at, change_cursor, ''::text AS form_status, false::boolean AS bookmarked FROM inserted
UNION ALL
SELECT id, role, sender, client_message_id, content, created_at,
    coalesce(chat_updated_sequence, sequence)::bigint AS change_cursor, ''::text AS form_status, false::boolean AS bookmarked
FROM messages
WHERE user_id = sqlc.arg(user_id) AND client_message_id = sqlc.arg(client_message_id)
    AND NOT EXISTS (SELECT 1 FROM inserted);

-- name: ListPendingUsers :many
-- 启动与周期补查读取当前有待处理消息的用户（跳过后台静默热压缩摘要，排除已卡在失败边界上的用户）。
SELECT u.id AS user_id
FROM users AS u
CROSS JOIN LATERAL (
    SELECT m.sequence, m.role, m.content, m.generating
    FROM messages AS m
    WHERE m.user_id = u.id
      AND NOT EXISTS (SELECT 1 FROM steps AS s WHERE m.is_summary AND s.id = m.step_id AND s.purpose = 'hot_compact')
    ORDER BY m.sequence DESC LIMIT 1
) AS latest
WHERE latest.sequence > coalesce(u.main_failed_through_sequence, 0)
  AND (latest.generating OR latest.role <> 'assistant'
    OR (jsonb_typeof(latest.content -> 'tool_calls') = 'array' AND latest.content -> 'tool_calls' <> '[]'::jsonb))
ORDER BY u.id;

-- name: InsertAgentMessage :exec
INSERT INTO messages (user_id, role, content, step_id, sender, visible)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: HasNewMainInput :one
-- 只比较投给 Main 的实际输入，摘要与工具回执不打断 Main 生成。
SELECT EXISTS(SELECT 1 FROM messages WHERE user_id = sqlc.arg(user_id)
    AND role = 'user' AND NOT is_summary AND content ->> 'name' IS DISTINCT FROM 'memory_context' AND content ->> 'name' IS DISTINCT FROM 'compact_reminder'
    AND sequence > sqlc.arg(through)::bigint);

-- name: ReserveMainReply :one
-- 为 Main 即将发出的模型请求写入生成中占位行。
INSERT INTO messages (user_id, role, content, step_id, generating)
VALUES ($1, 'assistant', '{"role":"assistant"}', $2, true) RETURNING id;

-- name: CompleteMainReply :exec
-- 仅为实际引用的工作区文件附加可信 parts。界面从正文渲染，parts 供管理时间线、历史检索与表单最近附件列表索引，模型不能自填元数据。
UPDATE messages m SET content = (sqlc.arg(content)::jsonb - 'parts') ||
    CASE WHEN cardinality(sqlc.arg(sources)::text[]) > 0 THEN
        (SELECT jsonb_build_object('parts', coalesce(jsonb_agg(jsonb_build_object(
            'type','file','file',jsonb_build_object('storage_url',u.source,'name',u.name,'size',u.size,'mime_type',u.mime_type)
        ) ORDER BY array_position(sqlc.arg(sources)::text[], u.source)), '[]'::jsonb))
         FROM workspace_uploads u WHERE u.user_id = m.user_id AND u.source = ANY(sqlc.arg(sources)::text[]))
    ELSE '{}'::jsonb END,
    generating = false, visible = sqlc.arg(visible)::boolean
WHERE m.id = $1 AND m.generating;

-- name: DiscardGeneratingReply :exec
DELETE FROM messages
WHERE user_id = sqlc.arg(user_id)
    AND generating;

-- name: HasPendingWork :one
-- 判断该用户当前是否有待处理消息（跳过后台静默热压缩摘要，排除已卡在失败边界上的状态）。
SELECT EXISTS (
    SELECT 1
    FROM users AS u
    CROSS JOIN LATERAL (
        SELECT m.sequence, m.role, m.content, m.generating
        FROM messages AS m
        WHERE m.user_id = u.id
          AND NOT EXISTS (SELECT 1 FROM steps AS s WHERE m.is_summary AND s.id = m.step_id AND s.purpose = 'hot_compact')
        ORDER BY m.sequence DESC LIMIT 1
    ) AS latest
    WHERE u.id = sqlc.arg(user_id)::uuid
      AND latest.sequence > coalesce(u.main_failed_through_sequence, 0)
      AND (latest.generating OR latest.role <> 'assistant'
        OR (jsonb_typeof(latest.content -> 'tool_calls') = 'array' AND latest.content -> 'tool_calls' <> '[]'::jsonb))
);

-- name: GetMainStatus :one
-- 返回聊天界面所需的处理中与失败状态。
SELECT EXISTS (
    SELECT 1
    FROM users AS u
    CROSS JOIN LATERAL (
        SELECT m.sequence, m.role, m.content, m.generating
        FROM messages AS m
        WHERE m.user_id = u.id
          AND NOT EXISTS (SELECT 1 FROM steps AS s WHERE m.is_summary AND s.id = m.step_id AND s.purpose = 'hot_compact')
        ORDER BY m.sequence DESC LIMIT 1
    ) AS latest
    WHERE u.id = sqlc.arg(user_id)::uuid
      AND latest.sequence > coalesce(u.main_failed_through_sequence, 0)
      AND (latest.generating OR latest.role <> 'assistant'
        OR (jsonb_typeof(latest.content -> 'tool_calls') = 'array' AND latest.content -> 'tool_calls' <> '[]'::jsonb))
)::boolean AS thinking,
    EXISTS (SELECT 1 FROM users WHERE id = sqlc.arg(user_id)::uuid
        AND main_failed_through_sequence >= (SELECT max(sequence) FROM messages WHERE user_id = sqlc.arg(user_id)::uuid)) AS failed;

-- name: MarkMainFailed :exec
-- 记下 Main 失败时最后一条消息的序号，之后有新的输入才再次运行。
UPDATE users SET main_failed_through_sequence = (SELECT max(m.sequence) FROM messages AS m WHERE m.user_id = sqlc.arg(user_id)::uuid)
WHERE id = sqlc.arg(user_id)::uuid;

-- name: ListAgentContextRows :many
WITH summary AS (
 SELECT id, summary_through_sequence FROM messages
 WHERE user_id = sqlc.arg(user_id)
   AND is_summary
 ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.sequence, m.content, m.is_summary, m.sender, m.step_id, m.created_at FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
 AND NOT m.generating
 -- 旧原型的自动根快照与已移除的主动压缩提醒留作历史审计，不再进入普通请求或热压缩；主动读取记忆产生的工具回执仍正常保留。
 AND m.content ->> 'name' IS DISTINCT FROM 'memory_context'
 AND m.content ->> 'name' IS DISTINCT FROM 'compact_reminder'
 AND (
  m.id = (SELECT id FROM summary)
  OR (NOT m.is_summary AND m.sequence > coalesce((SELECT summary_through_sequence FROM summary), 0))
 )
ORDER BY m.is_summary DESC, m.sequence;

-- name: StartStep :one
INSERT INTO steps (user_id, model, started_at)
VALUES ($1, $2, now())
RETURNING id;

-- name: FinishStep :exec
UPDATE steps SET input_tokens = $2, cached_input_tokens = $3, output_tokens = $4, cost = $5, error = $6, finished_at = now()
WHERE id = $1 AND finished_at IS NULL;

-- name: FailUnfinishedSteps :exec
UPDATE steps SET error = sqlc.arg(error), finished_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND finished_at IS NULL;

-- name: ListChatRowsAfter :many
-- 连接已确认的变更序号之后，包含先占位、现在才公开的旧行。
SELECT m.id, m.role, m.sender, m.client_message_id, m.content, m.created_at,
    coalesce(m.chat_updated_sequence, m.sequence)::bigint AS change_cursor, coalesce(f.status, c.status, '')::text AS form_status,
    (b.message_id IS NOT NULL)::boolean AS bookmarked
FROM messages AS m
LEFT JOIN form_requests f ON f.message_id = m.id AND f.user_id = m.user_id
LEFT JOIN credential_requests c ON c.message_id = m.id AND c.user_id = m.user_id
LEFT JOIN bookmarks b ON b.message_id = m.id AND b.user_id = m.user_id
WHERE m.user_id = $1 AND m.visible AND coalesce(m.chat_updated_sequence, m.sequence) > sqlc.arg(after_cursor)::bigint
ORDER BY coalesce(m.chat_updated_sequence, m.sequence)
LIMIT 100;

-- name: ListChatRowsBefore :many
SELECT m.id, m.role, m.sender, m.client_message_id, m.content, m.created_at,
    coalesce(m.chat_updated_sequence, m.sequence)::bigint AS change_cursor, coalesce(f.status, c.status, '')::text AS form_status,
    (b.message_id IS NOT NULL)::boolean AS bookmarked
FROM messages AS m
LEFT JOIN form_requests f ON f.message_id = m.id AND f.user_id = m.user_id
LEFT JOIN credential_requests c ON c.message_id = m.id AND c.user_id = m.user_id
LEFT JOIN bookmarks b ON b.message_id = m.id AND b.user_id = m.user_id
WHERE m.user_id = $1 AND m.visible AND m.id < $2
ORDER BY m.id DESC
LIMIT 50;

-- name: GetLatestChatChange :one
SELECT coalesce(max(coalesce(chat_updated_sequence, sequence)), 0)::bigint FROM messages WHERE user_id = $1 AND visible;

-- name: StartCompactStep :one
INSERT INTO steps (user_id, model, started_at, purpose)
VALUES ($1, $2, now(), $3) RETURNING id;

-- name: GetStepUsage :one
SELECT model, input_tokens FROM steps WHERE id = $1;

-- name: InsertContextSummary :exec
INSERT INTO messages (user_id, role, content, step_id, is_summary, summary_through_sequence)
VALUES ($1, 'user', $2, $3, true, $4);

-- name: UpsertPendingHotCompaction :exec
-- 记录或顺延最终回复后的延迟热压缩待办，单用户只保留最新一条。
INSERT INTO pending_hot_compactions (user_id, step_id, reply_id, due_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id) DO UPDATE SET
    step_id = EXCLUDED.step_id,
    reply_id = EXCLUDED.reply_id,
    due_at = EXCLUDED.due_at;

-- name: DeletePendingHotCompaction :exec
-- 取消或清理指定用户当前挂起的延迟热压缩待办。
DELETE FROM pending_hot_compactions WHERE user_id = $1;

-- name: DeletePendingHotCompactionByReply :exec
-- 仅按目标回复删除延迟热压缩待办，防止失败清理误删后续轮次的新待办。
DELETE FROM pending_hot_compactions WHERE user_id = $1 AND reply_id = $2;

-- name: ListDueHotCompactions :many
-- 周期补查读取已到执行时间点的延迟热压缩用户。
SELECT user_id FROM pending_hot_compactions WHERE due_at <= now() ORDER BY due_at, user_id;

-- name: HasDueHotCompaction :one
-- 判断指定用户是否有已到期的延迟热压缩待办。
SELECT EXISTS (SELECT 1 FROM pending_hot_compactions WHERE user_id = sqlc.arg(user_id)::uuid AND due_at <= now());

-- name: GetDueHotCompaction :one
-- 读取指定用户已到期的延迟热压缩记录（含原步骤模型），供热压缩复用同模型前缀。
SELECT p.user_id, p.step_id, p.reply_id, p.due_at, s.model
FROM pending_hot_compactions AS p
JOIN steps AS s ON s.id = p.step_id
WHERE p.user_id = sqlc.arg(user_id)::uuid
  AND p.due_at <= now();
