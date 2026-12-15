-- 本文件读取和初始化账号个人模型选择；每个账号创建时写入默认主对话、备用与朗读模型配置，后续按需直接在数据库中调整。

-- name: GetUserModelSettings :one
SELECT main_model, backup_model, tts_model, tts_voice
FROM user_model_settings
WHERE user_id = $1;

-- name: InitUserModelSettings :exec
INSERT INTO user_model_settings (user_id, main_model, backup_model, tts_model, tts_voice)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id) DO NOTHING;
