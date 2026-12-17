-- 本迁移新建 wiki_pages 表并从 memory_files 复制存量数据（/memories/memory.md -> /wiki/index.md、/memories/* -> /wiki/* 并改写正文内链），
-- 保留只读 memory_files 表以确保滚动发版期间旧实例无缝兼容、随时可回滚且不执行任何 DROP 操作；同时更新仍保留 00111 默认文案的每日晨报。

-- +goose Up
CREATE TABLE IF NOT EXISTS wiki_pages (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path text NOT NULL CHECK (starts_with(path, '/wiki/') AND path <> '/wiki/'),
    content text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, path)
);

WITH conflicts AS (
    SELECT m1.user_id, m2.id AS old_index_id
    FROM memory_files AS m1
    JOIN memory_files AS m2
      ON m2.user_id = m1.user_id
    WHERE m1.path = '/memories/memory.md'
      AND m2.path = '/memories/index.md'
),
mapped AS (
    SELECT
        mf.id,
        mf.user_id,
        CASE
            WHEN mf.path = '/memories/memory.md' THEN '/wiki/index.md'
            WHEN mf.path = '/memories/index.md' AND c.user_id IS NOT NULL
                THEN '/wiki/.migrated-index-' || mf.id::text || '.md'
            ELSE '/wiki/' || substr(mf.path, length('/memories/') + 1)
        END AS new_path,
        replace(
            replace(
                replace(
                    replace(
                        CASE
                            WHEN c.user_id IS NOT NULL THEN replace(
                                replace(
                                    mf.content,
                                    '(/memories/index.md',
                                    '(/wiki/.migrated-index-' || c.old_index_id::text || '.md'
                                ),
                                '`/memories/index.md`',
                                '`/wiki/.migrated-index-' || c.old_index_id::text || '.md`'
                            )
                            ELSE mf.content
                        END,
                        '(/memories/memory.md',
                        '(/wiki/index.md'
                    ),
                    '`/memories/memory.md`',
                    '`/wiki/index.md`'
                ),
                '(/memories/',
                '(/wiki/'
            ),
            '`/memories/',
            '`/wiki/'
        ) AS new_content,
        mf.updated_at
    FROM memory_files AS mf
    LEFT JOIN conflicts AS c ON c.user_id = mf.user_id
    WHERE starts_with(mf.path, '/memories/')
)
INSERT INTO wiki_pages (id, user_id, path, content, updated_at)
SELECT id, user_id, new_path, new_content, updated_at
FROM mapped
ON CONFLICT (user_id, path) DO NOTHING;

UPDATE schedules
SET context = E'每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：\n\n1. 昨日复盘：\n- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全昨日讨论。\n- 若触发事件标明有外部采集动态（has_recent_collector_events=true），在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since=yesterday_start, until=delivered_at）查看昨日消息。\n- 按需在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/wiki（如 ?path=/wiki/index.md 及相关主题页面），把握用户在手项目与长期目标。\n- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。\n\n2. 今日最重要的三件事：\n- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先在 bash 中调用 POST $AETHER_API_URL/api/agent/v1/schedules（{"action":"list"}）核对今日日程与提醒。\n- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。\n\n表达要求：\n- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。\n- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。',
    updated_at = now()
WHERE system_key = 'daily_morning_brief'
  AND context = E'每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：\n\n1. 昨日复盘：\n- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全昨日讨论。\n- 若触发事件标明有外部采集动态（has_recent_collector_events=true），在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since=yesterday_start, until=delivered_at）查看昨日消息。\n- 按需在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/memories（如 ?path=/memories/memory.md 及相关主题文件），把握用户在手项目与长期目标。\n- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。\n\n2. 今日最重要的三件事：\n- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先在 bash 中调用 POST $AETHER_API_URL/api/agent/v1/schedules（{"action":"list"}）核对今日日程与提醒。\n- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。\n\n表达要求：\n- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。\n- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。';

-- +goose Down
-- 按无删除规范保留 wiki_pages 表结构与已迁移的页面数据。
SELECT 1;
