-- +goose Up
DELETE FROM service_settings WHERE service = 'cloudflare_r2';
ALTER TABLE service_settings DROP CONSTRAINT service_settings_service_check;
ALTER TABLE service_settings ADD CONSTRAINT service_settings_service_check
    CHECK (service IN ('openrouter', 'gemini', 'resend', 'serper', 'parallel', 'everyinfra', 'aliyun_fc'));

-- +goose Down
ALTER TABLE service_settings DROP CONSTRAINT service_settings_service_check;
ALTER TABLE service_settings ADD CONSTRAINT service_settings_service_check
    CHECK (service IN ('openrouter', 'gemini', 'resend', 'serper', 'parallel', 'everyinfra', 'cloudflare_r2', 'aliyun_fc'));
