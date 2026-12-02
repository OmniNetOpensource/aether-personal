-- 本迁移更新聊天搜索正文提取函数，把用户写在引用上的批注纳入消息搜索索引，同时保持无批注历史记录的输出不变。

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION chat_message_text(content jsonb, role text) RETURNS text
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    extracted text := '';
    part jsonb;
    quote_comment text;
BEGIN
    IF role IN ('user', 'tool') AND jsonb_typeof(content -> 'parts') = 'array' THEN
        FOR part IN SELECT value FROM jsonb_array_elements(content -> 'parts') LOOP
            IF part ->> 'type' = 'text' THEN
                extracted := extracted || coalesce(part ->> 'text', '') || E'\n';
            ELSIF part ->> 'type' = 'quote' THEN
                extracted := extracted || coalesce(part -> 'quote' ->> 'text', '') || E'\n';
                quote_comment := coalesce(part -> 'quote' ->> 'comment', '');
                IF quote_comment <> '' THEN
                    extracted := extracted || quote_comment || E'\n';
                END IF;
            ELSIF part ->> 'type' = 'image' THEN
                extracted := extracted || coalesce(part -> 'image' ->> 'name', '') || E'\n';
            ELSIF part ->> 'type' = 'file' THEN
                extracted := extracted || coalesce(part -> 'file' ->> 'name', '') || E'\n';
            END IF;
        END LOOP;
    ELSIF role = 'user' THEN
        extracted := coalesce(content ->> 'user_text', CASE WHEN jsonb_typeof(content -> 'content') = 'string' THEN content ->> 'content' END, '');
    ELSIF role = 'assistant' THEN
        IF jsonb_typeof(content -> 'content') = 'string' THEN
            extracted := content ->> 'content';
        ELSIF jsonb_typeof(content -> 'content') = 'array' THEN
            FOR part IN SELECT value FROM jsonb_array_elements(content -> 'content') LOOP
                IF part ->> 'type' = 'text' THEN
                    extracted := extracted || coalesce(part ->> 'text', '');
                END IF;
            END LOOP;
        END IF;
    END IF;
    RETURN trim(extracted);
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION chat_message_text(content jsonb, role text) RETURNS text
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    extracted text := '';
    part jsonb;
BEGIN
    IF role IN ('user', 'tool') AND jsonb_typeof(content -> 'parts') = 'array' THEN
        FOR part IN SELECT value FROM jsonb_array_elements(content -> 'parts') LOOP
            IF part ->> 'type' = 'text' THEN
                extracted := extracted || coalesce(part ->> 'text', '') || E'\n';
            ELSIF part ->> 'type' = 'quote' THEN
                extracted := extracted || coalesce(part -> 'quote' ->> 'text', '') || E'\n';
            ELSIF part ->> 'type' = 'image' THEN
                extracted := extracted || coalesce(part -> 'image' ->> 'name', '') || E'\n';
            ELSIF part ->> 'type' = 'file' THEN
                extracted := extracted || coalesce(part -> 'file' ->> 'name', '') || E'\n';
            END IF;
        END LOOP;
    ELSIF role = 'user' THEN
        extracted := coalesce(content ->> 'user_text', CASE WHEN jsonb_typeof(content -> 'content') = 'string' THEN content ->> 'content' END, '');
    ELSIF role = 'assistant' THEN
        IF jsonb_typeof(content -> 'content') = 'string' THEN
            extracted := content ->> 'content';
        ELSIF jsonb_typeof(content -> 'content') = 'array' THEN
            FOR part IN SELECT value FROM jsonb_array_elements(content -> 'content') LOOP
                IF part ->> 'type' = 'text' THEN
                    extracted := extracted || coalesce(part ->> 'text', '');
                END IF;
            END LOOP;
        END IF;
    END IF;
    RETURN trim(extracted);
END $$;
-- +goose StatementEnd
