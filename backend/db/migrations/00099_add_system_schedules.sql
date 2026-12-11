-- 本迁移为 schedules 引入系统级定时安排标识与活跃度检查索引，并为所有存量用户幂等预置每日早 8 点晨报安排。

-- +goose Up
ALTER TABLE schedules
    ADD COLUMN system_key text
    CHECK (system_key IS NULL OR system_key IN ('daily_morning_brief'));

CREATE UNIQUE INDEX schedules_user_system_key_idx
    ON schedules (user_id, system_key)
    WHERE system_key IS NOT NULL;

CREATE INDEX messages_user_visible_input_idx
    ON messages (user_id, created_at DESC)
    WHERE role = 'user' AND sender = 'user' AND visible;

INSERT INTO schedules (user_id, system_key, title, context, cron, timezone, next_run_at)
SELECT
    u.id,
    'daily_morning_brief',
    '每日晨报：昨日复盘与今日三件事',
    E'每日早间主动晨报，请在一条简洁、易读、可直接行动的消息中完成以下两部分：\n\n1. 昨日复盘：\n- 结合当前对话上下文中的昨日记录；若存在已归档历史且触发事件标明昨日有消息（has_recent_messages=true），按事件提供的 yesterday_start 与 today_start 调用 search_message（必要时 read_message）补全昨日讨论。\n- 若触发事件标明有外部采集动态（has_recent_collector_events=true），调用 search_collector_events（since=yesterday_start, until=delivered_at）查看昨日消息。\n- 按需读取 /memories/memory.md 及相关主题文件，把握用户在手项目与长期目标。\n- 提炼昨日真正推进的事、未收尾的卡点或遗留事项；只写有据可查的事实，不编造、不流水账。\n\n2. 今日最重要的三件事：\n- 若触发事件标明今天有其他定时安排（has_today_schedules=true），先调用 schedule(action="list") 核对今日日程与提醒。\n- 综合昨日遗留事项、今日安排、外部待响应消息与长期目标，排出今天最值得优先推进的三件事，逐项写明具体下一步动作与关键节点；若实际高优事项不足三件，如实列出即可，不凑数。\n\n表达要求：\n- 开头先用一两句纯文本直给核心判断或昨日结论（便于锁屏通知直接可读），像熟人早间简短同步，不要客套或鸡汤结尾。\n- 今日三件事适合结构化展示时可配合 openui（如 Steps / Card），不要在正文与卡片里重复写两遍。',
    '0 8 * * *',
    'Asia/Shanghai',
    CASE
        WHEN ((date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + interval '8 hours') AT TIME ZONE 'Asia/Shanghai') > now()
            THEN ((date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + interval '8 hours') AT TIME ZONE 'Asia/Shanghai')
        ELSE ((date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + interval '1 day 8 hours') AT TIME ZONE 'Asia/Shanghai')
    END
FROM users AS u
ON CONFLICT (user_id, system_key) WHERE system_key IS NOT NULL DO NOTHING;

-- +goose Down
-- 按无删除规范（00097+）不执行列或索引删除，保留幂等空操作。
SELECT 1;
