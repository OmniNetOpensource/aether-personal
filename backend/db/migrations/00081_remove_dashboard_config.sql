-- 本迁移移除管理看板的全局运行参数、服务凭证与自定义模型供应商表，并将用户残留的自定义供应商模型选择重置为默认路由。

-- +goose Up
UPDATE user_model_settings
SET main_model = 'openrouter/free', main_context_length = NULL
WHERE main_model LIKE 'provider:%';

UPDATE user_model_settings
SET subagent_model = NULL, subagent_context_length = NULL
WHERE subagent_model LIKE 'provider:%';

DROP TABLE model_providers;
DROP TABLE service_settings;
DROP TABLE model_settings;

-- +goose Down
CREATE TABLE model_settings (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    singleton boolean NOT NULL DEFAULT true UNIQUE CHECK (singleton),
    main_model text NOT NULL CHECK (length(main_model) BETWEEN 1 AND 160),
    version bigint NOT NULL CHECK (version > 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by text NOT NULL,
    main_model_max_tokens integer CHECK (main_model_max_tokens > 0),
    main_context_length bigint CHECK (main_context_length > 0),
    subagent_model text CHECK (length(subagent_model) BETWEEN 1 AND 160),
    subagent_model_max_tokens integer CHECK (subagent_model_max_tokens > 0),
    subagent_context_length bigint CHECK (subagent_context_length > 0),
    hot_compact_at_tokens integer NOT NULL DEFAULT 60000 CHECK (hot_compact_at_tokens BETWEEN 1000 AND 2000000)
);

CREATE TABLE service_settings (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    service text NOT NULL UNIQUE CHECK (service IN ('openrouter', 'gemini', 'resend', 'serper', 'parallel', 'everyinfra', 'aliyun_fc')),
    api_key_ciphertext bytea,
    key_suffix text NOT NULL DEFAULT '' CHECK (length(key_suffix) <= 4),
    base_url text NOT NULL DEFAULT '',
    email_from text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE model_providers (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    name text NOT NULL UNIQUE CHECK (length(btrim(name)) BETWEEN 1 AND 64),
    protocol text NOT NULL CHECK (protocol IN ('openai', 'openai_responses', 'gemini', 'claude')),
    base_url text NOT NULL CHECK (length(base_url) BETWEEN 1 AND 2048),
    api_key_ciphertext bytea NOT NULL,
    key_suffix text NOT NULL DEFAULT '' CHECK (length(key_suffix) <= 4),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
