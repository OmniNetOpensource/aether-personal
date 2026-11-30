-- +goose Up
ALTER TABLE service_settings DROP CONSTRAINT service_settings_service_check;
ALTER TABLE service_settings ADD CONSTRAINT service_settings_service_check
    CHECK (service IN ('openrouter', 'gemini', 'resend', 'serper', 'parallel', 'everyinfra', 'cloudflare_r2', 'aliyun_fc'));

-- +goose Down
DELETE FROM service_settings WHERE service = 'gemini';

UPDATE user_model_settings
SET main_model = 'openrouter/free', main_context_length = NULL
WHERE main_model LIKE 'gemini:%';

UPDATE user_model_settings
SET subagent_model = NULL, subagent_context_length = NULL
WHERE subagent_model LIKE 'gemini:%';

UPDATE model_settings
SET main_model = 'openrouter/free'
WHERE main_model LIKE 'gemini:%';

UPDATE model_settings
SET subagent_model = NULL
WHERE subagent_model LIKE 'gemini:%';

ALTER TABLE service_settings DROP CONSTRAINT service_settings_service_check;
ALTER TABLE service_settings ADD CONSTRAINT service_settings_service_check
    CHECK (service IN ('openrouter', 'resend', 'serper', 'parallel', 'everyinfra', 'cloudflare_r2', 'aliyun_fc'));
