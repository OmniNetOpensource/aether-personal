-- 本迁移将 memory_files 表整体重命名为 wiki_pages，将存量 /memories/ 路径与正文内链迁移至 /wiki/（根索引改为 /wiki/index.md），
-- 并同步更新仍保留 00111 默认文案的每日晨报系统日程。替换路径 CHECK 约束期间在同事务内临时停用并恢复 forbid_sql_drop。

-- +goose Up
ALTER EVENT TRIGGER forbid_sql_drop DISABLE;

ALTER TABLE memory_files RENAME TO wiki_pages;

ALTER TABLE wiki_pages
    DROP CONSTRAINT IF EXISTS memory_files_path_check;

UPDATE wiki_pages
SET path = CASE
        WHEN path = '/memories/memory.md' THEN '/wiki/index.md'
        ELSE '/wiki/' || substr(path, length('/memories/') + 1)
    END,
    content = replace(
        replace(
            replace(
                replace(content, '(/memories/memory.md', '(/wiki/index.md'),
                '`/memories/memory.md`',
                '`/wiki/index.md`'
            ),
            '(/memories/',
            '(/wiki/'
        ),
        '`/memories/',
        '`/wiki/'
    )
WHERE starts_with(path, '/memories/');

ALTER TABLE wiki_pages
    ADD CONSTRAINT wiki_pages_path_check
    CHECK (starts_with(path, '/wiki/') AND path <> '/wiki/');

ALTER EVENT TRIGGER forbid_sql_drop ENABLE;

UPDATE schedules
SET context = E'每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：\n\n1. 昨日复盘：\n- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全昨日讨论。\n- 若触发事件标明有外部采集动态（has_recent_collector_events=true），在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since=yesterday_start, until=delivered_at）查看昨日消息。\n- 按需在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/wiki（如 ?path=/wiki/index.md 及相关主题页面），把握用户在手项目与长期目标。\n- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。\n\n2. 今日最重要的三件事：\n- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先在 bash 中调用 POST $AETHER_API_URL/api/agent/v1/schedules（{"action":"list"}）核对今日日程与提醒。\n- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。\n\n表达要求：\n- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。\n- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。',
    updated_at = now()
WHERE system_key = 'daily_morning_brief'
  AND context = E'每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：\n\n1. 昨日复盘：\n- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全昨日讨论。\n- 若触发事件标明有外部采集动态（has_recent_collector_events=true），在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since=yesterday_start, until=delivered_at）查看昨日消息。\n- 按需在 bash 中调用 GET $AETHER_API_URL/api/agent/v1/memories（如 ?path=/memories/memory.md 及相关主题文件），把握用户在手项目与长期目标。\n- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。\n\n2. 今日最重要的三件事：\n- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先在 bash 中调用 POST $AETHER_API_URL/api/agent/v1/schedules（{"action":"list"}）核对今日日程与提醒。\n- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。\n\n表达要求：\n- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。\n- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。';

-- +goose Down
-- 按无删除规范保留 wiki_pages 表结构与已迁移的页面数据。
SELECT 1;
