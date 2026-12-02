-- 移除进行中的主动 compact 与请求前容量保护，只保留回复后热压缩；删除不再使用的提醒阈值与步骤输入边界列。
-- +goose Up
ALTER TABLE model_settings
    DROP COLUMN compact_at_tokens;
ALTER TABLE steps
    DROP COLUMN input_sequence;

-- +goose Down
ALTER TABLE steps
    ADD COLUMN input_sequence bigint NOT NULL DEFAULT 0;
ALTER TABLE model_settings
    ADD COLUMN compact_at_tokens integer NOT NULL DEFAULT 100000
        CHECK (compact_at_tokens BETWEEN 1000 AND 2000000);
