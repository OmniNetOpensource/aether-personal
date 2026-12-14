-- 清单读写。写入方在同一事务先持有用户消息锁，使版本顺序与提交顺序一致。

-- name: CreateChecklist :one
INSERT INTO checklists (user_id, title) VALUES ($1, $2) RETURNING id;

-- name: GetChecklist :one
SELECT snapshot::jsonb FROM checklist_snapshots WHERE user_id = $1 AND id = $2;

-- name: ListChecklists :many
-- 先按索引取一页，再统计当前页条目。
SELECT jsonb_build_object('id', c.id, 'title', c.title, 'total', count(i.id),
    'completed', count(i.id) FILTER (WHERE i.checked), 'version', c.version)::jsonb AS summary
FROM (SELECT * FROM checklists WHERE user_id = $1 AND version < sqlc.arg(before_version)::bigint
      ORDER BY version DESC LIMIT 20) c
LEFT JOIN checklist_items i ON i.checklist_id = c.id
GROUP BY c.id, c.title, c.version ORDER BY c.version DESC;

-- name: ChecklistSize :one
SELECT (SELECT count(*) FROM checklist_items i WHERE i.checklist_id = c.id)::bigint AS size
FROM checklists c WHERE c.user_id = $1 AND c.id = $2;

-- name: AddChecklistItems :exec
INSERT INTO checklist_items (checklist_id, content, position)
SELECT sqlc.arg(checklist_id)::uuid, item.content,
    COALESCE((SELECT max(position) FROM checklist_items WHERE checklist_id = sqlc.arg(checklist_id)), 0) + item.ordinality
FROM unnest(sqlc.arg(contents)::text[]) WITH ORDINALITY AS item(content, ordinality);

-- name: UpdateChecklistItem :execrows
UPDATE checklist_items SET content = COALESCE(sqlc.narg(content)::text, content),
    checked_at = CASE WHEN sqlc.narg(checked)::boolean IS NULL OR sqlc.narg(checked) = checked THEN checked_at
                      WHEN sqlc.narg(checked) THEN clock_timestamp() ELSE NULL END,
    checked = COALESCE(sqlc.narg(checked), checked)
WHERE checklist_items.checklist_id = $1 AND checklist_items.id = $2
    AND EXISTS (SELECT 1 FROM checklists c WHERE c.id = $1 AND c.user_id = sqlc.arg(user_id));

-- name: RemoveChecklistItem :execrows
DELETE FROM checklist_items
WHERE checklist_items.checklist_id = $1 AND checklist_items.id = $2
    AND EXISTS (SELECT 1 FROM checklists c WHERE c.id = $1 AND c.user_id = sqlc.arg(user_id));

-- name: AdvanceChecklist :exec
-- 用户再次勾选时解除旧请求的认领，防止它完成时误清除新状态。
UPDATE checklists SET version = nextval('checklist_versions'), updated_at = clock_timestamp(),
    pending_context = pending_context OR sqlc.arg(by_user)::boolean,
    context_step = CASE WHEN sqlc.arg(by_user) THEN NULL ELSE context_step END
WHERE id = $1;

-- name: ClaimChecklistUpdates :many
-- 只把最近三张待同步清单交给当前步骤，失败或中断后由下个步骤重新认领。
WITH claimed AS (
    UPDATE checklists SET context_step = sqlc.arg(step_id)::uuid
    WHERE checklists.id IN (SELECT c.id FROM checklists c WHERE c.user_id = sqlc.arg(user_id)
                 AND c.pending_context ORDER BY c.version DESC LIMIT 3)
    RETURNING id, version
)
SELECT s.snapshot::jsonb FROM claimed JOIN checklist_snapshots s ON s.id = claimed.id
ORDER BY claimed.version DESC;

-- name: AcknowledgeChecklistUpdates :exec
UPDATE checklists SET pending_context = false, context_step = NULL
WHERE user_id = $1 AND pending_context AND context_step = sqlc.arg(step_id)::uuid;
