-- 本文件提供同步只读子助手（delegate_research）的创建、按调用查找续跑、细粒度事务锁、执行代数抢占与孤儿清理查询。

-- name: LockSubagent :exec
-- 与用户消息锁分离：子助手常规步骤只锁自己，需同时拿两把锁时必须先拿 LockUserMessages 再拿本锁。
SELECT pg_advisory_xact_lock(hashtextextended('subagent:' || sqlc.arg(subagent_id)::uuid::text, 0));

-- name: CreateSubagent :one
-- 为 Main 的某次 delegate_research 调用创建子助手记录，初始执行代数记为 1。
INSERT INTO subagents (user_id, title, parent_step_id, tool_call_id, lease_epoch)
VALUES ($1, $2, $3, $4, 1)
RETURNING id, lease_epoch, started_at;

-- name: GetSubagentForUser :one
SELECT * FROM subagents WHERE user_id = $1 AND id = $2;

-- name: GetSubagentByToolCall :one
-- 按 Main 的步骤 ID 与工具调用 ID 查找已关联的子助手记录，支持崩溃或切机后的断点续跑与结果复用。
SELECT id, user_id, title, status, lease_epoch, output, error, started_at, finished_at
FROM subagents
WHERE user_id = $1 AND parent_step_id = $2 AND tool_call_id = $3;

-- name: ClaimSubagentLeaseEpoch :one
-- 续跑已有 running 子助手时原子递增代数，使此前任何未退出旧实例的写库事务立即失效。
UPDATE subagents
SET lease_epoch = lease_epoch + 1
WHERE id = sqlc.arg(subagent_id)::uuid AND status = 'running'
RETURNING lease_epoch, started_at;

-- name: GetSubagentLeaseState :one
SELECT status, lease_epoch FROM subagents WHERE id = sqlc.arg(subagent_id)::uuid;

-- name: HasSubagentWork :one
SELECT EXISTS (SELECT 1 FROM subagents WHERE id = sqlc.arg(subagent_id)::uuid AND status = 'running');

-- name: CompleteSubagent :execrows
UPDATE subagents
SET status = 'completed', output = sqlc.arg(output)::text, finished_at = now()
WHERE id = sqlc.arg(subagent_id)::uuid AND status = 'running';

-- name: FailSubagent :execrows
UPDATE subagents
SET status = 'failed', error = sqlc.arg(error)::text, finished_at = now()
WHERE id = sqlc.arg(subagent_id)::uuid AND status = 'running';

-- name: FailOrphanRunningSubagents :many
-- 清理不再属于本轮待补跑列表的残留 running 子助手（含升级前遗留的后台任务），递增代数阻止旧实例继续写入。
UPDATE subagents
SET status = 'failed',
    error = sqlc.arg(error)::text,
    lease_epoch = lease_epoch + 1,
    finished_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid
  AND status = 'running'
  AND NOT (
      sqlc.narg(keep_step_id)::uuid IS NOT NULL
      AND parent_step_id IS NOT NULL
      AND parent_step_id = sqlc.narg(keep_step_id)::uuid
      AND tool_call_id IS NOT NULL
      AND tool_call_id = ANY(sqlc.arg(keep_tool_call_ids)::text[])
  )
RETURNING id;
