-- 本文件创建用户个人 Skills 与内置 Skill 停用偏好表：Skill 文本保存在 PostgreSQL 中，不依赖沙箱文件系统。
-- +goose Up
CREATE TABLE user_skills (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    slug text NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(slug) <= 64),
    name text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 80),
    description text NOT NULL CHECK (btrim(description) <> '' AND char_length(description) <= 300),
    content text NOT NULL CHECK (btrim(content) <> '' AND char_length(content) <= 16000),
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, slug)
);

CREATE TABLE user_disabled_builtin_skills (
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    slug text NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(slug) <= 64),
    disabled_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, slug)
);

-- +goose Down
DROP TABLE user_disabled_builtin_skills;
DROP TABLE user_skills;
