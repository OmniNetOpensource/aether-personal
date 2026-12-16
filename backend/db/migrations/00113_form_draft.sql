-- 每张待填表单只保留用户最后一次手动暂存的内容。

-- +goose Up
ALTER TABLE form_requests ADD COLUMN IF NOT EXISTS draft jsonb;

-- +goose Down
-- 回退应用时保留已暂存的数据，旧版本忽略该列。
SELECT 1;
