# 08 管理看板与调用观测（开发中）

用户要求：“帮我建立一个后台管理看板”“观察每个用户、agent的调用情况”。管理端代码位于本仓库 `admin/`，作为独立 Node 服务运行与部署，Go 后端提供观测 API 和全局运行参数接口。

## 仓库归属（2026-10-26）

用户要求：“帮我把后台看板的代码放进仓库来”。据此替代此前单独仓库的选择，把相邻 `aether-personal-admin/` 的页面、代理服务和配置示例纳入本仓库 `admin/`，让 fork 者从一个仓库获得完整代码。看板保留独立运行与部署方式，认证与 API 行为不变。

根目录 `make admin` 启动看板，`make check` 包含看板 JavaScript 语法检查。统一启动脚本 `start.sh` 默认使用仓库内 `admin/`，仍可用 `ADMIN_DIR` 指定目录；无需相邻仓库。启动和部署步骤见 [`admin/README.md`](../../admin/README.md)。

## 可以观察什么

从用户进入 Main，再下钻到每次模型请求：请求及响应模型、结果、HTTP 状态、输入输出 Token、提供方返回的 USD 费用、请求耗时、工具名称和关联执行步骤。支持时间、用户、模型及结果筛选、游标分页和自动刷新。运行概览保留用户使用情况，用户筛选器仍可使用。列表提供元数据，调用详情可查看实际请求与响应 JSON。请求 JSON 包含发送给模型的消息上下文、工具定义和保留的截图；响应按提供方原文保存，包括错误 JSON。HTTP 认证头与供应商密钥不采集。

## 移除 `model_calls` 与请求详情（2026-11-17）

2026-11-17，排查生产磁盘占用时发现 `model_calls` 表（主要为 `request_body` 与 `response_body` 载荷）单表膨胀至 `2.72 GB`，连带每次发布的 `pg_dump` 备份膨胀至 `9.2 GB`。用户决定移除 `model_calls` 表（`00059_drop_model_calls.sql`）：

- **自动上下文压缩**：`GetLastContextUsage` 改为从 `steps` 表读取同用户、同角色最近一次成功完成步骤的 `model` 与 `input_tokens`。
- **闲置后台反思**（已于 2026-11-26 整体移除）：当时 `ListReflectionDue` 改为直接从 `messages` 表判断（`main_work` 视图已覆盖生成中与待处理消息，闲置起点直接取 Main 最新一条消息的 `created_at`）。
- **管理看板时间线**：不再关联 `model_calls` 展示失败请求节点及请求/响应 JSON 详情弹窗（移除 `GET /admin/calls/{id}` 与 `CallDetail.tsx`，筛选栏精简为用户、Agent 与时间范围）。2026-11-25 补回基于 `steps` 表的用量展示（`00066_step_cached_input_tokens.sql` 新增 `cached_input_tokens`）：`GET /admin/snapshot` 返回当前筛选范围的 `usage` 汇总（顶部五张指标卡：步骤数、输入 Token、缓存命中率、输出 Token、费用；缓存命中率分母仅计入有缓存读数的步骤，避免历史空值拉低分母），`GET /admin/timeline` 通过 `messages.step_id` 左连接 `steps`，在每条模型回复与上下文压缩摘要节点标题行展示单步模型、输入/缓存/输出 Token 与费用，并区分热压缩摘要。下文关于 `model_calls` 的段落保留作历史演进记录。

## 为什么曾增加 model_calls（历史，已于 2026-11-17 移除）

`steps` 是逻辑执行步骤，完成时间包含工具执行、暂停等待和恢复。步骤可能在真正发请求前创建，也可能在重启后继续，不能把它当成准确的 HTTP 次数或模型延迟。

`00006` 新增 `model_calls`：每次准备发出 HTTP 请求前独立写一行，从关联步骤推导用户和 Agent；返回后独立写终态与可空用量。记录成功、HTTP 错误、传输错误、无效响应、中断和进行中。请求成功但之后工具失败时，请求费用仍保留。实际请求模型独立于步骤的旧模型配置记录。

这是应用观察到的请求尝试，不是供应商账单，也不是网络 exactly-once 保证。写入后、真正发送前崩溃可能留下未发送的尝试；取消/崩溃可能已在供应商产生费用。不得把中断解释为免费。

终态写入有独立短超时；写入失败不继续执行工具。上次进程退出时仍在进行中的记录，由该用户 Runner 的请求前阶段标为中断：同一用户只有这一个 Runner，此时仍是进行中的记录只可能是残留，不按时间判断，避免误伤慢请求。中断记录不填写伪造的请求延迟。

## 看板导航与请求详情（2026-10-26）

用户要求删除“用户”“Agents”“历史步骤”三个 tab，并在每条模型调用详情中查看请求和响应 JSON。看板只保留“运行概览”“模型调用”“模型配置”。选择理由是集中查看每次实际模型调用及其输入、输出。运行概览中的用户入口改为筛选该用户的模型调用，不再跳转到已删除的页面。

`00010` 为 `model_calls` 增加 `request_body`、`response_body` 和 `response_truncated`。每次请求发送前，把用于该 HTTP 请求的 JSON 请求体与调用日志一起落库；收到响应后，在调用终态写入时保存原始响应正文。每次重试各自记录，保存失败会使当前执行报错。旧日志没有实际载荷，不根据当前提示词或历史消息猜测回填，详情明确显示未记录。

详情按调用 ID 单独加载，不把完整上下文放进列表。请求与有效响应格式化为可选择文本的 JSON。非 JSON 响应显示原始文本；网络失败未收到正文时显示未记录响应。沿用模型客户端的 8 MiB 响应接收上限，超出时保留已接收部分并显示截断提示。管理端代理流式传输详情，完整请求不会受到列表接口 2 MiB 缓冲上限影响。

载荷与调用日志保存在同一条记录，删除用户或步骤时随调用日志级联删除。载荷只通过独立管理会话读取，响应为 no-store。这里会包含业务对话与模型返回内容，取代早期仅展示元数据的范围。

### 本地验收

`00010` 已完成 Up、Down、Up，Go build、vet、现有检查和真实 PostgreSQL 集成检查通过，未新增测试文件。独立本地账号完成一次真实聊天任务，产生两条成功调用；已核对保存的请求模型、消息与参数，以及响应模型、生成 ID 和 choices。未登录及聊天令牌访问载荷详情返回 401。受控代理验证确认超过 2 MiB 的请求与响应仍完整传输。

In-App Browser 已验证只剩三个导航入口、旧日志显示未记录、新日志同时展示请求和响应 JSON。本地服务已运行该实现，尚未提交或推送。

## Agent 运行过程（2026-10-30）

