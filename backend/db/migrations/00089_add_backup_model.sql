-- 本迁移为 user_model_settings 增加可空的个人备用模型列 backup_model，默认值为 openrouter/free，并同步回填存量账号。

-- +goose Up
ALTER TABLE user_model_settings
    ADD COLUMN backup_model text DEFAULT 'openrouter/free'
    CHECK (length(backup_model) BETWEEN 1 AND 256);

-- +goose Down
ALTER TABLE user_model_settings
    DROP COLUMN backup_model;
