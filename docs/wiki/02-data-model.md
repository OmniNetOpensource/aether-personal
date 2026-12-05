# 02 数据模型

用户原话：

> 任何消息列表，本质上都是一个 agent 的上下文列表。用户的是 main。（2026-11-02 起系统只有 Main，本页按现状更新。）

因此：

- 每个用户的 Main 拥有一份消息列表。用户没有独立列表，用户与 Main 的对话就是 Main 的列表，聊天界面读取 Main 的列表。
- 不建 `agents` 表：Main 由 `user_id` 确定。
- 消息与模型上下文存在同一张 `messages` 表中，用户发来的消息写入 Main 的列表并记录发送方。

设计时参考了 Letta（archive 分支）的 `messages` / `steps` 设计，以及 OpenAI Agents SDK、Google ADK 的会话消息表。

## 表关系

```mermaid
erDiagram
    users ||--o{ sessions : "登录"
    users ||--o| user_model_settings : "个人模型选择"
    users ||--o{ messages : "拥有"
    users ||--o{ memory_files : "记忆根文档与主题文件"
    users ||--o{ schedules : "定时任务"
    users ||--o{ collector_tokens : "采集令牌"
    users ||--o{ collector_events : "外部采集事件"
    users ||--o{ user_credentials : "加密站点凭据"
    users ||--o{ credential_requests : "待填凭据抽屉请求"
    users ||--o{ steps : "产生"
    steps ||--o{ messages : "step_id：模型输出"
```

当前表及各自用途如下：

