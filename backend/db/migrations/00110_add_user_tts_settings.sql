-- 本迁移为 user_model_settings 增加个人朗读模型列 tts_model 与音色列 tts_voice，默认走 OpenRouter 的 google/gemini-3.8-flash-lite-tts 与 Kore 音色，并自动回填存量账号。

-- +goose Up
ALTER TABLE user_model_settings
    ADD COLUMN tts_model text NOT NULL DEFAULT 'google/gemini-3.8-flash-lite-tts'
        CHECK (length(tts_model) BETWEEN 1 AND 256),
    ADD COLUMN tts_voice text NOT NULL DEFAULT 'Kore'
        CHECK (length(tts_voice) BETWEEN 1 AND 128);

-- +goose Down
-- 按无删除规范（00097+）保留已添加的朗读配置列。
SELECT 1;
