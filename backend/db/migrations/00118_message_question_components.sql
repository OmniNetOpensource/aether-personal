-- 本迁移扩展 message_questions 表以统一承载 Question、Choice、MultiChoice 与 QuickReply 四类独立问答组件。

-- +goose Up
ALTER TABLE message_questions
    ADD COLUMN component text NOT NULL DEFAULT 'Question'
        CHECK (component IN ('Question', 'Choice', 'MultiChoice', 'QuickReply')),
    ADD COLUMN description text NOT NULL DEFAULT '',
    ADD COLUMN submit_label text NOT NULL DEFAULT '',
    ADD COLUMN fields jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
-- 保留已登记的问答记录与字段定义。
SELECT 1;
