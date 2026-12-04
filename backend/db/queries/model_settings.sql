-- 本文件读取和初始化账号个人模型选择；每个账号创建时写入默认模型，后续按需直接在数据库中调整。

-- name: GetUserModelSettings :one
SELECT main_model, subagent_model
FROM user_model_settings
WHERE user_id = $1;

-- name: InitUserModelSettings :exec
INSERT INTO user_model_settings (user_id, main_model, subagent_model)
VALUES ($1, $2, NULLIF(sqlc.arg(subagent_model)::text, ''))
ON CONFLICT (user_id) DO NOTHING;
