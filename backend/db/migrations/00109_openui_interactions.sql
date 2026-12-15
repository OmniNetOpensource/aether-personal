-- 交互请求与发出它的助手消息一一对应。原有抽屉请求没有关联消息，仍可正常处理。

-- +goose Up
ALTER TABLE form_requests
    ADD COLUMN message_id uuid REFERENCES messages(id) ON DELETE CASCADE,
    ADD COLUMN component text NOT NULL DEFAULT 'Form'
        CHECK (component IN ('Form', 'Question', 'Choice', 'MultiChoice', 'Confirm', 'QuickReply'));

CREATE UNIQUE INDEX form_requests_message_idx ON form_requests (message_id) WHERE message_id IS NOT NULL;

-- 提交、取消和取代都需要重推原消息。只推进聊天变更游标，不改变消息位置或模型上下文。
-- +goose StatementBegin
CREATE FUNCTION notify_form_message_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE messages SET chat_updated_sequence = nextval('message_sequence')
    WHERE id = NEW.message_id AND user_id = NEW.user_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER form_message_changed AFTER UPDATE OF status ON form_requests
    FOR EACH ROW WHEN (NEW.message_id IS NOT NULL AND OLD.status <> NEW.status)
    EXECUTE FUNCTION notify_form_message_change();

-- +goose Down
-- 保留已经登记的请求和聊天历史。
SELECT 1;
