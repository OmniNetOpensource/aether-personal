-- 本迁移恢复用户私有虚拟记忆文件表 memory_files，仅支撑主代理与采集分流的读写记忆，不恢复远程 MCP/OAuth 表。

-- +goose Up
CREATE TABLE IF NOT EXISTS memory_files (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path text NOT NULL CHECK (starts_with(path, '/memories/') AND path <> '/memories/'),
    content text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, path)
);

-- +goose Down
-- 按无删除规范不执行任何删表或清数据操作，保留表结构以防数据丢失。
SELECT 1;
