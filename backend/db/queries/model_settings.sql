-- 本文件读取和初始化账号个人模型选择；每个账号创建时写入默认主对话模型与备用模型，后续按需直接在数据库中调整。

-- name: GetUserModelSettings :one
SELECT main_model, backup_model
FROM user_model_settings
WHERE user_id = $1;

-- name: InitUserModelSettings :exec
INSERT INTO user_model_settings (user_id, main_model, backup_model)
VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO NOTHING;