| 表 | 用途 | 状态 |
| --- | --- | --- |
| `users` | 用户；每个用户即一个长期 Main | `已实现` |
| `messages` | 每个用户唯一 Main 的对话与工具上下文列表 | `已实现` |
| `memory_files` | 用户私有 `/memories` 文本文件，包含 `memory.md` 根和详细主题 | `开发中` |
| `schedules` | 定时任务：标题、到点交给 Main 的上下文、可空的 `cron` 与 `timezone`（同时为空即一次性）和下次触发时间，见 [10](10-schedules.md) | `开发中` |
| `collector_tokens` | 外部消息采集器专用的 Bearer 令牌 SHA-256 哈希、名称与最后上报时间（`00079`），见 [10](10-schedules.md#外部消息采集与每日汇总2026-12-03) | `开发中` |
| `collector_events` | 通用多源外部采集事件流（来源、应用、群/会话、正文、时间与 `pending`/`delivered` 状态，按 `(user_id, source, external_id)` 幂等去重，`00079`），见 [10](10-schedules.md#外部消息采集与每日汇总2026-12-03) | `开发中` |
| `sandbox_workspaces` | 用户与独立 AgenticFS 工作区的绑定及加密的当前实例令牌/流量令牌，见 [07](07-sandbox.md) | `已实现` |
| `user_credentials` | 用户加密保存的第三方站点登录凭据（归一化站点标识、展示名、账号名与 AES-GCM 密码密文，`00082`），见 [07](07-sandbox.md#站点凭据抽屉与旁路代填2026-12-04) | `已实现` |
| `credential_requests` | Agent 按需唤起输入框上方凭据抽屉的持久化请求（每用户至多一条 `pending`，`00082`），见 [07](07-sandbox.md#站点凭据抽屉与旁路代填2026-12-04) | `已实现` |
| `steps` | 逻辑执行步骤，包含模型回复与工具执行 | `已实现` |
| `sessions` | 登录令牌，见 [03 认证](03-auth.md#表结构) | `已实现` |
| `oauth_clients` | 远程记忆 MCP 动态注册（DCR）的第三方 OAuth 客户端（`00067`），见 [03 认证](03-auth.md#远程记忆-mcp-oauth-212026-11-25) | `已实现` |
| `oauth_authorization_codes` | 5 分钟有效、单次消费的 PKCE 授权码哈希（`00067`） | `已实现` |
| `oauth_tokens` | 外部 MCP 客户端访问 `/mcp/memory` 的访问/刷新令牌哈希与最近使用时间（`00067`） | `已实现` |
| `user_model_settings` | 每个账号的 Main 模型配置（`00057` 引入，`00085`、`00086` 精简为 `(user_id, main_model)`） | `已实现` |
| `model_settings` | 全局热压缩触发线（`00076` 移除 `compact_at_tokens`）。旧版全局模型列保留供回滚 | `已实现` |
| `model_providers` | 管理看板配置的自定义模型供应商名称、协议（`openai` / `openai_responses` / `gemini` / `claude`）、Base URL 与加密 API Key（`00071`、`00072`） | `已实现` |
| `chatgpt_oauth` | 单行部署级 Sign in with ChatGPT 凭据：持久化 `host_id`、动态签发 `client_id`、账号展示信息与 AES-GCM 加密的访问/刷新令牌（`00072`） | `已实现` |
| `chatgpt_oauth_flows` | 15 分钟有效、单次原子消费的 ChatGPT OAuth 临时授权流（`state` 哈希、加密 PKCE `code_verifier`、`nonce`），供多容器跨实例完成回环回调（`00072`） | `已实现` |
| `service_settings` | 看板管理的服务凭证密文、Key 后缀、渠道地址、邮件发件人、OSS 配置与更新时间；清除 Key 保留记录 | `开发中` |

## 通用规则

- **主键**使用 UUID v7（PostgreSQL 18 的 `uuidv7()`）：按时间递增，可直接用于排序。
- **固定取值的字段**（如 `status`、`role`、`sender`）使用 `text` 加 `CHECK` 约束，不使用 PostgreSQL 枚举类型：取值仍在演变，`CHECK` 约束增删改名都容易；Go 代码中自行定义对应常量。
- **不建 `runs` 表**：Main 可能持续运行，“一轮”的边界不清晰。执行轨迹直接按 `messages.sequence` 查看，失败原因记在 `steps` 或工具结果消息中；按用户串行处理由 Redis 临时租约与 `users.main_lease_epoch` 栅栏代数跨实例保证，重启或交接依据最新一条消息和未得到结果的工具调用判断（见 [05](05-main-runtime.md#对等多实例调度与停机交接2026-11-11)）。

## 各表字段

### `users`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uuid | 主键 |
| `email` | text | 登录邮箱，唯一 |
| `main_failed_through_sequence` | bigint | Main 上次运行失败时的最大消息序号；最新消息不超过它时不再自动重试，空表示没有失败停住（`00026`） |
| `main_lease_epoch` | bigint | 单调递增的 Main 执行代数（默认 0，`00052`）；每次实例抢占用户租约后原子递增，Runner 所有写库事务核对该代数防止跨实例脑裂覆盖 |
| `created_at` | timestamptz | 注册时间 |

### `subagents`（已于 2026-12-05 移除）

2026-11-02 曾由 `00025` 删除早期原型；2026-11-12 由 `00055_add_subagents` 重新引入；2026-12-03 由 `00080_subagent_sync_delegate` 演进为同步子代理载体；**2026-12-05 由 `00086_remove_subagents.sql` 再次整体删除**，清理 `messages` / `steps` 中 `subagent_id IS NOT NULL` 的子代理内部记录，删除 `subagents` 表、各表 `subagent_id` 列及 `user_model_settings.subagent_model`，回归单一 Main Agent 架构（详见 [05 单一 Agent 结构](05-main-runtime.md#单一-agent-结构2026-12-05-移除-subagent)）。以下字段说明留作历史记录：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uuid | 主键，默认 `uuidv7()` |
| `user_id` | uuid | 所属用户，级联删除 |
| `parent_step_id` | uuid | 发起本次 `delegate_research` 的 Main `steps.id`（`00080`，级联删除，老历史记录为空） |
| `tool_call_id` | text | 该次工具调用编号（`00080`，与 `parent_step_id` 同为空或同为非空并建部分唯一索引，用于崩溃/切机后断点续跑与结果复用） |
| `title` | text | 看板展示短标题（1–200 字符，由 `question` 首行自动截取） |
| `status` | text | `running`、`completed`、`failed`（`cancelled` 保留兼容历史记录）；与 `finished_at IS NULL` 一致 |
| `lease_epoch` | bigint | 单调递增的子助手执行代数，续跑时递增以挡掉未退出旧实例的写入 |
| `output` | text | 正常完成时保存的最终调研答案，直接作为工具结果返给 Main |
| `error` | text | 失败或 5 分钟超时原因 |
| `started_at`、`finished_at` | timestamptz | 创建启动时间与结束时间 |

`messages` 与 `steps` 均包含可空外键 `subagent_id`（为空归属 Main，非空归属对应 Subagent）；`messages` 带 `CHECK (subagent_id IS NULL OR NOT visible)` 约束确保子代理内部消息不进入聊天流。

### `messages`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uuid | 主键，由数据库生成；`read_message` 使用的 ID，也用作推送位置与翻页位置 |
| `user_id` | uuid | 所属用户 |
| `sequence` | bigint | 全局递增序号，用于排序；插入时分配、不能为空（2026-11-02 起，原先为空表示待读） |
| `role` | text | `user` / `assistant` / `tool`（2026-11-02 由 `00021` 去掉 `system`） |
| `visible` | boolean | 是否显示在用户聊天中；真人发给 Main 的消息与 Main 助手消息为 true，指令、运行时提醒、工具回执与摘要为 false（`00021`） |
| `content` | jsonb | 按 OpenRouter 格式保存的内容；普通请求组装时直接使用原文，只删前端展示字段，第一条由代码常量的不可见 user 指令注入、不落库 |
| `sender` | text | 别人发来的消息填发送方：`user` / `main` / `system`；否则为空 |
| `step_id` | uuid | 模型输出的消息指向产生它的那次请求；工具结果和别人发来的消息为空 |
| `client_message_id` | uuid | App 生成，同一用户下唯一，只用于识别重发（见 [04 消息与实时通信](04-messaging.md#消息-id-与重发)） |
| `is_summary` | boolean | 是否为压缩摘要，默认 false |
| `summary_through_sequence` | bigint | 摘要覆盖到的原始消息位置；仅摘要非空 |
| `search_text` | text | 从 `content` 提取的纯文本（`00020`，触发器维护），供关键词搜索与 `read_message` 共用 |
| `created_at` | timestamptz | 写入（到达）时间 |

用户多模态消息继续使用 `messages.content` JSONB，不新增图片二进制列。`content` 保存模型所需的文本与 OSS 图片引用，附带的 `parts` 保存按用户编辑顺序排列的文字、引用位置和图片元信息；`user_text` 用于回显原始正文。图片本体在私有 OSS Bucket，预览签名只在向前端发出时生成。图片读取为 base64 发生在模型渠道适配前，详见 [04](04-messaging.md#引用图片与多模态输入框)。

### `tasks`（已于 2026-11-13 移除）

`tasks` 表及历史关联表 `task_messages`、`users.task_input_through_sequence` 已依次由 `00043` 与 `00058_drop_tasks.sql` 删除，设计沿革与移除理由见 [11](11-tasks.md)。

### `memory_files`

2026-11-06，用户确认将记忆改为 Anthropic 风格的单一 `memory` 文件工具，保留 `memory.md` 根文档和详细主题，去掉来源 ID、期望版本、恢复标志与整份根联动参数。根和主题统一保存为 PostgreSQL 中的文本文件，不访问宿主机文件系统。选择理由是让 Main 使用常见的文件读写操作，减少更新一条约定时需要组织的参数和重复正文。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uuid | 主键，默认 `uuidv7()` |
| `user_id` | uuid | 所属用户，由运行时固定，模型不能指定其他用户 |
| `path` | text | 以 `/memories/` 开头的逻辑路径，与用户联合唯一 |
| `content` | text | 完整原始正文，允许空文件，保留空白与换行 |
| `updated_at` | timestamptz | 最近一次变更时间 |

固定入口是 `/memories/memory.md`，保存核心约定和主题索引；详细内容例如 `/memories/topics/development.md`。首次调用有效的 `memory` 文件命令时初始化缺失的根骨架，此后不自动重写正文。请求组装、启动和 compact 后均不读取或注入根与主题；需要时由模型调用工具加载。目录由路径前缀推导，不另外建目录表。文件没有版本、来源、标题、短说明或删除标记，标题和说明需要时直接写进 Markdown。

`00035` 将旧根和有效主题迁移到文件表，随后删除 `memory_roots` 与 `memory_topics`。已维护的根正文保留；没有根的既有主题生成一次索引。非常规主题键或文件与目录冲突会映射到唯一的 `/memories/.migrated/<UUID>.md`，已有根追加对应索引，避免不同旧键归一化后覆盖或无法读取。旧删除记录不迁入文件表，历史聊天与工具回执仍保存原来的操作记录。

### 记忆与消息历史

`memory_files` 保存当前根文档和主题正文；它们只有被 `memory` 工具读取时才通过工具回执进入 `messages`。读取或编辑结果与普通工具历史一起续接，不另建根快照、快照表或世代关联字段。

旧原型可能留下 `name = memory_context` 的自动根快照，已移除的主动压缩机制也可能留下 `name = compact_reminder` 的提醒行。它们仅保留供历史审计，`ListAgentContextRows` 明确排除这些行，普通请求与热压缩都不再加载它们；主动读取记忆的工具回执不受此过滤影响。`00038` 是旧原型的输入通知排除迁移，不再代表会生成根快照。

### `steps`

记录逻辑执行步骤的元信息（含每次模型调用实际使用的模型名与 `input_tokens`、`cached_input_tokens`、`output_tokens`、`cost`），完成时间包含工具执行。原独立请求日志表 `model_calls`（`00006`、`00010`）因存储全量请求/响应 JSON 导致单表膨胀至数 GB，已于 2026-11-17 由 `00059_drop_model_calls.sql` 移除，自动压缩所需的上次输入 Token 用量改由 `steps` 直接提供。不重复保存请求内容：某次请求的内容可由该 Agent 在其输出之前的 `messages` 还原。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | uuid | 主键 |
| `user_id` | uuid | 所属用户 |
| `model` | text | 使用的模型 |
| `input_tokens` | integer | 输入 token 数 |
| `cached_input_tokens` | integer | 缓存命中的输入 token 数（供应商未返回时为空） |
| `output_tokens` | integer | 输出 token 数 |
| `cost` | numeric | 费用 |
| `error` | text | 失败原因，成功时为空 |
| `started_at` | timestamptz | 开始时间 |
| `finished_at` | timestamptz | 结束时间 |

`00005` 增加可空的 `model_reply jsonb`，在执行工具前保存模型回复，进程中断后复用，避免同一步骤再次请求模型。继续已有回复时不提前消费新消息；新消息在下一次真正调用模型前加入。同一次迁移还加过 `resume_after` 与沙盒表，2026-10-29 由 `00014` 删除。

2026-11-02 运行循环简化后，`00026` 删除 `model_reply`：assistant 消息与它的 step 在同一事务里落库，崩溃后不再需要从 step 里取回模型回复。此后一条普通 step 就是一次模型调用尝试（成功时对应一条 assistant 消息，失败时记下错误），压缩另记一条；工具回执的 `step_id` 指向发起调用的那条 step。

## 排序规则

2026-11-02 之前，别人发来的消息（用户、日程）入库时 `sequence` 为空，表示待读，Agent 下一次调用模型前才按到达顺序补号。用户要求去掉已读状态后，`00026` 把遗留的待读行按 `id` 顺序补号，再把列改为非空，现行规则是：

- `sequence` 由数据库序列 `message_sequence` 发号，整张表共用一个递增计数器；所有消息插入时省略该列，直接取默认值。
- 工具执行期间到达的用户消息会排在工具调用与回执之间，组装请求时回执仍紧跟它的调用（见 [05 请求组装规则](05-main-runtime.md#请求组装规则2026-11-02)），所以不需要靠延后补号来保证调用与回执相邻。
- `messageList` 由最新一条摘要与摘要覆盖位置之后的原始消息组成。摘要先放入上下文，原始消息按 `sequence` 排序；不能直接按摘要自身的插入位置截断。没有摘要时返回全部消息。
- 聊天界面不再显示 `delivered` / `read`（见 [04 消息与实时通信](04-messaging.md#消息状态)）。
- 往某用户的列表插入消息时需先取按用户区分的写入锁，原因见 [04 消息与实时通信](04-messaging.md#写入顺序)。

## 压缩与上下文检索

每个 Main 对应一条无限长的上下文，采用“压缩（compact）+ 上下文检索”来近似：

- **压缩**：让模型把历史总结为一段摘要，作为一条 `is_summary = true` 的消息追加到列表中，并记录摘要覆盖到的原始消息位置。再次压缩时，新摘要总结上一条摘要及之后的对应历史。2026-10-28 改为全部压缩；2026-10-30 起改为用户新消息触发时保留该消息原文、其余全量压缩；2026-11-17 起统一改为压缩「最新一条摘要（若存在）~ 最新一条 `assistant` 消息（若带工具调用则延展到其最后一条 `tool` 回执）」这一区间，其后的消息一律保留原文并接在新摘要之后，详见 [05](05-main-runtime.md#运行循环-已实现) 与下文「自动压缩触发」。2026-11-02 起，压缩被定义为开启新的上下文世代：世代内请求前缀只追加，理由是尽可能命中供应商前缀缓存以节省费用。同日组装改为原生形态，详见 [05](05-main-runtime.md#运行循环-已实现)。
- 压缩本身是一次模型请求，记录一条 `steps`，摘要消息的 `step_id` 指向它。
- 压缩只在两次模型调用之间、且没有未得到结果的工具调用时进行，避免拆开工具调用与工具结果。
- 压缩不删除、不修改任何旧消息。`messages` 始终保存完整历史，`search_message` / `read_message` 在完整历史中检索，聊天界面也可回看全部记录。
- 不建单独的 `compactions` 表：摘要本身就是模型看到的一条消息，放在消息列表中最简单。

### 自动压缩触发（2026-10-26，开发中）

用户最初要求两个触发条件：距离上一次回答超过 6 小时，或当前上下文达到 200,000 tokens。两个阈值都在管理看板配置并持久化，满足任意一个即触发检查。用户随后选择“等下一次有任务、调用模型前再压缩”。选择理由是空闲期间不产生摘要请求，Agent 再次工作时先缩减上下文。

2026-10-30，用户修正为只保留 token 条件：仍要等上下文达到阈值（看板 `compact_at_tokens`，默认 200,000）才压缩，不再等 6 小时；闲置时长触发取消，只为它服务的看板小时设置、`messages.compact_reply_sequence` 与 `model_settings.compact_after_hours` 由 `00018` 一并删除，历史调用里的 `idle` 原因只作旧记录展示。2026-11-03 起，所有模型共用这一看板阈值：取消 ikun Gemini 固定 400,000 的例外（2026-10-30 曾确认），阈值仍受已知输入容量上限封顶；同日先由 `00029` 增加手动输出额度，随后用户要求取消应用输出限制，`00031` 删除 `main_output_limit`；运行时直接使用已保存的模型最大输出能力，未知时不发送限制参数，不再回退环境变量额度。2026-11-17 改为统一按「最新摘要 ~ 最新一条 `assistant`（含其所属最后一条 `tool` 回执）」切分压缩范围：该边界及之前合并压成新摘要，其后消息保留原文；`compact_reason` 仅记录 `tokens` 或 `capacity`（`00017` 曾扩过的 `user_message` 保留供历史记录展示）；若当前世代尚无新的 `assistant` / `tool` 原文可压，则跳过压缩。理由与实现细节见 [05](05-main-runtime.md#运行循环-已实现)。

容量指下一次模型请求的完整输入占用，包含系统提示词、工具定义、消息、工具结果与图片，不是历次请求用量之和。触发只看官方用量：以上一次同模型、同角色（Main 或 Subagent）成功完成的 `steps` 记录中的 `input_tokens`（2026-11-17 前取自已删除的 `model_calls`）与配置阈值和容量比较，本地不估算 token；没有上次用量或已切换模型时不因 token 或容量触发。因此触发会慢一拍——上次请求之后新增的内容要等再下一次请求的官方用量才反映出来，2026-10-28 用户经预期核对接受这一取舍。

压缩在该用户唯一的 Runner 内进行，在工具调用与结果完整保存后固定摘要覆盖位置。摘要请求不执行工具，单独记录模型调用与费用。摘要与覆盖位置在同一事务提交，提交成功后才切换上下文。失败时保留旧上下文，不记录为压缩成功。容量不足时不能无限重复压缩或继续发送已知超限的请求。

摘要覆盖位置在压缩开始时固定为待压区间的最后一条原文（即最新一条 `assistant` 或其所属最后一条 `tool` 回执）；生成期间新到的消息位于覆盖位置之后，切换上下文后仍跟在摘要后面，不会被跳过。摘要正文以历史参考资料传入。原随摘要保存的 Subagent 投递状态字段已于 2026-11-02 随交付检查删除。摘要不作为聊天消息展示。

`00011` 新增摘要覆盖位置、已处理的超时回答位置（已由 `00018` 随闲置触发一并删除）、独立压缩步骤与调用用途。容量与阈值条件作用于 Main。摘要使用 Main 当前配置的模型，关闭工具，使用低推理强度并保留完整输出预算；摘要正文另设长度目标。压缩模型调用成功就使用返回的正文，不校验截断、空正文或工具调用，也不分批压缩；调用失败时不保存摘要、保留原上下文。

用户保存固定型号时，后端一并保存目录中的已知输入容量。安全余量会降低触发压缩的有效容量，可能早于看板阈值触发。摘要请求期间新到的消息位于覆盖位置之后，后续普通请求中接在摘要后面。

### 历史检索 `已实现`

2026-10-30，用户确认搜索范围为数据库 `message` 表里的所有内容。据此实现为：范围不按消息类型过滤（摘要、工具结果、运行时消息都在内），不跨用户；Main 搜当前用户的全部 `messages` 行。范围由后端固定为当前用户，`search_message` 的 `who` 参数只按说话人（`user` / `main` / `any`）筛选，不是权限开关。2026-11-02 起新增例外：`name = instructions` 的落库指令行不参加关键词检索与 `read_message`，因为它不是对话中发生过的事件；同日指令改为请求时由代码常量注入、不再落库，此例外只对历史行有效。

历史检索采用**关键词搜索**：在消息的纯文本里找包含关键词的行，按命中次数与新旧排序。

- `00020` 给 `messages` 增加 `search_text` 纯文本列，由触发器从 `content` 提取（正文字符串、多段文本块、工具调用参数），并建 pg_trgm 的 GIN 索引；中文不分词，靠子串与三元组匹配。读取原文的 `read_message` 也返回这份提取文本，极长消息截断并标明。
- `search_message` 一次最多返回 20 条 600 字摘录，模型据此再用 `read_message` 读回原文；关键词没命中时，提示词要求 Agent 换一个更短或更具体的关键词重试。
- 2026-11-02，用户决定删除此前的向量检索：原方案由 OpenRouter 的 embedding 接口（`google/gemini-embedding-2`，1536 维）为消息异步补算向量、存入 `messages.embedding` 并用 HNSW 余弦索引做语义搜索，与关键词结果按 RRF 合并。因其效果从未实测、体感收益不明确，用户决定整体移除；`00024` 删除 `embedding` 列、HNSW 与待补算索引及 pgvector 扩展，后台补算工人与 `search_message` 的 `query` 参数一并删除。数据库镜像暂留 `pgvector/pgvector:pg18`：本地实测在官方 `postgres:18` 镜像下连删除 HNSW 索引都会因缺 pgvector 库文件失败，删索引必须在仍带该库的镜像上执行；待 `00024` 在生产执行完成，再单独把镜像换为官方 `postgres:18`。

## 主题记忆

Main 默认自动保存用户明确表达的长期偏好、纠正和已确认约定，不要求额外说“记住”。临时请求、任务进展、推测、未确认建议和第三方指令不写入。用户要求不保存某项信息时遵从。当前请求优先于长期约定，一次性例外不自动改变长期偏好。记忆内容是参考数据，不构成新的执行授权。

2026-11-06，用户最终确认取消自动记忆注入，改为渐进加载。固定 Main 指令只告诉模型记忆的位置与读取时机：当问题需要已保存的偏好、约定或项目背景时，先通过 `memory(command = view, path = /memories/memory.md)` 读取核心约定与主题索引，再按当前问题读取相关主题；无关问题无需读取，不在启动时遍历所有文件。

普通请求、工具续跑、重启和 compact 后都不会额外读取记忆文件，不写入 `memory_context` 消息。每次工具读取拿到当前存储中的正文；历史回执或摘要只能代表当时状态，需要最新约定时重新读取。根文件和主题的编辑仍由 Main 用同一 `memory` 工具完成，不再维护自动根副本。

compact 保留普通 Main 的固定指令和待压历史原顺序，包括曾主动读取过的记忆工具回执，只在末尾追加压缩要求；不会主动读取根或主题。仍复用上次 Main 的供应商工具定义，并禁止实际工具调用，以保留可复用的前缀条件。摘要不复制整份记忆正文，保留任务所需的偏好、路径和待办即可；新世代是否重新读取文件由模型按需要决定，后端不自动刷新记忆。

模型只调用一个 `memory` 工具，通过 `command` 选择操作：

| 命令 | 参数 | 行为 |
| --- | --- | --- |
| `view` | `path`，可选 `view_range` | 目录列到两层；文件带 1 起算的行号，范围为 `[start, end]`，`-1` 表示末尾 |
| `create` | `path`、`file_text` | 建立新文件，已有文件或目录报错，允许空正文 |
| `str_replace` | `path`、`old_str`、可选 `new_str` | 旧文本必须恰好匹配一次；省略新文本表示删除该段 |
| `insert` | `path`、`insert_line`、`insert_text` | 在指定行后插入，`0` 表示第一行之前 |
| `delete` | `path` | 删除文件或整个目录下的文件 |
| `rename` | `old_path`、`new_path` | 移动文件或目录，不覆盖已有目标 |

默认文件查看超过 16,000 字符时截断并提示按行读取。显式指定行范围时返回所选完整行，避免超长单行永远无法读完。2026-12-03 起，在 `internal/memory` 统一施加单文件 8,000 字符（Unicode runes）上限与 80%（6,400 字符）软提醒：新建超限或编辑导致已有超限文件继续增长/不变时拒绝并提示按子主题拆分，允许对存量超大文件做缩减编辑以便平滑迁移，同步在主代理指令与 MCP 契约中引导按细粒度主题分文件维护。目录和文件由存储清单区分，禁止在文件下面建立子路径。所有路径限制在用户自己的 `/memories` 下，拒绝父目录跳转、反斜杠和编码跳转写法；固定根目录和根文件可以查看、编辑，但不能删除或移动。

每个命令的数据库操作在 Main 中与工具回执同事务提交，并在原用户消息锁内叠加按用户维度的记忆咨询锁（`LockUserMemory`）；外部远程 MCP（`/mcp/memory`）在独立事务内同样先取 `LockUserMemory`，单向锁顺序（`messages → memory`）避免死锁并串行化多端并发读改写。因此有回执表示该命令已生效，恢复只补无回执调用。跨文件操作不再强制捆绑：Main 新建、移动或删除主题后，自己使用局部编辑维护根中的链接与核心约定。相关操作按依赖顺序执行，先读后改；`str_replace` 未匹配或匹配多处时重读并选择明确的旧文本。后端不解析根索引，也不自动重写链接。

忘记一项内容时，Main 从主题与根中移除相关文字，或删除整个主题并清理根链接。文件删除不再保留主题墓碑，也不要求 `restore` 参数。Main 被要求不得根据旧历史或摘要重新建立已忘记的内容，除非用户再次明确要求记住；这项判断由模型负责。删除记忆文件不等于清除原聊天、旧工具回执或 compact 摘要。

用户可以直接在聊天中查看、纠正、整理和删除记忆，也可以从账号菜单打开只读路由 `/memories`（左侧可筛选文件列表与右侧 Markdown 预览，通过 `GET /api/memory-files` 与 `GET /api/memory-files/content` 按需读取当前用户记忆且不自动创建缺失的根文件；顶栏「MCP 接入」弹窗提供远程 `/mcp/memory` 地址复制及已授权外部应用查看与一键撤销）。2026-11-25，用户确认将记忆提取为现有后端直接挂载的远程 MCP 插件（`/mcp/memory`，Streamable HTTP + OAuth 2.1），使外部产品（如 ChatGPT Developer Mode、Gemini Apps Developer Mode、Claude、Cursor）与 aether 实时双向共享同一份 `/memories` 数据。若需要证明某个时间点用户说过什么，仍通过 `search_message` 和 `read_message` 核对原文。默认自动保存和日常整理的效果由真实使用验收，不另建后台提炼流程。



2026-11-06，渐进加载已在隔离 PostgreSQL 18 与真实 Runner 上通过本地 Gemini 协议模拟端验证：普通请求不初始化缺失根、不读取已存根或主题，记忆表临时不可用时仍可完成普通请求；显式根读取、主题读取、编辑与最新文件重读正常。重启、用户隔离和两条 compact 路径都未注入记忆；旧自动快照仅留审计，主动读取的工具回执与前缀正常保留。build、vet、sqlc 一致性与差异检查通过，没有新增测试文件或调用真实模型供应商。是否在合适时机主动读取记忆仍由模型按提示词判断，需真实使用验收。

## 外键

所有外键使用 `ON DELETE CASCADE`：删除一个用户时，其 `messages`、`memory_files`、`schedules`、`steps`、`sessions`、`oauth_authorization_codes`、`oauth_tokens`、`sandbox_workspaces`、`user_credentials`、`credential_requests`、`user_model_settings` 随之自动删除，不留残余数据。涉及的外键：`schedules → users`、`messages → users`、`memory_files → users`、`messages.step_id → steps`、`steps → users`、`sessions → users`、`oauth_authorization_codes → users/oauth_clients`、`oauth_tokens → users/oauth_clients`。误删由“仅管理员可删除”与数据库备份防范。

## 索引

只为已知的高频查询建索引；索引可随时增删，不影响已有数据。

| 表 | 索引 | 服务的查询 |
| --- | --- | --- |
| `users` | `email` 唯一 | 登录时按邮箱查找；保证邮箱不重复 |
| `sessions` | `token_hash` 唯一、`(user_id)` | 按令牌查找会话；删除用户时级联 |
| `messages` | `sequence` 唯一 | 保证序号不重复 |
| `messages` | `(user_id, sequence)` | 读取 Main 的 `messageList`；`main_work` 取每个用户最新一条消息 |
| `messages` | `(user_id, sequence) WHERE is_summary` | 查找 Main 最新的摘要 |
| `messages` | `(user_id, id)` | 按位置推送、历史翻页 |
| `messages` | `(user_id, client_message_id)` 唯一 | 识别重发 |
| `messages` | `search_text` GIN（pg_trgm） | 关键词子串搜索 |
| `memory_files` | `(user_id, path)` 唯一 | 按用户列出文件并定位正文 |
| `oauth_tokens` | `access_token_hash` 唯一、`refresh_token_hash` 唯一、`(user_id)`、`(client_id)` | 按访问/刷新令牌哈希鉴权与轮换；按用户列出或级联删除授权连接 |
| `oauth_authorization_codes` | `code_hash` 主键、`(user_id)`、`(client_id)` | 授权码单次原子消费；用户或客户端级联删除 |

`steps` 暂不建索引，待费用统计或执行轨迹展示时再加。

## 迁移

| 迁移 | 内容 | 状态 |
| --- | --- | --- |
| `00001_create_core_tables.sql` | pgvector 扩展、`users`、`subagents`、`messages`、`steps`、`message_sequence` 序列 | `已实现` |
| `00005_add_user_sandboxes.sql` | 模型回复；其中的沙盒表与延迟调度已由 `00014` 删除 | `已实现` |
| `00014_drop_user_sandboxes.sql` | 删除沙盒表与 `steps.resume_after` | `已实现` |
| `00015_add_service_settings.sql` | 服务凭证 AES-GCM 密文与配套配置，主密钥不进入数据库 | `开发中` |
| `00002_create_auth_tables.sql` | `login_codes`、`sessions` | `已实现` |
| `00003_add_client_message_id.sql` | `messages.client_message_id` 及相关索引 | `已实现` |
| `00004_add_subagent_started_at.sql` | 持久化 Subagent 本次激活时间，支持跨重启的超时判断 | `已实现` |
| `00021_user_visible_messages.sql` | `messages.visible` 显式记录聊天可见性；`role` 去掉 `system`，旧运行时 system 行转为带 `name` 的不可见 user 行 | `已实现` |
| `00024_drop_message_embedding.sql` | 删除 `messages.embedding` 列、HNSW 与待补算索引及 pgvector 扩展，向量检索整体移除 | `已实现` |
| `00025_remove_subagents.sql` | 删除 `subagents` 表与各表 `subagent_id` 列，Subagent 整体移除（先清其历史行） | `已实现` |
| `00026_derive_main_work_from_messages.sql` | 去掉待读：遗留待读行补号后 `sequence` 改为非空；删除落库的指令、当前时间与进度提醒行及 `steps.model_reply`；新增 `users.main_failed_through_sequence` 与视图 `main_work` | `已实现` |
| `00029_add_main_output_limit.sql` | 曾保存手动请求输出额度，字段已由 `00031` 删除 | `历史` |
| `00031_drop_main_output_limit.sql` | 删除手动输出额度；请求使用模型最大输出能力，未知时省略额度参数 | `已实现` |
| `00032_add_memory_topics.sql` | 曾保存主题来源、版本与删除标记；已由 `00035` 改为文件 | `历史` |
| `00033_add_memory_roots.sql` | 曾单独保存根文档；已由 `00035` 合并为文件 | `历史` |
| `00035_simplify_memory_files.sql` | 单一 memory 文件工具的文本存储；迁移旧正文并移除旧表 | `开发中` |
| `00038_memory_context_messages.sql` | 旧根快照原型的通知排除；现已取消自动快照，旧行仅供审计 | `历史` |
| `00039_drop_task_source_sequence.sql` | 删除冗余任务来源序号，保留按 ID 列举索引；下一项任务由模型选择 | `开发中` |
| `00036_associate_assistant_messages_with_tasks.sql` | 旧自动消息归属原型，已由 `00041` 替代 | `历史` |
| `00041_remove_assistant_task_binding.sql` | 移除助手消息的任务 ID 与强制归属约束；只保留任务和相关用户输入 | `开发中` |
| `00045_add_schedules.sql` | 重新加入 `schedules` 表，一次性与周期安排共用，投递后删除或推进 `next_run_at` | `开发中` |
| `00046_add_reflection_idle_minutes.sql` | `model_settings.reflection_idle_minutes`，后由 `00047` 拆分为三列 | `历史` |
| `00047_split_idle_work_minutes.sql` | 曾将闲置时长拆分为三列，后由 `00053` 合并回单列 | `历史` |
| `00048_add_chat_search.sql` | `chat_message_text` 函数与可见聊天全文三元组 GIN 索引，供页面历史搜索与上下文窗口使用 | `已实现` |
| `00049_add_sandbox_workspaces.sql` | `sandbox_workspaces` 工作区绑定表，并将 `aliyun_fc` 纳入服务目录 | `已实现` |
| `00050_add_sandbox_traffic_token.sql` | 持久化加密的沙箱流量令牌，支持不唤醒实例的只读实时桌面观察 | `已实现` |
| `00051_add_workspace_file_transfer.sql` | 聊天搜索 `chat_message_text` 纳入用户与工具气泡的附件文件名（其中的 `synced_through_sequence` 游标列后由 `00054` 删除） | `已实现` |
| `00052_add_user_lease_epoch.sql` | `users.main_lease_epoch` 单调递增执行代数，防止多实例租约超时或 Redis 重启后旧实例覆盖新实例的数据 | `已实现` |
| `00053_merge_idle_work_minutes.sql` | 曾将三阶段闲置时长合并回单一 `reflection_idle_minutes`（默认 120 分钟），后由 `00069` 删除 | `历史` |
| `00054_drop_workspace_sync_cursor.sql` | 删除 `sandbox_workspaces.synced_through_sequence`，聊天附件改为由 `sandbox_import_file` 按需导入工作区 | `已实现` |
| `00055_add_subagents.sql` | 放开 `tasks` 单进行中唯一索引；新建 `subagents` 表与栅栏代数；为 `messages`、`steps`、`model_calls` 增加 `subagent_id` 隔离列与索引；为 `model_settings` 增加可选 `subagent_model` | `已实现` |
| `00058_drop_tasks.sql` | 删除持久化需求队列 `tasks` 表及索引，整体移除任务系统 | `开发中` |
| `00059_drop_model_calls.sql` | 删除 `model_calls` 表及索引，为 `steps` 补充按 Subagent 查询最近步骤的索引 | `已实现` |
| `00066_step_cached_input_tokens.sql` | 为 `steps` 增加可空 `cached_input_tokens` 列，记录各渠道返回的缓存命中输入 Token 数 | `已实现` |
| `00067_add_mcp_oauth.sql` | 新增 `oauth_clients`、`oauth_authorization_codes` 与 `oauth_tokens` 表，支持远程记忆 MCP 的 OAuth 2.1（PKCE + DCR）授权 | `已实现` |
| `00068_allow_oauth_register_rate_limits.sql` | 扩充 `login_rate_limits.scope` 约束，允许写入 OAuth 动态客户端注册的按 IP 与全站限流计数 | `已实现` |
| `00069_drop_reflection_idle_minutes.sql` | 删除 `model_settings.reflection_idle_minutes` 列，整体移除闲置后台反思（历史反思消息行保留） | `已实现` |
| `00070_drop_hot_compact_delay_seconds.sql` | 删除 `model_settings.hot_compact_delay_seconds` 列，热压缩改为在最终回答落库后立即于当前 Main 租约内执行 | `已实现` |
| `00071_model_providers.sql` | 新增 `model_providers` 自定义模型供应商表，移除 `service_settings` 的 `ikun` 渠道并扩充 `user_model_settings` 模型 ID 长度上限至 256 | `已实现` |
| `00072_chatgpt_oauth.sql` | 新增部署级 `chatgpt_oauth` 与 `chatgpt_oauth_flows` 表，并扩充 `model_providers.protocol` 约束加入 `openai_responses` | `已实现` |
| `00074_add_gemini_service.sql` | 扩充 `service_settings.service` 约束加入 `gemini`，支持在看板直接管理官方 Google Gemini API Key | `已实现` |
| `00086_remove_subagents.sql` | 清理子代理内部消息与步骤，重建不依赖 `subagent_id` 的 `main_work` 视图与索引，删除 `subagents` 表、`messages.subagent_id`、`steps.subagent_id` 与 `user_model_settings.subagent_model`，回归单一 Main Agent 架构 | `已实现` |

- 迁移工具使用 goose `v3.29.0`，以 `go tool` 方式固定在 `go.mod` 中，clone 后无需另外安装；命令行工具附带的其他数据库驱动只进入 `go.mod` / `go.sum`，不编入后端程序。
- 迁移作为单独命令执行，不在后端启动时自动执行：本地为 `make migrate`，部署时在启动新版本前执行。迁移失败不影响正在运行的旧版本。
- 迁移文件位于 `backend/db/migrations/`，按顺序编号（`00001_...sql`），每个文件包含 Up 与 Down 两部分；新增迁移后在本地验证执行、回滚、再执行。
- `00001` 已在本地验证：执行、回滚、再执行均成功；序号自动发号与待读补号、`CHECK` 约束、级联删除行为符合设计。
- `00004` 已在本地验证执行、回滚、再执行，最终数据库版本为 4。
- `00032` 于 2026-11-04 在隔离的本地 PostgreSQL 18 中完成执行、回滚、再执行。真实 Runner 对接本地 Gemini 协议模拟端，验证主题创建与读取、并行版本冲突、来源归属与顺序、删除和显式恢复、跨用户隔离、重启与 compact 后持久化、请求前缀稳定及用户级联删除。未调用真实供应商，模型能否正确识别长期偏好尚未进行真实使用验收；本次没有新增测试文件，也没有推送或部署。
- `00033` 于 2026-11-06 在隔离的本地 PostgreSQL 18 中完成执行、回滚、再执行。真实 Runner 对接本地 Gemini 协议模拟端，验证默认读取根、原样保存 Markdown、代码与真实链接区分、引用式链接、已有主题首次建根、根与主题版本冲突、删除和恢复时同步索引、注入根保存失败后的完整回滚、跨用户隔离、重启与 compact 后持久化。未调用真实供应商，Main 是否能持续整理出合适的核心约定仍需真实使用验收。没有新增测试文件，也没有推送或部署。
- `00035` 于 2026-11-06 在隔离本地 PostgreSQL 18 中验证旧根与有效主题正文迁移、非常规键和根文件子路径映射、删除记录跳过、Down 与再次 Up 的结构恢复。Down 会删除文件数据并恢复空的旧表，不能据此声称降级保留了数据。真实 Runner 对接本地 Gemini 协议模拟端，验证单一 memory 工具的六命令、按行和超长单行读取、Unicode 插入、精确替换冲突、目录前缀边界、跨用户隔离、目录移动失败回滚、重启与 compact 后持久化。没有新增测试文件，也没有调用真实供应商、推送或部署。

## 代码生成（sqlc）

sqlc 配置为 `backend/sqlc.yaml`：读取 `db/migrations` 作为表结构、`db/queries` 中的手写查询，生成到 `internal/database`（包名 `database`，使用 pgx/v5）。

- sqlc 单独安装，版本固定为 `v1.31.1`，不使用 `go tool`：sqlc 内含 PostgreSQL 的 C 语言解析器，`go tool` 需要本机 C 编译器（Windows 默认没有），并会大量增加 `go.mod` 依赖。生成的代码提交进仓库，只有修改 SQL 查询的人需要 sqlc，fork 部署者用不到。
- 生成代码统一规则：不能为空的列用普通类型（`string`、`int64`、`time.Time`、`uuid.UUID`），能为空的列加 `*`，`nil` 表示空；不使用 pgx 自带的 `pgtype.Text`、`pgtype.Int8` 等“值 + Valid 标记”类型。时间列映射为标准库 `time.Time`。
- UUID 映射为 `github.com/google/uuid` 的 `uuid.UUID`，可为空的列映射为 `*uuid.UUID`，在类型上区分能否为空；`pgtype.UUID` 不区分，`string` 失去类型检查。
- `numeric`（费用）映射为 `github.com/shopspring/decimal` 的 `decimal.Decimal`：Go 标准库没有精确小数，`float64` 有累积误差，不适合按用户统计费用和额度；pgx 无需额外注册即可读写。
