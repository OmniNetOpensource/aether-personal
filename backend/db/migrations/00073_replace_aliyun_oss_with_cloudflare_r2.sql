-- +goose Up
DELETE FROM service_settings WHERE service = 'aliyun_oss';
ALTER TABLE service_settings DROP CONSTRAINT service_settings_service_check;
ALTER TABLE service_settings ADD CONSTRAINT service_settings_service_check
    CHECK (service IN ('openrouter','resend','serper','parallel','everyinfra','cloudflare_r2','aliyun_fc'));

-- +goose Down
DELETE FROM service_settings WHERE service = 'cloudflare_r2';
ALTER TABLE service_settings DROP CONSTRAINT service_settings_service_check;
ALTER TABLE service_settings ADD CONSTRAINT service_settings_service_check
    CHECK (service IN ('openrouter','resend','serper','parallel','everyinfra','aliyun_oss','aliyun_fc'));
