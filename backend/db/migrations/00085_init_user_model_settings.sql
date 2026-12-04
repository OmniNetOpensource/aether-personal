-- 本迁移为尚无个人模型记录的存量用户补写默认 Gemini 模型配置，并移除不再由前端维护的容量与版本号列。

-- +goose Up
INSERT INTO user_model_settings (user_id, main_model, subagent_model, version)
SELECT u.id, 'gemini:gemini-4-neon', 'gemini:gemini-4-hydrogen', 1
FROM users u
ON CONFLICT (user_id) DO NOTHING;

ALTER TABLE user_model_settings
    DROP COLUMN main_context_length,
    DROP COLUMN subagent_context_length,
    DROP COLUMN version;

-- +goose Down
ALTER TABLE user_model_settings
    ADD COLUMN main_context_length bigint CHECK (main_context_length > 0),
    ADD COLUMN subagent_context_length bigint CHECK (subagent_context_length > 0),
    ADD COLUMN version bigint NOT NULL DEFAULT 1 CHECK (version > 0);

ALTER TABLE user_model_settings ALTER COLUMN version DROP DEFAULT;