用户要求：“可视化渲染每个agent的运行过程（reasoning、tool calling、 user message input）”。用户选择新增“运行过程”页，并保留“模型调用”列表。理由是模型调用按单次 HTTP 请求统计费用、耗时与失败，运行过程按单个 Agent 阅读它看到了什么、怎么想、做了什么，两种视角互不替代。

数据直接来自已有表，不新增迁移，也不改运行时。Main 的 `messages` 按 `sequence` 排列，就是它实际读取的顺序：用户发来的输入、模型输出（原样保存的供应商 message，含推理与 `tool_calls`）、工具结果。模型输出通过 `step_id` 关联同一步骤的成功请求，节点显示模型、Token、费用与耗时，并可打开已有的请求与响应 JSON 详情。

用户确认以下状态会出现，并按此处理：

- 推理来源不同：OpenRouter 在 `reasoning` 或 `reasoning_details`，Gemini 在 `thought` parts。后端统一成可读文本。只有加密推理时显示“已加密”，没有返回时显示“未返回”。
- 失败、中断和进行中的请求不产生消息，只在 `model_calls` 中。按开始时间插入时间线；别人发来的消息到达早、读取晚，合并位置使用不回退的消息时间。
- 压缩摘要作为单独节点显示；原始历史不删除，压缩前后都能看到。
- 工具结果、推理和参数超过 4000 字符时截断，截图只计数。节点上的“加载全文”按消息 ID 单独读取全文与图片。
- 2026-12-04 起，运行过程页移除独立的 Agent 下拉筛选器与整页跳转，改为在 Main 时间线的 `delegate_research` 工具卡片内直接内嵌展示调研子助手的具体过程：后端在读取 Main 时间线时按 `(parent_step_id, tool_call_id)` 批量挂载关联子助手的状态、步骤数与 Token/费用摘要（运行中尚未写入回执时即可关联），前端在卡片内按时间正序展开子助手的每轮推理、正文与只读工具调用（运行中默认展开并随 15 秒自动刷新更新，已结束默认折叠为用量汇总条点击原地展开）。
- 不可见指令在消息表，取该 Agent 最近一份 `name = instructions` 的落库原文，置顶并注明它在同一世代内不改动；指令行本身不重复出现在消息节点里。当前时间另以不可见 user 消息留在时间线中。2026-11-02 运行循环简化后，指令、当前时间与进度提醒都不再落库：置顶的指令改为直接展示代码常量 `MainInstructions`，注明「每次请求的第一条 user 消息，不落库，随部署生效」；时间与提醒只存在于实际请求中，可在模型调用的请求详情里查看。

用户确认不显示待读消息（尚未被 Agent 读取；2026-11-02 起已无此状态）和估算的工具执行时长。工具调用与它的结果合并成一张卡片。

用户随后要求“按照时间顺序降序排序”：时间线最新在上，不可见指令仍置顶（它来自该 Agent 落库的指令行），“加载更早的记录”放在底部，更早的页接在下方。理由是看板主要用来看 Agent 刚刚在做什么。

每页 100 条消息，默认显示最新一页，自动刷新每 15 秒更新；展开状态与已加载的全文在刷新后保留。加载更早记录后暂停自动刷新，与模型调用列表的分页一致。时间线和全文可能超过管理端代理的 2 MiB 缓冲上限，与调用详情一样流式转发。

本地使用真实开发数据验证：首页 100 条、翻页序号连续、失败请求插入正确页，全文与截图加载，非法参数返回 400，未登录 401，消息不存在 404。In-App Browser 验证三种推理状态、HTTP 402 失败节点、截图展开、Main 与 Subagent 互相跳转、请求详情弹窗，以及自动刷新后展开状态保留。Go build、vet 与管理端语法检查通过，未新增测试文件。尚未提交或推送。

用户随后要求把每次模型请求的 ID 放到外面，方便一键复制，并明确只要本系统的调用 ID。模型调用列表、运行过程中的模型回复与未产出消息的请求节点、以及详情顶部都显示该调用 ID，旁边的「复制」写入完整值。提供方生成 ID 不单独展示，仍留在响应 JSON 里。

用户随后要求看板里的每个工具调用也展示可复制 ID。运行过程中的工具调用卡片显示其工具调用 ID，找不到对应调用卡片、单独出现的工具结果则显示它所对应的工具调用 ID；两者都复用模型请求 ID 的「复制」控件写入完整值，方便按 ID 对照消息、日志与供应商记录定位同一次调用。没有 ID 的旧记录不展示空白控件。

## 统计口径

- 请求延迟包含 HTTP 网络、提供方处理及响应读取/解析，排除后续工具执行与重试退避；不是首 Token 延迟。
- 明确返回的 0 是已知 0；未返回、null 或非法负数为未知，分别显示覆盖数量。费用使用精确 decimal 字符串，币种 USD，不包含搜索费用。
- 工具分布是模型提出的调用名称，不代表实际执行或成功；只允许已知名称，其他归为 `other`。
- 接入前的步骤不伪造回填请求。没有请求日志的已完成/已缓存回复步骤作为历史记录，原 Token/费用单独标注来源未验证，不合并进新采集统计。首个观测时间是第一条调用日志的时间，并非部署时间。
- Agent 的处理中表示调度/执行状态，不能解释为模型正在生成 Token。请求结果和整个步骤结果分别显示。

## 权限与 API

2026-12-04，用户确认彻底移除密码登录页与 `admin_sessions` / `admin_login_attempts` 表（`00083_drop_admin_password_sessions.sql`），改由 **Cloudflare Access（Zero Trust）** 在边缘托管管理看板认证，同时将看板界面重设计为极简居中单栏降序 Trace 阅读流（仅保留账号选择与刷新，所有节点平权直展、超长内容渐隐截断可展开）。选择理由是免去每次关闭标签页重输管理员密码的摩擦，同时消除应用层维护密码与会话表的负担。

生产部署需在 Cloudflare 将 `admin-aether.forkicks.fun` 切为 Proxied 并创建 Self-hosted Access 应用，在后端 `.env` 配置 `CF_ACCESS_TEAM_DOMAIN` 与 `CF_ACCESS_AUD`：

