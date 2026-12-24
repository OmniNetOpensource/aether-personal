-- 记录普通表单提交后的脱敏展示摘要，供历史折叠回执展开时直接回看。

-- +goose Up
ALTER TABLE form_requests ADD COLUMN IF NOT EXISTS summary text NOT NULL DEFAULT '';

-- +goose Down
-- 回退应用时保留已保存的脱敏摘要，旧版本忽略该列。
SELECT 1;
