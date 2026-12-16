-- 新登录请求关联发起它的助手消息，升级前的独立请求仍可从抽屉完成。

-- +goose Up
ALTER TABLE credential_requests
    ADD COLUMN message_id uuid REFERENCES messages(id) ON DELETE CASCADE;

CREATE UNIQUE INDEX credential_requests_message_idx ON credential_requests (message_id) WHERE message_id IS NOT NULL;

-- 与普通交互共用消息变更游标，其他设备也能收到登录请求的终态。
CREATE TRIGGER credential_message_changed AFTER UPDATE OF status ON credential_requests
    FOR EACH ROW WHEN (NEW.message_id IS NOT NULL AND OLD.status <> NEW.status)
    EXECUTE FUNCTION notify_form_message_change();

-- +goose Down
-- 保留已经登记的请求和聊天历史。
SELECT 1;