- `admin/server.mjs` 代理 `/api/*` 时透传 Cloudflare 边缘注入的 `Cf-Access-Jwt-Assertion` 请求头。
- Go 后端 `requireAdmin` 中间件使用标准库（`crypto/rsa` + `crypto/sha256`）校验 JWT 的 RS256 签名、`iss`、`aud` 与有效期，公钥来自 `https://<CF_ACCESS_TEAM_DOMAIN>/cdn-cgi/access/certs` 并带内存缓存与冷却限频刷新，防止绕过 Cloudflare 直连源站 IP。
- `APP_ENV=dev` 且未配置 `CF_ACCESS_*` 时本地直接放行管理接口；`APP_ENV=prod` 未配置时全部返回 401 关闭管理入口。
- 本机脚本 `scripts/chatgpt-auth.py` 通过 `CF_ACCESS_CLIENT_ID` / `CF_ACCESS_CLIENT_SECRET` 携带 Cloudflare Service Token 请求头鉴权（本地直连 `:8080` 可省略）。

| 接口 | 内容 |
| --- | --- |
| `GET /admin/snapshot` | 用户下拉列表、筛选窗口内的 `steps` 用量汇总与当前选中用户的 Main 状态 |
| `GET /admin/timeline` | 不传 `subagent_id` 时返回选中用户 Main 的一页运行时间线（`before` 游标翻到更早），模型回复与压缩摘要节点附带关联 `steps` 的单步模型、输入/缓存/输出 Token 与费用，并按 `(parent_step_id, tool_call_id)` 批量将 `delegate_research` 关联子助手的状态与用量摘要挂到对应工具调用上；传入 `subagent_id` 时按 `sequence` 正序直接返回该子助手的完整内部过程与状态摘要 |
| `GET /admin/timeline/messages/{id}` | 单条消息的全文与私有 R2 签名截图，供时间线展开截断内容 |
| `GET /admin/chatgpt`、`POST /admin/chatgpt/start`、`POST /admin/chatgpt/complete`、`DELETE /admin/chatgpt` | 供维护者本机脚本 `scripts/chatgpt-auth.py` 完成部署级 ChatGPT OAuth 授权与状态查询（看板页面不展示配置入口） |

时间是 RFC3339 UTC 半开区间，前端默认查询最近 30 天并配合 `before` 游标翻页（后端上限 31 天）；列表每页最多 100。快照使用只读 repeatable-read 事务；读请求有超时。未通过 Cloudflare Access JWT 校验时返回 401，所有响应 no-store。

管理端默认 `127.0.0.1:5174`，服务端 `API_UPSTREAM` 本地默认 `http://127.0.0.1:8080`，生产支持逗号分隔多个对等后端源站（`http://api-1:8080,http://api-2:8080`），请求轮询分发并在单容器滚动重启连接失败时自动切换另一容器。页面为 Vite+ + TanStack Router 纯静态 SPA，构建产物由 Node 内置 HTTP 服务托管，运行时无第三方依赖。`/api` 仅代理固定管理路径到固定上游，浏览器不持有数据库或供应商密钥。

## 密码登录验证（2026-10-26）

`00009` 已在本地执行 Up、Down、Up。Go build、vet、现有检查与管理端 JavaScript 语法检查通过，未新增测试文件。在独立数据库验证了密码正确与错误、格式错误、聊天与管理令牌互不通用、改密使旧会话失效、重启后管理会话保留、退出撤销、全局登录限流，以及缺少密码配置时关闭管理入口。验证后已删除独立数据库。

In-App Browser 已验证密码错误提示、正确密码进入概览、退出返回单密码框，刷新聊天页面后原账号会话仍有效。本地服务已重启至该实现，尚未提交或推送。

## 历史验证（2026-10-23）

`00006` 已在独立验收数据库执行 Up / Down / Up，本地开发库已升级。Go build、vet、现有 Agent PostgreSQL 集成用例的 race 检查和管理端语法检查通过，未新增测试文件。管理接口验证了匿名 401、普通用户 403、管理员 200、非法筛选 400 和游标分页；隔离数据库的真实 DeepSeek 请求已验证逐次日志、用量、费用、耗时与步骤关联。另用完成步骤遗留的请求日志验证自动中断恢复，以及失败 Subagent 在清理日志后保留失败状态。浏览器已验收管理员登录、用户到 Agent 下钻、历史列表和步骤详情。部署生产仍需各部署者配置数据库、管理员密码哈希、HTTPS 与独立管理端服务。

## 移除管理看板配置页并统一迁回环境变量（2026-12-04）

2026-12-04，维护者确认以后部署参数与服务凭证统一交由 Agent 通过 `.env` / 部署配置修改，不再在管理看板维护配置页面：

- **管理看板回归纯观测**：删除看板「配置」页及其 4 个组件（`RuntimeSettings.tsx`、`ServiceSettings.tsx`、`ModelProviders.tsx`、`ChatGPTSubscription.tsx`）、前端配置/额度 Atom 与专属 CSS；移除后端 `/admin/runtime-settings`、`/admin/services*`、`/admin/model-providers*` 与 `/admin/quotas` 接口。
- **静态配置统一走环境变量**：热压缩触发线改由 `HOT_COMPACT_AT_TOKENS`（默认 `60000`，范围 `1000..2000000`）配置并注入 `agent.Manager`；`GEMINI_API_KEY`、`RESEND_API_KEY`、`RESEND_EMAIL_FROM`、`SERPER_API_KEY`、`PARALLEL_API_KEY`、`EVERYINFRA_API_KEY`、`ALIYUN_FC_API_KEY` 与 `OPENROUTER_API_KEY` 一并在启动时校验加载入内存，`services.Store.Load` 直接内存读取，不再每次请求查表解密。余额查询从后端移除，由 Agent 直接按需用部署凭证查询。
- **移除自定义模型供应商与 Claude 原生协议**：仅保留 **OpenRouter**、**官方 Google Gemini** 与 **ChatGPT 订阅** 三个内置渠道；迁移 `00081_remove_dashboard_config.sql` 重置 `user_model_settings` 中残留的 `provider:%` 选择并删除 `model_providers`、`service_settings`、`model_settings` 三张表；同步清理已无调用方的 `backend/internal/llm/claude.go` 与 `agent` 中的 `sawClaudeEmptyMaxTokens` 补试分支。
- **ChatGPT 订阅改由本机脚本授权**：保留数据库表 `chatgpt_oauth` / `chatgpt_oauth_flows`、双实例行锁自动刷新以及后端 `/admin/chatgpt*` 接口（`admin/server.mjs` 白名单继续转发）；新增零依赖本机脚本 `scripts/chatgpt-auth.py`（支持 `status`、`connect`、`disconnect`），`connect` 优先在 `127.0.0.1:1455/auth/callback` 启动临时本地监听自动接回环回调并换票（端口占用或 `--manual` 时退回手动粘贴），完成后自动调用 `/admin/logout` 注销临时管理会话。

## 全局运行参数（历史：已于 2026-12-04 迁至 `HOT_COMPACT_AT_TOKENS`）

