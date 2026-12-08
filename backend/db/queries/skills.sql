-- 本文件保存用户个人 Skills 与内置 Skill 停用偏好查询，供 Agent 请求前索引拼装、skill 工具与前端管理接口共用。

-- name: LockUserSkills :exec
-- 事务内持有，提交时释放：串行化同一用户来自 Agent 工具与前端接口的 Skills 修改。
SELECT pg_advisory_xact_lock(hashtextextended('skills:' || sqlc.arg(user_id)::uuid::text, 0));

-- name: ListEnabledUserSkillIndex :many
-- 仅返回启用个人 Skill 的轻量元数据，避免请求前拼装系统提示词时扫描大段 content 正文。
SELECT slug, name, description
FROM user_skills
WHERE user_id = $1 AND enabled = true
ORDER BY slug;

-- name: ListDisabledBuiltinSkills :many
SELECT slug
FROM user_disabled_builtin_skills
WHERE user_id = $1
ORDER BY slug;

-- name: ListUserSkillSummaries :many
SELECT id, slug, name, description, enabled, created_at, updated_at
FROM user_skills
WHERE user_id = $1
ORDER BY slug;

-- name: GetUserSkill :one
SELECT id, user_id, slug, name, description, content, enabled, created_at, updated_at
FROM user_skills
WHERE user_id = $1 AND slug = $2;

-- name: CreateUserSkill :one
INSERT INTO user_skills (user_id, slug, name, description, content, enabled)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, user_id, slug, name, description, content, enabled, created_at, updated_at;

-- name: UpdateUserSkill :one
UPDATE user_skills
SET name = $3, description = $4, content = $5, enabled = $6, updated_at = now()
WHERE user_id = $1 AND slug = $2
RETURNING id, user_id, slug, name, description, content, enabled, created_at, updated_at;

-- name: DeleteUserSkill :execrows
DELETE FROM user_skills
WHERE user_id = $1 AND slug = $2;

-- name: DisableBuiltinSkill :exec
INSERT INTO user_disabled_builtin_skills (user_id, slug)
VALUES ($1, $2)
ON CONFLICT (user_id, slug) DO NOTHING;

-- name: EnableBuiltinSkill :exec
DELETE FROM user_disabled_builtin_skills
WHERE user_id = $1 AND slug = $2;
