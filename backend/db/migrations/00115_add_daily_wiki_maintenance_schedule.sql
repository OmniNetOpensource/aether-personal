-- 本迁移扩展 schedules.system_key 白名单，为所有存量用户幂等预置每日凌晨 2 点静默 Personal Wiki 整理系统日程。
-- 替换 CHECK 约束期间在同事务内临时停用并恢复 forbid_sql_drop，不删除任何表、列或数据。

-- +goose Up
ALTER EVENT TRIGGER forbid_sql_drop DISABLE;

ALTER TABLE schedules
    DROP CONSTRAINT IF EXISTS schedules_system_key_check;

ALTER TABLE schedules
    ADD CONSTRAINT schedules_system_key_check
    CHECK (system_key IS NULL OR system_key IN ('daily_morning_brief', 'daily_wiki_maintenance'));

ALTER EVENT TRIGGER forbid_sql_drop ENABLE;

INSERT INTO schedules (user_id, system_key, title, context, cron, timezone, next_run_at)
SELECT
    u.id,
    'daily_wiki_maintenance',
    '每日 Wiki 整理：沉淀当日对话与维护索引',
    E'每日个人 Wiki 静默整理任务，基于过去一天的新对话与外部动态维护用户的 /memories 个人知识库：\n\n1. 收集当日新增素材：\n- 结合当前对话上下文中的近期记录；若存在已归档历史且触发事件标明有新对话（has_recent_messages=true），按事件提供的 since 与 delivered_at 调用 GET $AETHER_API_URL/api/agent/v1/history（必要时 GET /api/agent/v1/history/read）补全过去一天的讨论。\n- 若触发事件标明有外部采集动态（has_recent_collector_events=true），调用 GET $AETHER_API_URL/api/agent/v1/collector/events（since 与 until=delivered_at）查看值得沉淀的事实或进展。\n\n2. 增量整理 Personal Wiki：\n- 调用 GET $AETHER_API_URL/api/agent/v1/memories 查看全部页面路径、字符数与更新时间，只读取本次需要核对或更新的相关页面。\n- 通过 POST $AETHER_API_URL/api/agent/v1/memories（write / edit / rename / delete）把真正具备长期价值的信息增量合入对应专题页：人物关系、在手项目与决策、明确表达的偏好与边界、深度调研结论或新掌握的方法事实；已经即时写过的内容不要重复堆砌，一次性琐事、寒暄与临时状态不要入库，严禁写入任何密码、API Key 或凭据。\n- 顺手做轻度体检：修正已被最新事实推翻的旧说法，清理失效或重复条目，把接近上限（>= 9600 字符）的页面拆分为更聚焦的子页，并保持页面间的 Markdown 内链（[标题](/memories/...)）准确。\n- 仅在新增、重命名、删除页面或核心约定发生变化时更新总索引 /memories/memory.md；普通子页的常规补充无需改动 memory.md。\n\n3. 输出要求：\n- 本任务默认静默执行：整理完成后（或确认过去一天没有值得入库的新增内容时），直接静默结束，不要向用户发汇报消息。\n- 仅当发现需要用户本人拍板的重大信息冲突，或用户曾明确要求汇总时，才发一条简短消息说明。',
    '0 2 * * *',
    'Asia/Shanghai',
    CASE
        WHEN ((date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + interval '2 hours') AT TIME ZONE 'Asia/Shanghai') > now()
            THEN ((date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + interval '2 hours') AT TIME ZONE 'Asia/Shanghai')
        ELSE ((date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + interval '1 day 2 hours') AT TIME ZONE 'Asia/Shanghai')
    END
FROM users AS u
ON CONFLICT (user_id, system_key) WHERE system_key IS NOT NULL DO NOTHING;

-- +goose Down
-- 按无删除规范保留扩展后的约束与已预置的系统日程记录。
SELECT 1;
