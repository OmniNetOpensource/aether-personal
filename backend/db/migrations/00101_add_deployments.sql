-- 本迁移新增全局生产发布记录表 deployments，供部署脚本在滚动验收通过后落库，并在管理看板运行时间线中展示重新发布标记。

-- +goose Up
CREATE TABLE deployments (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    revision text NOT NULL CHECK (revision ~ '^[a-f0-9]{40}$'),
    summary text NOT NULL DEFAULT '',
    deployed_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX deployments_deployed_at_idx
    ON deployments (deployed_at DESC, id DESC);

-- +goose Down
-- 按无删除规范（00097+）不执行表或索引删除，保留幂等空操作。
SELECT 1;
