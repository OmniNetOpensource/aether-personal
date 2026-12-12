-- 本迁移将所有存量账号的默认主对话模型统一更新为 ChatGPT 订阅渠道的 chatgpt:gpt-6.3-astra。

-- +goose Up
UPDATE user_model_settings
SET main_model = 'chatgpt:gpt-6.3-astra'
WHERE main_model <> 'chatgpt:gpt-6.3-astra';

-- +goose Down
-- 按无删除规范（00097+）不回滚存量账号模型配置，保留幂等空操作。
SELECT 1;