「配置」页的「全局运行参数」可修改热压缩触发线（默认 60,000）。后端通过 `GET /admin/runtime-settings` 读取该设置，通过 `PUT /admin/runtime-settings` 保存。版本冲突返回 409，刷新后可看到当前值。阈值从下一次回复后热压缩检查时生效；2026-11-26 起热压缩改为在最终回答落库后立即于当前租约内执行并移除等待秒数配置项（`00070_drop_hot_compact_delay_seconds.sql`）；2026-12-02 起移除进行中的主动 compact 与请求前容量保护，删除主动压缩提醒线配置项与列（`00076_drop_in_flight_compact_columns.sql`）。

2026-11-12，模型选择移到 App，用户按账号保存选择。看板的 OpenRouter 卡片显示环境变量配置状态和额度，OpenRouter 的目录、调用和额度查询均读取 `OPENROUTER_API_KEY`。见 [App 模型设置](05-main-runtime.md#app-模型设置)。

## 一键切换模型（2026-10-23，开发中）

本节记录旧版全局模型设置。现行行为见[全局运行参数](#全局运行参数)。

用户要求：“我希望这里能添加一键切换模型的能力”。管理端增加“模型配置”页：为 Main 选择模型，点击“应用模型配置”保存。选择作用于所有用户，从下一次请求读取配置时生效；已经发出的请求与已缓存回复继续完成。

`00007` 的 `model_settings` 保存一份全局模型选择、版本、最后修改时间和修改者名称。未保存时使用 `MAIN_MODEL` / `SUBAGENT_MODEL` 环境默认值；`SUBAGENT_MODEL` 为空表示跟随 Main。管理员保存后，以数据库为准，重启仍保留；环境变量仍负责后端启动配置与模型初始默认值。旧记录中的邮箱保留为历史快照，新记录统一为“管理员”，均不表示配置所有者。

每次真正准备模型 HTTP 请求前，运行时查询数据库，捕获本次使用的模型，并同时用于请求 body 与请求日志；步骤模型字段在请求日志插入时同步。这样看板修改后无需进程内缓存失效或重启。暂时无法读配置时不凭旧值发送新请求。配置修改使用事务咨询锁和版本校验，过期页面保存返回 409，防止不同管理员互相覆盖。

OpenRouter 可选模型实时读取 [OpenRouter 模型目录](https://openrouter.ai/docs/api/api-reference/models/list-all-models-and-their-properties)。后端只返回名称、ID、上下文长度及目录价格，筛选支持工具调用与文本输出的模型。保存时重新检查所选渠道的目录，所选渠道目录不可用则不保存。目录能力不保证账户额度、供应商即时可用性或任务上下文容量，实际请求结果仍记录在调用日志。显示的目录价格是估算，实际费用以请求返回用量为准。ikun Gemini 使用下述独立目录。

| 接口 | 行为 |
| --- | --- |
| `GET /admin/model-settings` | 当前选择、版本、来源和最后修改者 |
| `GET /admin/models` | 已配置渠道的模型候选目录，以及渠道未配置或目录请求失败的提示 |
| `PUT /admin/model-settings` | 原子保存 `main_model`、可选 `subagent_model` 与 `compact_model`、`compact_at_tokens`、`reflection_idle_minutes` 及预期 `version`；冲突返回 409 |

三个接口均使用独立管理会话与 no-store。管理端同源代理只允许上述固定路径和方法，模型服务密钥始终只在 Go 后端。页面不会自动刷新覆盖尚未保存的选择。

2026-11-03，用户要求移除应用自行设置的输出额度，所有模型都使用自身最大能力。因此删除看板输出额度输入框、`MAX_OUTPUT_TOKENS` 环境变量和 `model_settings.main_output_limit`（`00031`）；先前 `00029` 增加的手动设置不再生效。普通回复与压缩请求共用这一规则：保存模型时目录提供了最大输出 Token 数，就直接用于 OpenRouter 的 `max_tokens` 或 Gemini 的 `maxOutputTokens`；目录未提供时省略参数，由供应商使用模型默认额度，不猜一个数字。`effective_output_limit` 返回已知的模型最大值，0 表示未知且不发送限制。模型固有上限、总上下文容量与供应商默认行为仍然适用；移除应用额度不代表供应商支持无限输出。选择理由是避免应用自己的 8192 或 16384 Token 额度限制模型思考与回答空间。思考 Token 也可能计入输出预算，详见 [OpenRouter 参数说明](https://openrouter.ai/docs/api_reference/parameters#max-tokens)；Gemini 的默认值与模型能力见 [GenerationConfig](https://ai.google.dev/api/generate-content#v1beta.GenerationConfig)。这项改动不改变合法沉默的判定，也不能据此认定先前返回 `STOP` 的空正文由 Token 额度导致。

本轮已验证 `00007` / `00008` 的迁移、回滚与再执行；管理员版本冲突409、未知模型400、普通账号403；Main 与 Subagent 的真实独立模型请求，以及 Main 从 Minimax 切换到 DeepSeek 后后续请求使用新模型。Gemini 的真实请求已验证输出上限、结果发送与私有结束标记后回到空闲。较小模型目录上限4096已验证自动缩小。配置已验证后端重启后保留，页面已完成应用操作验收。未新增测试文件，未提交或推送。

## 通用模型协议包与自定义供应商（2026-11-27）

2026-11-27，用户要求彻底删除所有 `ikun` 专属配置，改用与具体供应商无关、只关注模型协议的 Go 包，让不同供应商只是传入不同的配置。经确认：

- **协议层解耦（`backend/internal/llm/`）**：删除旧 `backend/internal/agent/providers/`、`ikun_gemini_models.go` 与 `ikun_claude_models.go`。新包 `internal/llm` 不依赖 `services`、`database` 或 `agent`，只按模型协议族实现 `openai`（Chat Completions 兼容）、`gemini`（原生 `generateContent`）与 `claude`（原生 Messages）三套请求构造、SSE 流式解码与模型目录拉取，调用方只需传入 `llm.Config{Protocol, BaseURL, APIKey, ...}`。
- **保留内置 OpenRouter + 看板自由增删自定义供应商**：内置 OpenRouter 继续使用部署环境变量 `OPENROUTER_API_KEY` 与 `openrouter/free` 默认路由（保留其状态与额度卡片），底层同样构造为一份 `llm.Config` 交由 `internal/llm` 处理。管理看板「配置」页新增「自定义模型供应商」管理区，经 `GET/POST /admin/model-providers` 与 `PUT/DELETE /admin/model-providers/{id}` 读写新表 `model_providers`（迁移 `00071_model_providers.sql`），自由增删改名称、协议类型、Base URL 与加密 API Key（以 `"model_provider:" + id` 作为 AES-256-GCM AAD 加密存储，完整 Key 不回显）。
- **模型选择与清理**：自定义供应商模型在 `user_model_settings` 和 `steps.model` 中编码为 `provider:<uuid>:<upstream_model>`，以不可变 UUID 隔离重名与改名影响；迁移 `00071` 删除 `service_settings` 中的 `ikun_gemini` / `ikun_claude` 记录并收紧 `CHECK` 约束，将旧的 `ikun:%` 选择重置为 `openrouter/free`（Subagent 置空跟随 Main），同步移除 `ikunQuota()` 与 `GEMINI_*_IKUNCODE` 导入配置。

### Sign in with ChatGPT 订阅渠道（2026-11-28）

2026-11-28，维护者确认通过 OpenAI **Sign in with ChatGPT**（OAuth 2.0 + PKCE `S256` + 免审批开源动态客户端 `dynamic_agent_client`）将个人 ChatGPT 订阅作为管理看板中的部署级模型渠道接入，与内置 OpenRouter 和自定义模型供应商并存，不改 agent loop 三阶段与聊天前端：

- **免审批回环授权与跨实例状态**：OpenAI 开源动态注册通道要求 `client_id=dynamic_agent_client`、`ext_agent_host_id=urn:uuid:<uuid>`、`agent_name_hint=aether` 与本机回环 `redirect_uri=http://127.0.0.1:1455/auth/callback`（拒绝公网域名回调）。管理员在看板「配置」页点击「开始连接」后，后端在 `chatgpt_oauth_flows`（迁移 `00072_chatgpt_oauth.sql`）持久化 15 分钟有效的 `state` 哈希、AES-GCM 加密 PKCE `code_verifier` 与 `nonce` 并返回 `https://auth.openai.com/api/accounts/authorize?...`；管理员在浏览器同意授权后将跳往 `127.0.0.1:1455` 的完整地址栏 URL 粘贴回看板提交，后端原子消费 flow 并用回调签发的 `oaiapp_...` 向 `https://auth.openai.com/api/accounts/oauth/token` 换票，校验 `id_token` `nonce` 后将访问与刷新令牌分别以独立 AAD 加密写入单行表 `chatgpt_oauth`（跨 `api-1`/`api-2` 均无进程内存依赖）。
- **并发安全令牌轮换**：`services.Store.ChatGPTConfig` 在访问令牌距过期不足 2 分钟时进入 PostgreSQL 事务执行 `SELECT ... FOR UPDATE` 锁住 `chatgpt_oauth` 唯一行并二次核对过期时间，确保多容器并发请求中仅首个抢到锁的请求拿 `refresh_token` 轮换新票并原子写回，避免 OpenAI 刷新令牌轮换机制因并发重复使用旧票而作废整条授权。
- **OpenAI 原生 Responses API 协议**：`backend/internal/llm/openai_responses.go` 新增 `openai_responses` 协议族，请求 `POST {BaseURL}/responses`（`store: false`、`stream: true`、`include: ["reasoning.encrypted_content"]`），同时兼容 ChatGPT OAuth 的 `{ models: [...] }` 与标准 OpenAI API Key 的 `{ data: [...] }` 两种 `/models` 目录格式；`model_providers.protocol` 同步扩充允许自定义供应商选用 `openai_responses`，时间线解析 `openai_responses_output` 中的推理摘要或加密推理状态。
- **管理接口与风险边界**：新增 `GET /admin/chatgpt`、`POST /admin/chatgpt/start`、`POST /admin/chatgpt/complete` 与 `DELETE /admin/chatgpt`（同步加入 `admin/server.mjs` 代理白名单）。维护者已知悉当前实例对公众开放注册时挂载个人订阅存在额度消耗与 OpenAI 多用户代理条款风险，现阶段仅维护者自用，后续可随时在看板断开连接。

### 官方 Google Gemini API Key 渠道（2026-11-30）

2026-11-30，维护者确认新增独立的官方 Google Gemini 渠道，配置方式选择在管理看板「服务凭证」中加密存库而非环境变量（理由：无需改动服务器部署配置或重启双容器即可随时填写、轮换或清除 Key，与其余第三方服务凭证保持一致）：

- **凭证与固定端点**：迁移 `00074_add_gemini_service.sql` 将 `'gemini'` 加入 `service_settings` 的 `CHECK` 约束，`services.Gemini` 复用 `PUT /admin/services/gemini`（同步放行于 `admin/server.mjs`）以 `"gemini"` 为 AES-GCM AAD 加密保存 API Key；后端固定使用官方端点 `https://generativelanguage.googleapis.com` 与 `llm.ProtocolGemini`，不要求管理员手填协议或 Base URL。
- **目录与模型路由**：模型标识编码为 `gemini:<upstream_model>`（与 OpenRouter 的 `google/gemini-*`、自定义供应商的 `provider:<uuid>:*` 及 `chatgpt:*` 命名空间互斥）。未配置 Key 时 App 模型目录静默跳过，已配置时并行拉取 `/v1beta/models` 并以 ` · Gemini` 展示；`listGeminiModels` 在上游返回 `supportedGenerationMethods` 时校验包含 `generateContent` 以过滤官方目录中的非对话模型，省略该字段的自定义代理仍保持兼容。
- **额度面板**：Google AI Studio 不提供 Key 余额查询接口，看板额度栏如实标注 `unsupported` 并提示到 Google AI Studio 查看。
- **费用估算（2026-12-04）**：Google 原生 `generateContent` 响应仅返回 Token 计数而不返回账单金额。后端在 `backend/internal/llm/gemini.go` 内置官方 Paid Standard Tier 单价表（含 `gemini-4-*`、`gemini-3.8/3.6-flash` 2027-01-01 切价、`gemini-3.1-pro-preview`/`gemini-2.5-pro` 的 `>200k` 阶梯价以及隐式缓存命中折扣），在解码 `usageMetadata` 时按 `((prompt - cached) * input + cached * cache + (candidates + thoughts) * output) / 1,000,000` 精确估算 USD 费用并写入 `steps.cost`；缺少 Token 或未收录模型保持 `NULL`，不回填历史记录。

## ikun Gemini（2026-10-30，已于 2026-11-27 移除，历史记录）

用户要求把 Aether 的 ikun 接入模型配置，随后明确选择 Gemini。实现采用 Aether 的 Gemini 原生协议与环境变量命名，保留 OpenRouter。选择理由是让 Main 在同一个配置页选择渠道，无需把 Gemini 强行转换为 Chat Completions 服务。

2026-10-30，用户进一步指定“线上用 ikun 的 Gemini4argon”。维护者生产实例已通过管理 API 保存 `ikun:gemini-4-argon`，配置持久化到生产数据库并从下一次请求生效。选择依据是用户明确指定线上渠道与型号；这项生产配置不修改其他 fork 的初始默认模型。真实生产聊天已收到“线上 Gemini 连接成功”的回复，工具续接与断线恢复的验收记录见 [09](09-deployment.md)。

在“服务配置”页只需保存 ikun Gemini 的 Key，无需重启。2026-10-30 用户指定默认地址为 `https://api.ikuncode.cc`，页面不再要求输入接口地址。密钥只进入供应商请求头，不进入模型请求正文；管理端提交新 Key 后不回显原值。此前环境变量配置由下述一次性导入命令迁移。

目录读取 `{baseURL}/v1beta/models`，处理分页，提供 `ikun:gemini-*` 候选。2026-11-12 用户要求取消模型目录的过度拦截：ikun Gemini 取消原有的专用模型黑名单与 `generateContent` 过滤；ikun Claude 取消容量大于零与仅限 Opus 的硬拦截，容量缺失时同样记为未知并由看板阈值控制压缩，使 Sonnet 等全量 Claude 模型可被正常拉取和选用；OpenRouter 取消输出模态与名称长度过滤，仅保留必需的 tools 参数检查。Gemini 与 Claude 目录不提供工具能力证明，候选的实际能力以调用结果为准。容量元数据缺失时显示未知，不猜测容量；价格与实际费用未返回时也显示未知，不套用 OpenRouter 价格或记为零。已知的 `inputTokenLimit` 是独立输入上限，不再扣除输出预算；`outputTokenLimit` 已知时直接作为请求的最大输出额度，未知时不发送 `maxOutputTokens`。

每次请求使用 `POST /v1beta/models/{model}:streamGenerateContent?alt=sse`（2026-10-30 起改为流式，见 [05](05-main-runtime.md#模型调用)）。`ikun:` 仅保存在配置与日志，原生请求路径使用真实模型名。Main 和压缩共用路由与请求日志。Gemini 的工具声明、调用与结果转换在供应商边界完成。原生 `content.parts` 连同 `thoughtSignature` 存入已有消息 JSON，重启及工具续接时传回同一模型；其中只有签名、没有数据的空段会在回传前并入前一段（流式分片与存量内容都适用），否则供应商会以缺少 data 拒绝请求。迁入其他模型的工具历史使用 [Google 官方支持的签名占位值](https://ai.google.dev/gemini-api/docs/generate-content/thought-signatures)；切回 OpenRouter 时移除 Gemini 专属元数据。

Gemini 3、4 的正常请求沿用 Aether 的高推理强度，压缩使用低强度。Gemini 2.5 正常请求使用动态推理预算，压缩使用 128 Token 的推理预算。响应只把非 thought 正文和工具调用交给运行时。输入用量使用 `promptTokenCount`，输出用量合并 `candidatesTokenCount` 与 `thoughtsTokenCount`；原始响应仍单独保存。

用户在写代码前确认以下状态全部可达：凭证缺失或失效、目录或请求失败、模型下架或元数据缺失、上下文超限或输出截断、无效响应或工具调用、切换模型后的历史不兼容。处理集中在环境变量和供应商边界。HTTP 429 和 5xx 沿用现有重试，其余 HTTP 错误直接失败。被拦截、截断、空响应或格式错误不执行其中的工具。失败的压缩不写入摘要，保留原历史，不增加分块或递归压缩。

两家目录并行读取，故障提示按渠道返回。一个渠道目录失败不阻断另一个渠道的选择；保存时要求所选模型出现在当前目录，保留原来的事务、版本冲突校验和重启持久化行为。无需数据库迁移。

本地验证使用独立 PostgreSQL 数据库、真实后端进程与受控 Gemini HTTP 接口，覆盖目录分页、专用模型排除、容量缺失保存为 NULL、配置冲突与重启持久化、Main 与 Subagent 的工具续接、签名保留、强制交付、Gemini 模型间切换、推理 Token 合并、未知费用、压缩成功与失败，以及截断、拦截、无效工具、401、503 重试和目录故障。In-App Browser 完成模型配置与 Subagent 跟随 Main 的保存验收。Go build、vet 和管理端语法检查通过，未新增测试文件。验收使用受控接口，不代表真实 ikun 服务验收；本地缺少 Gemini 地址与密钥，真实联调仍待完成。

## 服务凭证管理（2026-10-30）

用户提出“我希望能在看板管理所有apikey”，确认采用加密存储、完整 Key 不回显、修改从下一次请求生效的方案，并明确“只有一个管理员”。服务配置不新增多管理员的并发保存协议或角色系统。页面管理整个部署共用的六组服务：OpenRouter、ikun Gemini、Resend、Serper、Parallel、EveryInfra。Resend 同时保存发件人，其他服务只需填写 Key。

用户随后要求 Gemini 地址无需手填，并指定 `https://api.ikuncode.cc`。该地址由后端统一提供，服务配置页移除地址输入框。新配置、旧空配置和旧环境变量导入都使用这一默认值；已有显式线路仍保留，避免覆盖旧部署的选择。模型目录与实际模型请求共用生效地址，分别追加 `/v1beta/models` 和 `/v1beta/models/{model}:streamGenerateContent?alt=sse`。

默认地址已在隔离后端验证：只提交 Key 即可保存，旧空地址读取补默认值，旧环境变量仅有 Key 时也能导入。In-App Browser 已完成只填 Key 的页面保存验收。本地 Gemini 地址已保存为用户指定值，原 Key 保持不变。

选择理由是让自行部署者先配置管理员与基础设施，再在看板补齐业务服务。缺少供应商 Key 不再阻止后端启动。管理员身份、数据库连接与加密主密钥仍由部署端配置，聊天邮箱登录不承担首次配置职责。

`00015` 新增 `service_settings`。API Key 使用 Go 标准库 AES-256-GCM 加密，随机 nonce 与认证标签随密文保存，并以服务名称作为附加认证数据，密文不能在不同服务间互换。`SERVICE_ENCRYPTION_KEY` 是 Base64 编码的 32 字节主密钥，dev 与 prod 均必填，用 `openssl rand -base64 32` 生成。它不进入数据库，不能用管理员密码代替，也不能在已有密文后随意重新生成。数据库备份与原主密钥都需要保留，丢失主密钥后只能重新输入各供应商 Key。

看板只返回配置状态、末尾四位、配套字段和更新时间。“已保存 · 未验证”不表示供应商权限、额度或即时可用性已经验证。新 Key 只用于当次提交，不保存在浏览器持久存储中，提交结束后清空输入框。单条凭证无法解密时显示“无法解密”，管理员仍可替换或清除。

| 接口 | 行为 |
| --- | --- |
| `GET /admin/services` | 返回六组服务的脱敏状态，绝不返回密文或完整 Key |
| `PUT /admin/services/{service}` | 保存单个服务。`api_key` 省略或 null 保留原值，空字符串清除，非空替换。`base_url`、`email_from` 省略时保留 |

两个接口使用已有独立管理会话并返回 no-store。管理端代理仅开放固定六个服务路径。更改日志只记录服务名称、操作及管理会话 ID，不记录提交正文。保存不发模型请求或测试邮件，供应商拒绝凭证时由实际请求返回错误并记录原有调用结果。

模型目录、Main、压缩、邮件和联网工具均在准备供应商请求时读取数据库，没有凭证缓存。已取到凭证的进行中请求继续完成，随后准备的请求读取新值。数据库读写失败或解密失败时返回错误，不使用旧环境变量兜底。清除操作保留空记录，后续使用该服务时报未配置。所有第三方服务凭证（除由部署环境注入的 `OPENROUTER_API_KEY` 外）统一在看板填写与维护（早期的 `cmd/import-services` 迁移命令已于 2026-11-27 移除）。

独立数据库已验证 `00015` 的 Up、Down、Up，密文落库与脱敏返回、导入幂等、清除不恢复、非法输入不改原值、运行中替换 Key、六家服务的实际请求读取新值、跨服务密文与错误主密钥拒绝解密、恢复原主密钥、数据库故障和缺少主密钥。真实后端通过受控 HTTP/TLS 接口验证请求，Resend 验证未向外发送邮件。In-App Browser 完成服务页与保存新 Key 后仅回显末尾四位的验收。未新增测试文件。

本地开发库已执行 `00015`，已有 OpenRouter、Serper、Parallel、EveryInfra 四组 Key 加密导入成功，旧服务变量已从本地 `.env` 移除。ikun Gemini 与 Resend 未配置。原后端和看板已重启运行此实现，健康检查通过；尚未提交或推送。

验收中也观察到长上下文的输入费用超过 OpenRouter 账户余额而返回402。输出上限只能减少输出预留，不能消除输入费用；短上下文验收通过不代表该账户当前能够承担任意历史对话。


## 自动压缩配置（2026-10-26，开发中）

“模型配置”页新增距上次回答的小时数与上下文 Token 阈值，默认分别为 6 和 200,000。前者接受 1–8760 的整数，后者接受 1000–2000000 的整数。两个值与模型选择一起保存到 `model_settings`，沿用版本冲突校验，重启后保留。满足任意条件，在下一次有任务、调用模型前检查并压缩，空闲期间不发摘要请求。

2026-11-03，用户要求所有模型的自动压缩阈值都能在看板配置：取消 ikun Gemini 固定 400,000 的例外（2026-10-30 确认、现被本条取代），OpenRouter 与 ikun Gemini 共用看板同一个 `compact_at_tokens`，仍受各自已知输入容量上限封顶，理由是阈值该由管理员按实际使用统一调整，而不是按渠道写死在代码里。同页另新增“请求输出上限”填写项，与模型、压缩阈值同一次保存、同一版本校验，语义见上文输出上限段。

模型调用列表增加用途，区分 Agent 推理与上下文压缩。压缩详情显示原因、压缩前 Token（上一次同模型成功请求的官方 `prompt_tokens`）和覆盖序号，实际输入输出用量与费用仍取供应商响应；压缩后的大小即下一次 Agent 请求的官方用量，在那条调用中查看。旧历史不删除，摘要不进入用户聊天消息流。触发与恢复规则见 [02](02-data-model.md#自动压缩触发2026-10-26开发中)。

### 自动压缩本地验证

`00011` 在独立 PostgreSQL 数据库完成 Up、Down、Up，sqlc 重新生成，Go build、vet、现有 race 检查与 PostgreSQL 集成检查通过；管理端 JavaScript 语法检查通过。没有新增测试文件。

真实 OpenRouter 模型验收覆盖容量触发、Main 回答超过 6 小时后等待新任务再触发、Subagent 独立压缩，以及按较小容量分批压缩。摘要请求期间追加消息，后续回答同时保留历史代号与新要求，待读队列清空，聊天接口没有返回内部摘要。长回合压缩后没有重复投递结果。

另验证空闲用户不产生压缩请求、同一超时条件只处理一次、模型请求失败时旧消息内容与摘要数量不变，以及遗留的进行中压缩调用恢复为 interrupted，未提交摘要不被当成已完成。最初过小的输出预算曾产生截断摘要，已改为保留模型输出预算、降低推理强度并单独约束摘要正文长度；截断结果未保存。

In-App Browser 验证默认值、修改与保存，以及刷新和服务重启后配置保留。API 验证非法阈值返回 400、过期版本返回 409。验收用阈值最后恢复为 6 小时和 200,000 tokens。当前本地数据库已迁移并启用该实现，未提交或推送。容量判断仍是请求前估算与响应后校准，不能解释为精确的供应商请求前计数；单个完整工具组超过摘要模型容量时保留历史并报错。

## API 额度面板（2026-10-30）

用户要求为看板添加“各个 API 额度还剩多少”的面板，并选择运行概览与服务配置两处都显示：概览页新增「API 额度」面板汇总六个服务，服务配置页每张卡片再显示该服务的额度明细，两处共用同一次查询。后端新增 `GET /admin/quotas`（独立管理会话、no-store，管理端代理同步放行），用已保存的 Key 并行向各供应商实时查询，一家慢或失败不影响其他家；概览页一分钟内复用上次结果，面板上的「刷新额度」可强制重查。

各供应商能查到的口径不同，按其官方接口如实展示，不估算、不伪造：OpenRouter 优先读账户已购额度与累计用量（`/api/v1/credits`），普通 Key 无管理权限时退回读这把 Key 的消费上限（`/api/v1/key`），未设上限则明确无法查询账户余额；ikun Gemini 读 New API 的令牌额度接口（`/api/usage/token/`），并按站点公开的 `quota_per_unit` 与展示计价单位换算，令牌不限额且未开放账户查询时只说明 Key 不限额；Resend 读 `/usage` 的月度邮件剩余（需要全权限 Key，发送专用 Key 会被拒并如实显示）；Serper 读 `/account` 的剩余次数；EveryInfra 读 `/api/v1/account` 的钱包总余额并附付费／赠送拆分。Parallel 的余额接口只接受账户 OAuth 令牌、不接受产品 API Key，因此不发起必然被拒的调用，直接标注无法用当前 Key 查询、请在其平台查看。

未配置、无法解密、查询失败与无法查询是分开的状态；供应商响应正文不进入看板与日志，错误只显示 HTTP 状态类别。额度数字以供应商返回为准，不与本地 `model_calls` 的费用统计互相推导。

本地已用真实配置验证：OpenRouter 返回账户剩余（验收时约 $0.67／已购 $40）、Serper 返回 1,089 次、EveryInfra 返回 $9.02 并附近 24 小时消费、ikun 返回 Key 不限额、Resend 未配置、Parallel 无法查询，六种状态与页面展示一致；未登录访问返回 401。Go build、vet 与管理端语法检查通过，未新增测试文件。尚未提交或推送；正式部署仍在运行旧后端与旧看板代理，重启后才生效。

### Cloudflare R2 附件存储（2026-11-30 移出管理看板）

2026-11-30，用户确认 Cloudflare R2 属于部署级基础设施而非业务 API Key，从管理看板「服务凭证」中移除（迁移 `00075_remove_cloudflare_r2_service.sql` 清理 `service_settings` 中的 `cloudflare_r2` 并收紧 `CHECK` 约束），改为通过部署环境变量 `R2_ACCOUNT_ID`、`R2_BUCKET`、`R2_ACCESS_KEY_ID`、`R2_ACCESS_KEY_SECRET` 配置并在后端启动时初始化复用客户端。用量和账单仍在 Cloudflare 控制台查看。

## 看板改用 TanStack Start（2026-11-03）

用户要求「看板也用 TanStack Start」，随后澄清范围：只把 `admin/` 改造成 TanStack Start，其他不变。据此：

- `admin/` 从零依赖的原生三件套（`public/app.js` 命令式 DOM + CSS + HTML）改为与聊天端同款的 TanStack Start + React + TypeScript：文件路由与 SPA 模式，构建时预渲染 HTML 外壳，管理员登录与数据都在浏览器中恢复。依赖版本与 `frontend/` 对齐并固定在 `admin/pnpm-lock.yaml`（2026-11-25 起由 `package-lock.json` 切换为 pnpm 10），Node.js 最低版本随之升到 22.12.0。
- 五个页面（运行概览、模型调用、运行过程、模型配置、服务配置）、管理员密码登录与独立管理会话、筛选与 15 秒自动刷新、调用详情的请求／响应 JSON、时间线展开状态与全文保留、ID 复制等行为逐项对齐改造前；样式沿用原 CSS（移入 `src/style.css`），配色与布局不变。页面按职责拆成 `AdminApp` 与各页组件，接口类型集中在 `src/api.ts`，替代原先无类型的裸 JSON 拼 DOM。
- 运行与部署形态不变：仍是独立目录、独立 Node 服务与独立域名。`server.mjs` 继续用 Node 内置 HTTP 托管静态产物并按固定白名单代理 `/api`（含大响应流式转发与安全响应头），只是静态目录从 `public/` 换成构建产物 `build/web/`，未知无扩展名路径回退预渲染的 `index.html`。Start 外壳含内联脚本数据，CSP 的 `script-src` 因此放行 `'unsafe-inline'`，其余指令不变。顺带补上代理白名单遗漏的 `aliyun_oss` 服务保存路径（页面早有 OSS 卡片，此前经代理保存会 404）。
- 生产镜像 `infra/prod/Dockerfile.admin` 改为多阶段构建：构建阶段 `pnpm install --frozen-lockfile && pnpm run build`（2026-11-25 起由 npm 切换为 pnpm），运行阶段只带 `server.mjs` 与 `build/web`，仍以非 root 的 node 用户运行。根目录 `make admin` 与 `start.sh` 增加看板构建步骤。
- 不采用 SSR、也不并入 `frontend/`：看板数据都在管理员登录后经 `/admin/*` 读取，无服务端直出需求；并入聊天应用会打破管理员入口与聊天入口的隔离。曾一度误按「并入 frontend 改成用户看板」动手（新增 `/me/*` 接口与 `/dashboard` 页、删除 `admin/`），已在本次改造开始前全部撤销，后端 `/admin/*` 接口与管理员能力未受影响。

### 随聊天端统一迁移至 Vite+ + TanStack Router（2026-11-27）

2026-11-27，用户确认将 `frontend/` 与 `admin/` 一并从 Rsbuild 迁移至 **Vite+（`vite-plus`）+ TanStack Router** 纯静态 SPA：

- 移除 `@rsbuild/*` 与 `@tanstack/react-start`，改用 `vite-plus`、`@vitejs/plugin-react` 与 `@tanstack/router-plugin/vite`（`vite.config.ts`），以标准 `index.html` + `src/main.tsx` 为入口，继续保留文件路由与自动生成的 `src/routeTree.gen.ts`。
- 构建只输出单一静态目录 `build/web`（不再生成 `build/server` 或 `.tanstack/`）；`admin/server.mjs` 因不再需要承接 Start 预渲染出的内联脚本，CSP 的 `script-src` 收紧为 `'self'`（移除 `'unsafe-inline'`）。
- 依赖版本与 `frontend/` 对齐并固定在 `admin/pnpm-lock.yaml`，Node.js 最低版本随 `vite-plus` 对齐为 `^22.18.0 || ^24.11.0 || >=26.0.0`；`pnpm run check` 运行 `vp check --no-fmt && node --check server.mjs`，`pnpm run format` 运行 `vp fmt`。`infra/prod/Dockerfile.admin` 与独立部署形态保持不变。

### 数据层与状态全面迁移至 Effect 4 + `@effect/atom-react`（2026-11-27）

同日随聊天前端一并将 `admin/src/` 迁至 **Effect 4 + `@effect/atom-react`**（`server.mjs` 因生产镜像运行阶段不带 `node_modules` 继续保持零依赖纯 Node ESM）：

- `src/api.ts`：以 `Schema` 定义全部后端管理接口响应并消除 `as T` 强转；用 `Data.TaggedError` 明确区分 `AdminAuthError`（401）、`AdminForbiddenError`（403）、`AdminHttpError`、`AdminNetworkError` 与 `AdminDecodeError`；基于 `effect/http`（`FetchHttpClient`）与 `AdminTokenStorage` 提供纯 Effect `AdminApi` Service。
- `src/state.ts`：通过 `Atom.runtime(AdminLive)` 集中管理管理员会话校验/登出、401/403 统一权限失效回落、运行过程并发拉取（`Effect.all`）与 15 秒 `Schedule` 自动刷新、分页/单条全文加载、以及配置页三组数据（运行参数、自定义模型供应商、服务凭证与额度）和写操作；组件直接订阅 Atom，移除原先层层透传的 `refreshKey`、`onAccessLost`、`onLoadingChange` 回调及手写 `AbortController` / `generation` 竞态计数。
