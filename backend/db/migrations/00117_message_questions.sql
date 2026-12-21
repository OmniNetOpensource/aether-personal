-- 本迁移为 OpenUI Question 建立独立的 message_questions 表：支持单条消息内多题并存、独立回答或跳过，不再受 form_requests 单待办约束。

-- +goose Up
CREATE TABLE message_questions (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    message_id uuid NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    title text NOT NULL,
    status text NOT NULL CHECK (status IN ('active', 'answered', 'skipped')),
    answer text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    answered_at timestamptz,
    UNIQUE (message_id, position)
);

CREATE INDEX message_questions_user_message_idx
    ON message_questions (user_id, message_id, position);

-- 问题回答或跳过后推进所属消息的变更游标，触发 WebSocket 向该用户所有在线端推送最新状态。
-- +goose StatementBegin
CREATE FUNCTION notify_question_message_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE messages SET chat_updated_sequence = nextval('message_sequence')
    WHERE id = NEW.message_id AND user_id = NEW.user_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER question_message_changed AFTER UPDATE OF status ON message_questions
    FOR EACH ROW WHEN (OLD.status <> NEW.status)
    EXECUTE FUNCTION notify_question_message_change();

-- +goose Down
-- 保留已经登记的问答记录与聊天历史。
SELECT 1;
