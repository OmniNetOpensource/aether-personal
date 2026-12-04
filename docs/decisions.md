# 决策总览

所有已确认选择的一览表与待确认问题。每项选择的详细说明、理由与用户原话在 [架构 Wiki](wiki/README.md) 的对应主题页中。

记录始于 2026-10-14（Asia/Shanghai）。

## 协作约束

- 技术实现由开发者判断；仅产品决策询问用户，一次讨论一个问题。用户在 2026-10-22 明确用此规则替代此前“任何微决策先询问”的要求，原话为“不要问我这种技术问题，问我产品决策问题就行”。
- 用户没说改就不要改：先核对现状、汇报结论与建议，等用户明确说改后再动代码。2026-11-12 起，已确认的代码修改可以同时更新与之对应的文档，使文档与实现保持一致；与本次改动无关的文档不改，单独修改文档仍须用户明确要求。用户在 2026-10-29 明确「没说改就不要改」，2026-11-12 放宽文档同步，详见 [01](wiki/01-overview.md#本地开发)。
- 交付范围是整张架构图的全部内容。
- 实现逻辑时同时考虑 dev 和 prod 环境。
- 变量名称必须直观，禁止使用抽象的变量名。
- 写代码时，每个小模块（文件、类型、函数／方法、组件，以及函数内可独立理解的一段逻辑）前须写一两句注释，说明它负责什么、为什么存在，方便人类顺着注释逐个模块阅读；注释不逐行复述代码。用户在 2026-10-28 明确要求记下此规则，详见 [01](wiki/01-overview.md#代码注释)。
- 每个手写源文件第一行写文件头注释，一两句说清文件职责；改文件时职责变了就同步更新文件头。范围不含 sqlc 生成代码、历史迁移与 JSON 等文件。用户在 2026-10-28 确认此范围，详见 [01](wiki/01-overview.md#代码注释)。
- 完成需求时不再列出可能的报错和失败状态、交由用户确认哪些走得到。用户在 2026-10-30 取消 2026-10-28 建立的「写代码前预期核对」。失败处理由开发者按编码原则判断；2026-11-06 改为不做防御性编码、错误逐层向上抛，由最外层统一记录并决定如何呈现。详见 [01](wiki/01-overview.md#写代码前的预期核对)。
- agent loop 分为请求前、请求、请求后三个阶段，分别位于 `before_request.go`、`request.go`、`after_request.go`；修改前先说明改动属于哪个阶段，阶段之间只通过 `modelRequest` 与 `chatResponse` 交接，循环主体 `runner.go` 不放业务逻辑、修改它须单独确认。用户在 2026-11-08 明确要求，详见 [05](wiki/05-main-runtime.md#agent-loop-三阶段2026-11-08)。
- 2026-11-19，Main 和 Subagent 通过 `compact(reason, focus)` 主动交接上下文。配置阈值触发一次提醒，容量保护仍可强制压缩。摘要沿用发起步骤的模型、工具与历史前缀，末尾复用 compact prompt；压缩输入截止于发起步骤已看到的消息，以便复用缓存并保留新输入。详见 [运行时](wiki/05-main-runtime.md#当前上下文压缩规则2026-11-19)。
- 2026-12-02 更新：彻底删除进行中的 compact（`compact(reason, focus)` 工具、主动压缩提醒线 `compact_reminder` 与请求前 95% 容量保护自动压缩），**只保留 Main 最终回答落库后的回复后热压缩（`hot_compact`）**；迁移 `00076_drop_in_flight_compact_columns.sql` 同步删除 `model_settings.compact_at_tokens` 与 `steps.input_sequence`，管理看板只保留热压缩触发线（默认 60,000 tokens），`ListAgentContextRows` 过滤历史 `compact_reminder` 消息，保留历史 `steps.purpose = 'compact'` 约束与看板统计兼容。理由是执行中途不打断任务流程，常规压缩统一在回复后复用热前缀完成，且每轮请求减少 3 次读库与 1 次写库。详见 [运行时](wiki/05-main-runtime.md#当前上下文压缩规则2026-11-19)。
- 2026-11-26 更新（2026-12-02 保留其中的回复后热压缩机制，移除主动提醒线）：Main 最终回答落库并推送聊天后，若当轮输入已达热压缩触发线（默认 60,000 tokens）且未进入停机排空，直接在请求后阶段持有当前 Main 租约立即执行热压缩，不再等待倒计时或脱离租约运行（`00070_drop_hot_compact_delay_seconds.sql` 移除等待秒数配置与看板字段，同步清理仅服务于等待期取消的 `agent:input` 广播）。理由是线上实测 Neon 隐式缓存经常 75–120 秒即被淘汰，等待倒计时容易踩空且无租约并发会导致快聊时热压缩作废白烧费用；改为持租约立即执行可吃满热缓存、零作废，期间追问自然排队并在压缩落盘后由同一 Runner 接续，WebSocket 同步以 `status.Thinking && HasActiveLease` 控制思考气泡在静默压缩时不虚亮、追问时即亮。详见 [运行时](wiki/05-main-runtime.md#当前上下文压缩规则2026-11-19)。
- 回归测试与本地验证边界：仅在修复 bug 时将复现条件与背后的不变量沉淀为对应模块的单元测试或属性测试并运行 `go test`；新功能开发与重构不写测试文件；不做临时验证脚本或端到端验证，不为验证起临时数据库或后端进程，新迁移也不在本地执行、回滚、再执行；编译与静态检查（`go build`、`go vet` 等）照常运行。2026-10-23 曾要求禁止写测试文件、2026-11-09 扩展为不做任何本地测试类验证；2026-11-30 放开修 bug 时的回归测试，2026-12-04 明确仅限修 bug 并清理非 bugfix 测试文件，详见 [01](wiki/01-overview.md#回归测试与本地验证边界2026-12-04-更新)。
- 提交时采用小规模、自包含的 commit。用户在 2026-10-23 明确要求记下此规则。

## 已确认选择

### 项目与工程

| 事项 | 选择 | 详见 |
| --- | --- | --- |
| 项目定位 | 2026-10-30 改为以维护者自用为主的开源 personal agent，其他人也可自行部署或使用维护者实例；不再以企业 fork 服务其终端用户为首要目标 | [01](wiki/01-overview.md#项目定位) |
| 项目名称 | `aether-personal` | [01](wiki/01-overview.md#代码托管) |
| 用户删除 | 仅管理员可删除，用户不能自行删除 | [01](wiki/01-overview.md#项目定位) |
| 管理后台 | 2026-10-26 纳入本仓库 `admin/`，独立运行与部署；2026-11-03 改用 TanStack Start SPA；2026-11-27 随 `frontend/` 一并迁至 Vite+ + TanStack Router 纯静态 SPA 与 **Effect 4 + `@effect/atom-react`**（`server.mjs` 保持零依赖纯 Node）；2026-11-17 移除 `model_calls` 表（`00059`）与请求详情弹窗；2026-12-04 彻底移除看板「配置」页，变为 100% 纯运行过程观测台（部署级 ChatGPT OAuth 改由本机 `scripts/chatgpt-auth.py` 授权） | [08](wiki/08-admin-observability.md#移除管理看板配置页并统一迁回环境变量2026-12-04) |
| Agent 运行过程 | 2026-10-30 新增“运行过程”页；按时间降序（最新在上）显示输入、推理、工具调用与结果（含按需签名的截图）、压缩摘要、定时与闲置触发节点、Subagent 回报和不可见指令，支持在 Main 与各后台 Subagent 间切换与一键跳转，长内容截断后按需加载；2026-11-17 随 `model_calls` 移除不再展示请求/响应 JSON 详情；2026-11-25 基于 `steps`（含新增的 `cached_input_tokens`）恢复顶部 5 卡用量汇总（步骤数、输入 Token、缓存命中率、输出 Token、费用）与时间线单步 Token/缓存/费用展示 | [08](wiki/08-admin-observability.md#agent-运行过程2026-10-30) |
| API 额度面板 | 2026-10-30 新增，2026-12-04 随看板配置页一并移除（删除 `GET /admin/quotas`；服务 Key 已迁至部署 `.env`，余额按需由 Agent 直接查询） | [08](wiki/08-admin-observability.md#移除管理看板配置页并统一迁回环境变量2026-12-04) |
| Main Agent | 逻辑概念，不对应常驻进程或容器 | [01](wiki/01-overview.md#main-是逻辑概念) |
| 任务（已删除） | 2026-11-13 整体移除：`tasks` 表（`00058`）、三个任务工具、收尾提醒轮以及前端任务进度胶囊与浮层全部删除；理由是每条简单请求先登记再改状态的 2~3 轮工具调用开销过高、影响响应速度与日常体感，多目标并行直接交由上下文与 `spawn_subagent` 处理。此前 2026-11-06 新增、2026-11-07 增设收尾提醒、2026-11-12 新增前端展示及 `00055` 放开并发的历史记录保留供追溯 | [11](wiki/11-tasks.md) |
| 仓库组织 | 同一仓库：`backend/`、`frontend/`、`admin/`、`infra/`、`docs/` | [01](wiki/01-overview.md#工程组织) |
| 前端框架与平台 | 2026-11-27 确认 `frontend/` 与 `admin/` 统一迁移至 **Vite+ + TanStack Router + React 19 + TypeScript** 纯静态 SPA，并全面引入 **Effect 4（`effect`）+ `@effect/atom-react`**（取代 2026-11-25 纯 Rsbuild 手写路径分发及 `admin/` 原 TanStack Start 预渲染壳）：所有接口/WebSocket 协议以 `Schema` 强校验解码、错误走 `Data.TaggedError`、通信与会话以纯 Effect Service + Layer 独立于 React 实现，React 侧仅做视图渲染与细粒度 Atom 订阅（保留未来平滑对接 `@effect/ui` 正式版的解耦边界）；2026-12-04 确认在 `frontend/` 渐进引入 **Tailwind CSS v4**（`@tailwindcss/vite`），通过 `@theme inline` 映射 `palette.css` 语义令牌供新增/改造组件使用；桌面与移动 PWA 共用，登录与聊天继续由 Go WebSocket 提供 | [01](wiki/01-overview.md#第一层web-与-pwa-前端)、[03](wiki/03-auth.md#远程记忆-mcp-oauth-212026-11-25) |
| 移动端交付 | 2026-10-27 改为 PWA 取代原生宿主；2026-10-28 删除页面安装按钮，使用浏览器自带安装入口；2026-11-27 确认移除 Service Worker、离线外壳缓存及构建期 `sharp` 切图脚本（`scripts/build-pwa.mjs` 与 `PwaControls.tsx`），保留 `manifest.webmanifest` 与预生成提交进仓库的静态 PNG 图标（`public/icons/`）以继续支持添加到主屏幕独立窗口打开 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 客户端界面与验收 | React Web 保留现有 Poke 式 IM：全屏消息列表与输入框，无联系人栏或顶部栏；右上角悬浮圆形入口依次为按工作区绑定条件显示的「查看电脑」、2026-12-02 确认新增的「共享文件」浮层（集中查看对话中双方收发的全部文件与图片，支持分类/文件名筛选、预览下载与查看原消息上下文）、「搜索历史聊天」以及 2026-11-11 确认新增的「账号与退出登录」小浮层；2026-11-25 移除未接通的对话分享前端与本地设计画布 `src/design/` | [01](wiki/01-overview.md#第一层web-与-pwa-前端)、[04](wiki/04-messaging.md#历史消息) |
| 消息列表滚动 | 2026-11-03 改为虚拟滚动（2026-11-26 由 `react-virtuoso` 改为 `@tanstack/react-virtual`）：只挂载视口附近的消息，贴底、上翻停留、加载历史保持位置和引用回看不变；发送不把正在看更早消息的列表拉回底部。2026-11-19 增加远端消息回收：主列表在首屏和停在最新底部时只保留最近 30 条并回退翻页游标（再次上翻按需重拉）。2026-11-25 简化为直接切换折叠高度、历史搜索上下文窗口改回普通滚动容器；2026-11-26 切换 `@tanstack/react-virtual` 并显式控制单条尺寸变化补偿（展开锁消息顶部、收起锁按钮与下方内容），解决原地展开/收起跳动 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 前端构建 | Node.js `^22.18.0 || ^24.11.0 || >=26.0.0` + pnpm 10 锁文件，2026-11-27 起全仓前端（`frontend/` 与 `admin/`）统一使用 Vite+（`vp build` / `vp dev` / `vp check --no-fmt` / `vp fmt`），直接打包纯静态 `index.html` 与资源到 `build/web`（均不再生成 `build/server`），并由 Oxfmt 替代 Prettier | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 客户端显示名称 | 统一显示为小写 `aether`。npm 工程名为 `aether-personal` | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 产品图标 | 2026-10-26 用户提供的深绿背景黄色毛绒角色原图；用于客户端登录、Web 图标和管理看板品牌标识 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 基础配色 | 2026-10-26 随产品图标统一为森林绿、奶油白与柔黄；覆盖聊天客户端及管理看板 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 暗色模式 | 2026-11-04 用户要求添加；实现默认跟随系统，聊天端与管理看板同步适配深色表面、文字、代码高亮及浏览器主题色，保留森林绿与柔黄品牌配色 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| Markdown 渲染 | 2026-11-02 对齐 Aether Start：unified / remark、中文与 GFM、KaTeX 和代码复制；2026-11-27 改用随入口加载的 GPU Lexer 高亮，沿用当前主题；整条消息解析，不引入流式动画 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 客户端字号 | 2026-10-28 整体放大一档：正文与输入框 18px，辅助文字同步增加 2px，行高相应增加 | [01](wiki/01-overview.md#第一层web-与-pwa-前端) |
| 助手消息宽度 | 2026-11-02 改为 `width: fit-content`、`max-width: 100%`，短回复按内容收缩，长回复不超出消息区域，保留外层 margin、留白和消息间距 | [04](wiki/04-messaging.md#助手消息宽度) |
| 聊天输入框 | 透明外围浮层，混排文字、引用、图片与（已绑定工作区账号的）任意工作区文件；2026-12-04 起已绑定工作区账号单次粘贴超过 4,000 字符或 100 行纯文本自动转为 `.md` 文件附件入托盘；断线重连期间显示轻量连接状态提示 | [01](wiki/01-overview.md#第一层web-与-pwa-前端)、[04](wiki/04-messaging.md#引用图片与多模态输入框)、[07](wiki/07-sandbox.md) |
| 本地 Web 接入 | Go 用 `FRONTEND_DIR` 提供构建产物，与 HTTP API、WebSocket 同源；根目录 `make dev` 启动 | [01](wiki/01-overview.md#本地开发) |
| 后端 | Go `1.27.2`，标准库 `net/http`，`log/slog` | [01](wiki/01-overview.md#技术栈) |
| Go 模块路径 | `github.com/OmniNetOpensource/aether-personal/backend` | [01](wiki/01-overview.md#技术栈) |
| 数据库访问层 | `pgx v5.11.0 + sqlc v1.31.1` | [01](wiki/01-overview.md#技术栈) |
| 配置来源 | 2026-12-04 更新：基础设施、加密主密钥、全局热压缩阈值（`HOT_COMPACT_AT_TOKENS`）、Cloudflare R2（`R2_*`）与全部第三方服务凭证（`OPENROUTER_API_KEY`、`GEMINI_API_KEY`、`SERPER_API_KEY`、`PARALLEL_API_KEY`、`EVERYINFRA_API_KEY`、`ALIYUN_FC_API_KEY`）统一由部署环境变量提供（同日移除不再使用的 `RESEND_*`）；数据库仅保存用户个人模型选择（`user_model_settings`）与需要动态轮换刷新的 ChatGPT OAuth 令牌（`chatgpt_oauth`） | [08](wiki/08-admin-observability.md#移除管理看板配置页并统一迁回环境变量2026-12-04) |
| 服务凭证与模型渠道 | 2026-12-04 更新：移除看板服务凭证表 `service_settings` 与自定义模型供应商表 `model_providers`（迁移 `00081`）以及 Claude 原生协议 `llm/claude.go`，仅保留内置 OpenRouter、官方 Google Gemini 与 ChatGPT 订阅三个模型渠道；静态服务 Key 在启动时从环境变量校验加载，ChatGPT 订阅由维护者本机运行 `scripts/chatgpt-auth.py` 授权并加密存库 | [08](wiki/08-admin-observability.md#移除管理看板配置页并统一迁回环境变量2026-12-04) |
| 健康检查 | `GET /healthz`，同时探测 PostgreSQL 与 Redis 连通性，供 Caddy 主动健康检查在单容器重启或异常时自动切流 | [01](wiki/01-overview.md#后端骨架-已实现) |
| 监听端口 | `PORT`，默认 `8080` | [01](wiki/01-overview.md#配置) |
| 本地 dev 基础设施 | Docker Compose，PostgreSQL `${POSTGRES_PORT:-5432}` 与纯内存 Redis `${REDIS_PORT:-6379}` | [01](wiki/01-overview.md#后端骨架-已实现) |
| 本地常用命令 | `backend/Makefile` | [01](wiki/01-overview.md#后端骨架-已实现) |
| 代码托管 | GitHub `OmniNetOpensource/aether-personal`，公开，Apache-2.0，提交使用 noreply 邮箱 | [01](wiki/01-overview.md#代码托管) |
| 开发分支 | 2026-10-27 用户要求默认直接在最新 `main` 开发，不自行创建独立开发分支；公开仓库推送仍需授权 | [01](wiki/01-overview.md#代码托管) |
| 部署方式 | 通用 Docker Compose；维护者实例使用 Cloudflare Workers Static Assets 托管 Web，阿里云新加坡单机运行两个对等无状态 Go 后端容器（`api-1`、`api-2`）、纯内存 Redis 8 与 PostgreSQL 18，由 Caddy 轮询及健康检查，零新增云服务账单 | [09](wiki/09-deployment.md) |
| 业务 API 路由前缀 | 2026-12-02 确认将全部前端业务 API 与 WebSocket 统一收口至 `/api/*`（`/api/auth/*`、`/api/messages/*`、`/api/ws`、`/api/shares/*`、`/api/uploads/presign`、`/api/sandbox/desktop*`、`/api/memory-files*`、`/api/oauth/{authorize/*,connections*}`），Cloudflare Worker 与本地 Vite 代理按 `/api/*` 整段转发、不再手写逐条业务白名单；根路径仅保留 `/healthz`、外部 OAuth 2.1 / MCP 协议端点、`/admin/*`（隔离）与 SPA 外壳，并由 Go 单测守住契约一致性 | [09](wiki/09-deployment.md#本地准备) |
| Push 自动发布 | 2026-11-30 确认彻底瘦身发布链路：统一只走 GitHub Actions（`main` push 或手动触发），移除本机 `make publish` / `scripts/publish.py`，改由 `docker/build-push-action` 推送镜像至 `ghcr.io`（`type=gha` 自动层缓存），主机侧 `scripts/deploy-host.sh` 收敛为固定目录 `/opt/aether-personal/prod/`，增量 `docker compose pull` 后执行 MVCC 在线热备、`goose up`、双后端（`api-1` → `api-2`）零停机滚动切换、`caddy reload` 及 Cloudflare 原子切流与公网核验（取代 2026-11-03 的本机直发与 `docker save`/`scp` 搬运方案） | [09](wiki/09-deployment.md#push-后自动发布ghcr--固定目录滚动更新) |
| 发布备份与镜像清理 | 2026-11-30 确认由主机脚本在发布验收全部通过后自动保留最近 3 份 `pre-*.dump` 快照并执行 `docker image prune -af` 清理无用旧镜像，替代此前依赖本机下载异机副本触发的手工轮换，防止长期纯 CI 发布写满磁盘；发布前仍保留磁盘余量检查 | [09](wiki/09-deployment.md#push-后自动发布ghcr--固定目录滚动更新) |
| 维护者 Web 域名 | 2026-10-26 确认 `aether.forkicks.fun`，公众开放注册 | [09](wiki/09-deployment.md) |
| 模型与发信费用 | Key 由实际部署者配置，费用由部署者承担；维护者实例由维护者承担 | [01](wiki/01-overview.md#模型服务与费用) |
| 项目资料 | `README.md`、`docs/architecture.mmd`、`docs/wiki/`（自包含的详细说明）、`docs/decisions.md`（本总览） | [Wiki](wiki/README.md#维护) |

### 数据

| 事项 | 选择 | 详见 |
| --- | --- | --- |
| 数据库 | PostgreSQL 18（镜像暂留 `pgvector/pgvector:pg18`，向量扩展删除后换官方 `postgres:18`），主键 `uuidv7()` | [02](wiki/02-data-model.md#通用规则) |
| 消息列表 | 只有 Agent 拥有消息列表，通信消息与上下文共用 `messages` 表；不建 `agents`、`runs`、`events`、`compactions` 表 | [02](wiki/02-data-model.md) |
| 表 | `users`、`subagents`、`messages`、`steps`、`sessions`、`oauth_clients`、`oauth_authorization_codes`、`oauth_tokens`、`collector_tokens`、`collector_events`、`memory_files`、`schedules`、`sandbox_workspaces`、`user_credentials`、`credential_requests`、`user_model_settings`、`chatgpt_oauth`、`chatgpt_oauth_flows`（`model_calls` 于 2026-11-17 由 `00059` 移除；`model_settings`、`model_providers`、`service_settings` 于 2026-12-04 由 `00081` 移除；`admin_sessions`、`admin_login_attempts` 于 2026-12-04 由 `00083` 移除；`login_codes` 于 2026-12-04 由 `00084` 移除） | [02](wiki/02-data-model.md#表关系) |
| 固定取值字段 | `text` + `CHECK`，不用枚举 | [02](wiki/02-data-model.md#通用规则) |
| 排序 | 全局序列 `sequence`，所有消息入库即分配、不能为空；2026-11-02 去掉待读（原为空即待读、下次调用模型前补号），由 `00026` 补号后改为非空 | [02](wiki/02-data-model.md#排序规则) |
| 外键 | 一律 `ON DELETE CASCADE` | [02](wiki/02-data-model.md#外键) |
| 压缩 | 摘要作为 `is_summary` 消息追加，不删旧消息；开启新上下文世代，固定指令、待压历史与当前工具定义保留前缀复用条件并禁用工具调用；用户在 App 可为压缩单独指定模型，留空跟随当前 Agent | [02](wiki/02-data-model.md#压缩与上下文检索) |
| 自动压缩触发 | 上下文达到 200,000 tokens（看板可改）时，下一次调用模型前检查并压缩；2026-11-03 取消 ikun Gemini 固定 400,000 的例外，所有模型共用看板阈值（仍受已知输入容量封顶）；开发中，本地已验证并启用。2026-10-30 取消闲置 6 小时触发（看板小时设置一并删除）；2026-11-17 改为统一压「最新摘要 ~ 最新 assistant 消息（含其 tool 回执）」，其后消息保留原文 | [02](wiki/02-data-model.md#自动压缩触发2026-10-26开发中) |
| 请求输出上限 | 2026-11-03 取消手动输出额度：删除看板输入框、`MAX_OUTPUT_TOKENS` 与持久化字段（`00031`）；普通回复与压缩使用目录已知的模型最大输出，未知时省略参数、由供应商决定，不设置应用默认数字 | [08](wiki/08-admin-observability.md#一键切换模型2026-10-23开发中) |
| 历史检索 | Agent 侧 `search_message` / `read_message` 搜当前用户 `messages` 全表；页面侧新增独立「搜索历史聊天」浮层与前后上下文窗口（`00048`），只搜用户可见消息（含附件文件名，`00051`），不移动实时推送与历史翻页游标 | [02](wiki/02-data-model.md#历史检索-已实现)、[04](wiki/04-messaging.md) |
| 主题记忆 | 2026-11-04 确认默认自动保存明确的长期偏好与约定；2026-11-06 改为单一 `memory` 工具，以六个文件命令操作 PostgreSQL `memory_files`。取消来源、版本、恢复和根联动参数，选择理由是减少模型参数与重复正文；每个命令复用现有事务和回执恢复，不另建后台提炼、不全量回填历史、不动态改写请求头；2026-11-15 新增面向用户的只读记忆浏览；2026-11-25 简化为「左侧可筛选文件列表 + 右侧 Markdown 预览与复制」的双栏视图，去掉多标签页、折叠目录树、面包屑与源码视图；同日确认将记忆作为现有后端的远程 MCP 插件（`/mcp/memory`，无状态 Streamable HTTP + OAuth 2.1）对外暴露，抽离共享 `internal/memory` 并以 `LockUserMemory` 串行化多端并发写入，并增加「MCP 接入」弹窗管理接入地址与已授权外部应用；2026-12-04 确认将记忆站内展示由独立 `/memories` 路由改为聊天内 `ModalDialog` 双栏弹窗（账号菜单「查看记忆」直接弹出，不断开聊天连接，内嵌「MCP 接入」子弹窗），并彻底移除 `/memories` 前端路由与后端/Worker 壳路由 | [02](wiki/02-data-model.md#主题记忆)、[03](wiki/03-auth.md#远程记忆-mcp-oauth-212026-11-25)、[05](wiki/05-main-runtime.md#工具) |
| 记忆根文档 | 2026-11-06 最终确认取消自动注入，根文档 `/memories/memory.md` 只保存核心约定与主题索引，详细内容独立成文件。固定 Main 指令只说明记忆入口与读取时机：需要长期偏好、已确认约定或项目背景时通过 `memory` 先读根、再读相关主题；无关请求不读记忆。请求组装、启动、重启和 compact 后均不自动读取或保存根快照。明确的长期偏好仍默认自动保存；选择理由是按需控制上下文，避免每次请求都携带根正文；本地开发中，未推送 | [02](wiki/02-data-model.md#主题记忆)、[05](wiki/05-main-runtime.md#工具) |
| 向量检索（已删除） | 2026-11-02 删除：embedding 异步补算与语义搜索效果从未实测、体感收益不明确，整体移除；`00024` 删 `embedding` 列与 pgvector 扩展；镜像待迁移在生产落地后单独换回 `postgres:18`（删 HNSW 索引需 pgvector 库在场，本地已实测） | [02](wiki/02-data-model.md#历史检索-已实现) |
| 迁移 | goose `v3.29.0`（`go tool`），单独命令执行 | [02](wiki/02-data-model.md#迁移) |
| sqlc | 单独安装；可空列用指针，UUID 用 `google/uuid`，`numeric` 用 `shopspring/decimal` | [02](wiki/02-data-model.md#代码生成sqlc) |

### 认证

| 事项 | 选择 | 详见 |
| --- | --- | --- |
| 本地开发登录 | 2026-10-28 确认 dev 默认自动使用固定 mock 账号 `dev@example.com`；2026-11-27 随认证迁回 HTTP，前端通过 `GET /api/auth/config` 检测 `dev_login` 后自动调用 `POST /api/auth/dev-login`，无需点击登录或输入凭据；prod 拒绝 | [03](wiki/03-auth.md#本地开发登录) |
| 登录方式 | 2026-12-04 切换为纯**用户名 + 密码**（`00084_username_password_auth.sql`，Argon2id 哈希），彻底移除邮箱验证码、`login_codes` 表与 Resend 发信依赖（理由：国内手机用户不常看邮箱，切 App 收码链路割裂，规范 `autoComplete` 后可由系统密码管理器自动保存与面容/指纹填充）；认证全部走标准 HTTP（`GET /api/auth/config`、`POST /api/auth/register`、`POST /api/auth/login`、`PATCH /api/auth/account`、`POST /api/auth/dev-login`、`GET /api/auth/session`、`POST /api/auth/logout`），未登录时不建立 WebSocket；账号菜单提供「账号与密码」弹窗支持自助改名改密 | [03](wiki/03-auth.md) |
| 首版注册范围 | 2026-10-26 确认向公众开放注册，不要求邀请码或人工审核 | [03](wiki/03-auth.md#生产注册范围)、[09](wiki/09-deployment.md) |
| 首版使用额度 | 2026-10-30 确认先无限额度开放，不设置每日输入次数、每用户模型费用额度或全站模型费用上限；保留注册登录防刷和已有运行时约束 | [03](wiki/03-auth.md#生产注册范围) |
| 注册登录防刷实现 | PostgreSQL 共享 IP、用户名与全站固定窗口；生产注册（`action=register`）与登录（`action=login`）均校验 Turnstile 的 hostname 和 action，配置或验证失败拒绝请求；不限制已登录聊天额度 | [03](wiki/03-auth.md#生产防刷与防爆破) |
| 看板登录 | 2026-12-04 确认彻底移除密码登录页与 `admin_sessions` 表，改由 Cloudflare Access（Zero Trust）在边缘托管认证，Go 后端校验 `Cf-Access-Jwt-Assertion`（RS256 + JWKS，标准库零新增依赖）；本地 `dev` 未配置时免认证直连 | [08](wiki/08-admin-observability.md#权限与-api) |
| 登录凭证 | 随机令牌 + `sessions` 表，不用 JWT；聊天重连在 WebSocket `hello` 中携带 | [03](wiki/03-auth.md#登录凭证) |
| 过期 | 滑动过期，30 天不活跃失效；允许多设备 | [03](wiki/03-auth.md#登录凭证) |
| 密码与登录令牌存储 | 密码使用 Argon2id（PHC 编码）加盐哈希并做防枚举等时校验，登录令牌只存 SHA-256 哈希；ChatGPT OAuth 与沙箱令牌使用独立主密钥 AES-GCM 加密保存 | [03](wiki/03-auth.md#密码哈希与防枚举) |
| 远程记忆 MCP 授权 | 2026-11-25 确认在现有后端以标准 OAuth 2.1（PKCE `S256` + DCR + RFC 9728/8414/9207，`00067`）保护 `/mcp/memory`，兼顾 ChatGPT Developer Mode、Gemini Apps Developer Mode 及本地开发工具双向共享记忆；授权页 `/oauth/authorize` 复用 SPA 会话与登录流程，权限严格限定 `scope=memory`，所有授权码与令牌只存 SHA-256 哈希，刷新令牌每次原子轮换，支持在账号菜单「查看记忆 → MCP 接入」随时撤销 | [03](wiki/03-auth.md#远程记忆-mcp-oauth-212026-11-25) |

### 消息与实时通信

| 事项 | 选择 | 详见 |
| --- | --- | --- |
| 整体结构 | 2026-11-11 改为对齐 LangSmith Data Plane 的对等无状态多容器架构：PostgreSQL 保存 100% 持久业务事实与单调递增栅栏代数 `users.main_lease_epoch`（`00052`），纯内存无持久化 Redis 8 负责跨实例唤醒队列、用户临时租约、思考打断广播与聊天推送广播；消除 PostgreSQL 池外 `LISTEN` 长连接（取代 2026-11-09 的单进程方案；2026-12-01 移除 Redis 图片旁路缓存） | [05](wiki/05-main-runtime.md#对等多实例调度与停机交接2026-11-11) |
| 实时通道 | 2026-11-27 改为「HTTP 负责全部请求-响应（认证、首屏与翻页 `GET /api/messages`、发送 `POST /api/messages`、搜索与上下文、分享），WebSocket（`coder/websocket`，`/api/ws`）仅作为已登录用户的单向实时推送通道」：建连首帧 `hello` 传令牌与游标，后端以 `CloseRead` 保持控制帧并只下推 `ready` 与 `messages` 两类事件（取代 2026-10-28 的全量 WebSocket RPC 方案），消除手搓 `request_id` RPC 层、单连接队头阻塞及未登录长连接占用 | [04](wiki/04-messaging.md#websocket) |
| 后台连接 | 2026-11-03：页面隐藏时保留 WebSocket 与自动重连，网络恢复时允许后台重连，返回前台时确保连接存在；离线或离开页面仍关闭。理由是普通页面切换不应中断消息接收或使发送中的请求失败；系统冻结或回收网页后靠重连与游标补齐恢复 | [04](wiki/04-messaging.md#websocket) |
| 服务器事件中转 | 2026-10-28 确认先定义后端事件类型、再由一个文件专门中转；2026-11-27 随协议精简为纯推送通道，后端事件只保留 `ready` 与 `messages` 定义在 `events.go` 并经 `eventRelay` 写出，前端对应定义在 `frontend/src/lib/serverEvents.ts` 并经 `frontend/src/lib/ServerEventRelay.ts` 中转 | [04](wiki/04-messaging.md#websocket) |
| Main 思考提示 | 聊天底部三点小气泡；2026-12-03 改为同步 `delegate_research` 后仅以 Main 待办（`main_work`）与有效 Redis 租约判断，不再额外检查 `subagents.status = 'running'`，结束、失败或断线后收起 | [04](wiki/04-messaging.md#main-思考气泡-开发中) |
| 空白回复与失败提示 | 2026-11-03 用户确认：未给用户正文时，无正文且无工具调用的结果最多补试一次，耗尽后聊天底部显示失败；失败状态可在重连后恢复，新输入清除。已有正文的工具流程仍可静默收尾 | [05](wiki/05-main-runtime.md#模型调用失败) |
| 运行动态摘要 | 2026-10-30 删除。不再单独调用模型汇总行动，也不保留 recap 历史；聊天底部只按 Main 是否在处理显示思考气泡 | [05](wiki/05-main-runtime.md#行动摘要2026-10-30-已删除) |
| 消息状态 | 2026-11-02 起只有发送成功与发送失败，消息列表不显示任何状态：发送中由输入框显示“发送中…”，成功后消息进入列表、输入框清空，失败时输入框显示错误并保留内容、再按发送即重发；去掉 `delivered` / `read` 回执与 `read_up_to`。理由是已读对用户没有可采取的行动，只有发送失败需要处理 | [04](wiki/04-messaging.md#消息状态) |
| 用户可见消息 | 2026-11-02 起由 `messages.visible` 显式记录（`00021`），聊天按它取真人消息与 Main 正文；此前是不加列、在 Go 代码中解析 Main 正文 | [04](wiki/04-messaging.md#用户能看到的消息) |
| 消息 ID | 数据库生成；`client_message_id` 只用于识别重发 | [04](wiki/04-messaging.md#消息-id-与重发) |
| 写入顺序 | 同一用户的插入先取 `pg_advisory_xact_lock` | [04](wiki/04-messaging.md#写入顺序) |
| 不合规则的消息 | `POST /api/messages` 校验不通过直接返回 `400 Bad Request` 与错误提示，不断开 WebSocket；推送连接收到非 `hello` 首帧或非法数据帧则关闭连接 | [04](wiki/04-messaging.md#websocket) |
| 单条消息长度 | 2026-11-08：正文与引用合计不超过 64,000 个字符（此前 32,000）；仍按字符计，不按模型上下文窗口折算 | [04](wiki/04-messaging.md#用户发消息) |
| 重连位置 | 展示与历史翻页按行位置；`hello.last_change_cursor` 按变更序号恢复推送，补齐先占位后完成的旧回复 | [04](wiki/04-messaging.md#websocket) |
| 助手消息朗读（Read Aloud） | 2026-12-03 确认：复用现有官方 Google Gemini 渠道（固定 `gemini-3.8-flash-lite-tts` 与默认音色 `Kore`），经 `POST /api/messages/{id}/speech` 对助手可见正文做轻量 Markdown 清洗后一次性合成 24 kHz 16-bit WAV；不在 PostgreSQL 持久化音频生成状态，以私有 R2 确定性对象为唯一事实 + Redis 短锁与 Pub/Sub 跨容器去重，命中后签发 24 小时预签名 URL 供原生 `<audio>` 秒播与拖动；前端采用气泡内联细微声波胶囊（待机带顶部虚线、按钮左对齐；滚出视野时右上角出现回跳小胶囊），兼顾极简 IM 质感与 iOS PWA 自动播放 | [04](wiki/04-messaging.md#助手消息朗读read-aloud2026-12-03) |

### Main 运行时

| 事项 | 选择 | 详见 |
| --- | --- | --- |
| 实现顺序 | 最小对话 → 边生成边显示 → 更多工具 → 压缩与历史检索（Subagent 已于 2026-11-02 删除） | [05](wiki/05-main-runtime.md#实现顺序) |
| 主对话 | 每用户一条长期主对话，同一份 `messageList` | [05](wiki/05-main-runtime.md) |
| Schedule | 2026-11-08 重新加入：Main 用 `schedule` 工具设置一次性（带偏移时间）或周期（五段 cron 加 IANA 时区）定时任务；后台调度器每 5 秒扫描，到期把保存的上下文作为不可见 `schedule_event` 消息投进对话并唤醒 Main，投递与推进同事务、不重复投递，停机错过的周期触发合并成一次；一次性安排投递后删除。聊天界面不加任何东西，查看与修改通过对话完成。理由是提醒与周期检查都是常见用法，复用消息尾部判断有活，agent loop 不需改动。此前 2026-11-03 曾删除旧实现（`00030`） | [10](wiki/10-schedules.md) |
| 外部消息采集与每日汇总 | 2026-12-03 新增（`00079_add_collector_events.sql`）：支持通用多源外部采集器（仓库根目录独立模块 `collector/`，首版含只读 macOS 通知中心采集端，不进入后端镜像）凭用户签发的专用 Bearer 令牌（`collector_tokens` 仅存 SHA-256 哈希，在聊天账号菜单「消息采集」弹层管理）批量幂等上报到 `POST /api/collector/events` 并落库 `collector_events`；后端调度器固定每天 `10:00`、`13:00`、`16:00`、`19:00`、`22:00 Asia/Shanghai`（不可调）将截止该时刻未处理的 `pending` 事件打包为一条不可见 `collector_digest` 触发消息唤醒 Main（无新消息不触发，多容器以 `LockUserMessages` 串行防重），每次有新消息触发均在 aether 聊天界面发出一段简短汇总（重点列出重要事项，纯闲聊也两三行简要概括并说明无紧急待办，不额外发邮件或系统通知）；另提供延迟只读工具 `search_collector_events` 供 Main 与 Subagent 随时按需检索历史采集事件，不改 agent loop 三阶段与 `runner.go` | [10](wiki/10-schedules.md#外部消息采集与每日汇总2026-12-03) |
| 闲置后台反思 | 已于 2026-11-26 整体移除（`00069_drop_reflection_idle_minutes.sql`）：用户反馈「我想把proactive去掉，我感觉目前没啥用」。删除 `backend/internal/proactive/`、`ListReflectionDue` 查询、`model_settings.reflection_idle_minutes` 列、提示词说明与管理看板配置项；保留 `schedule` 定时任务、历史反思消息行及看板时间线对旧消息名的中文标题展示。历史演进：2026-11-08 新增单一 `reflection`，2026-11-09 曾由 `00047` 拆为三阶段，2026-11-11 由 `00053` 合并回单一 `reflection` 并改为持续周期触发，2026-11-14 拆出 `internal/proactive/proactive.go`，2026-11-16 补充空触发去重 | [10](wiki/10-schedules.md#移除闲置后台反思2026-11-26) |
| 回复用户 | 正文在完整生成后推送；调研结论经 `delegate_research` 同步返回给 Main 后由 Main 整理回复（2026-12-03 移除 `forward_subagent`）。2026-11-06 曾去掉任务产物绑定、2026-11-13 整体移除任务队列，见 [11](wiki/11-tasks.md)。 | [05](wiki/05-main-runtime.md#main-如何回复用户) |
| 连续消息与多个请求 | 2026-11-04：按目标判断消息关系，不同目标分别处理，同一目标的补充与修正合并处理；换话题不自动取消旧请求，逐个核对结果、必要澄清或阻塞原因，压缩摘要保留各请求状态，避免漏答。2026-11-06 至 2026-11-12 曾引入持久化 `tasks` 队列，2026-11-13 因轻问题额外多轮工具调用过重已整体移除，直接通过上下文、并行 Subagent 与摘要保持连续性 | [05](wiki/05-main-runtime.md#连续消息与多个请求2026-11-04)、[11](wiki/11-tasks.md) |
| 运行循环 | 2026-11-08 按三阶段重排：请求前（清理上次进程退出的残留、补跑缺回执的工具、开步骤、压缩与组装）、请求（发出并收回完整回复）、请求后（保存回复并执行工具、重试、失败收尾），循环主体只判断还有没有活；残留清理由运行开头挪到每轮请求前开头，重试改为循环的下一轮，删除 Manager 对临时数据库错误的退避重试、启动读不到待办即退出。理由是代码直接展现三个阶段，修改时容易定位并限定范围，且不再防御走不到的场景，见 [05](wiki/05-main-runtime.md#agent-loop-三阶段2026-11-08)。2026-11-06 改为单进程 Manager 直接唤醒、启动时恢复，取代仅通知调度，见 [05](wiki/05-main-runtime.md#停机与开机2026-11-09)。2026-11-07 曾增加 `task_reminder` 收尾任务提醒，2026-11-13 随任务系统整体移除，`runner.go` 恢复为仅依 `HasMainWork` 判断是否继续。以下为原有基础：2026-11-02 简化：用户消息入库、一批工具回执齐全后唤醒 Runner；Runner 只看消息尾部决定执行缺回执的工具、回复或停下，要不要运行由视图 `main_work`（最新一条消息）判断；失败收尾记 `users.main_failed_through_sequence`，有更新的消息才再试；assistant 消息与 step 同事务落库，删除 `steps.model_reply`。理由是消息表成为唯一事实，不再另外维护已读位置与未完成步骤。2026-11-03 改为 Runner 只认 PostgreSQL 通知：删每秒与启动扫描和各处进程内直接唤醒，接受漏通知后靠下一次通知顺带恢复、无时限保证，理由是调度只留一条事件路径 | [05](wiki/05-main-runtime.md#运行循环-已实现) |
| 处理中收到新消息 | 2026-11-19 改为**发前占位 + 发出后不中断任何请求**（取代 2026-11-03 / 2026-11-12 的思考阶段中途取消，原因为 OpenRouter 断流拿不到上游 `usageMetadata` 会丢掉 Prompt Cache 折扣且零产出；同日曾短暂加入发前防抖，因单发等待体感偏长随即由 `00064` 移除）：发请求前先在锁内校验新输入并占位，请求一旦发出（含已开跑的热压缩）不再因新消息中断，期间新消息排在占位后留待下一轮复用热缓存处理 | [05](wiki/05-main-runtime.md#运行循环-已实现) |
| 按用户串行与脑裂防护 | 2026-11-11：跨实例以 Redis `agent:lease:<user_id>`（30s TTL，每 10s Lua 续期）互斥，抢锁后在 `LockUserMessages` 内原子递增 `users.main_lease_epoch`（`00052`）；Runner 在请求前、请求、请求后三阶段的所有写库事务均核对该代数，被新实例取代时静默停止、不记失败位置 | [05](wiki/05-main-runtime.md#对等多实例调度与停机交接2026-11-11) |
| 每用户 Runner | 对等容器内的 `Manager` 先占用本机槽位再经 `BLPOP` 取活，为该用户启动独占协程 `Runner` 并登记到本机内存字典以支持 `agent:input` 即时打断思考；每 5 秒对照 `ListMainWork` 补偿扫描，不为无活用户常驻 | [05](wiki/05-main-runtime.md#对等多实例调度与停机交接2026-11-11) |
| 停机与开机 | 2026-12-03 改为**停机立刻打断全部 Agent + 并行网关摘流**（取代 2026-11-16 单步边界 11 分钟排空）：收到 `SIGTERM` / `SIGINT` 后立刻取消所有在飞 Main 与 `delegate_research` 请求（不标 `failed`、不写半截工具回执），Main 秒级释放 Redis 租约并重新入队交棒，由存活容器在 1 秒内续跑并接上模型热缓存；同时 `/healthz` 立刻返回 `503`，生产环境并行等待 8 秒让 Caddy 摘流后再关 WebSocket 与 HTTP（Compose `stop_grace_period` 收紧至 `30s`），同步精简 `runner.go` 冗余 `drainCtx` 参数 | [05](wiki/05-main-runtime.md#对等多实例调度与停机交接2026-11-11) |
| 用户执行容量 | 单容器 `AGENT_CAPACITY` 默认连接池上限减 4，允许调小；本机槽位满载时暂停 `BLPOP`，新待办自动流向空闲容器 | [05](wiki/05-main-runtime.md#运行循环-已实现) |
| 数据库连接池上限 | 单容器环境变量 `DATABASE_MAX_CONNS`，默认 `20`；不再占用池外 `LISTEN` 长连接，也不放进 `DATABASE_URL` 以免 goose 迁移失败 | [05](wiki/05-main-runtime.md#运行循环-已实现) |
| Main 架构 | 2026-10-23 用户确认全面采用 B：Main 与 Subagent 共用执行工具，Main 自行决定直接执行或派发；消息与派发权限保持角色区分，原 A/B 作为历史记录 | [06](wiki/06-main-role-experiment.md) |
| Main 沟通方式 | 2026-10-30 改为正文沟通：耗时任务动手前和每几轮工具后用正文汇报进度，完成后以正文发送结果；2026-11-02 起提醒改为组装时插入、不落库：从最近一条用户消息起，每 4 轮没有可见正文的工具调用插一条不可见 user 提醒，写出正文或用户新消息即重新计数，不设上限（原为连续 5 轮、同一次沉默最多 3 次）。不写正文即沉默 | [05](wiki/05-main-runtime.md#main-如何回复用户) |
| 个人模型 | 2026-12-05 更新：移除 App 内模型选择器与 `GET/PUT /api/model-settings`，改为在 PostgreSQL `user_model_settings` 中按用户单独配置（迁移 `00085` 精简为 `(user_id, main_model, subagent_model)` 并为存量缺失账号补写初始配置）；每个新账号创建时同事务写入 `main_model = 'gemini:gemini-4-neon'` 与 `subagent_model = 'gemini:gemini-4-hydrogen'`（`subagent_model` 置空时仍跟随 Main，压缩沿用发起步骤模型）；取代 2026-11-12 的 App 自助选择与 `openrouter/free` 默认路由 | [05](wiki/05-main-runtime.md#个人模型配置) |
| 模型协议包与自定义供应商 | 2026-11-27 彻底删除 `ikun` 专属配置（`00071`），将协议层重构成与供应商无关的 `backend/internal/llm/`（支持 OpenAI 兼容、OpenAI 原生 Responses、Gemini 原生、Claude 原生四种协议，调用方只传入 `llm.Config`）；保留 OpenRouter 为内置默认渠道（`OPENROUTER_API_KEY` + `openrouter/free`），并在看板新增「自定义模型供应商」列表（`model_providers` 表）自由增删改名称、协议、Base URL 与加密 API Key；用户选定自定义模型以 `provider:<uuid>:<upstream_model>` 存储，重命名供应商不影响已选模型 | [08](wiki/08-admin-observability.md#通用模型协议包与自定义供应商2026-11-27) |
| ChatGPT 订阅渠道（Sign in with ChatGPT） | 2026-11-28 确认以管理看板部署级模型渠道接入维护者个人 ChatGPT 订阅（`00072_chatgpt_oauth.sql`）：使用 OpenAI 免审批 `dynamic_agent_client` + PKCE `S256` + 持久化 `ext_agent_host_id`，在看板通过复制粘贴 `http://127.0.0.1:1455/auth/callback?...` 完成授权换票；临时授权流存 `chatgpt_oauth_flows`，令牌以独立 AAD 经 AES-GCM 加密存单行表 `chatgpt_oauth`，过期前由 PostgreSQL `SELECT ... FOR UPDATE` 跨多容器串行轮换刷新；底层走新增的 `openai_responses` 协议（`store: false` + `reasoning.encrypted_content` 续接），模型编码为 `chatgpt:<slug>` 并自动并入 App 模型选择器（未连接时静默跳过） | [08](wiki/08-admin-observability.md#sign-in-with-chatgpt-订阅渠道2026-11-28) |
| 官方 Google Gemini 渠道 | 2026-11-30 确认新增独立的官方 Google Gemini 渠道（`00074_add_gemini_service.sql`），选择在管理看板「服务凭证」中以 AES-GCM 加密存库而非环境变量，便于双容器免重启随时填/换/清 Key；后端固定端点 `https://generativelanguage.googleapis.com` 与 `llm.ProtocolGemini`，模型编码为 `gemini:<upstream_model>` 并自动并入 App 模型选择器（未配置时静默跳过），官方目录按 `generateContent` 过滤非对话模型；2026-12-03 起回传历史 `gemini_content` 时过滤 `thought: true` 思考摘要分片（保留/迁移 `thoughtSignature`，存库完整保留供看板展示），并将 `gemini-3`/`gemini-4` 默认 `thinkingLevel` 调整为 `MEDIUM` | [08](wiki/08-admin-observability.md#官方-google-gemini-api-key-渠道2026-11-30) |
| 模型调用方式 | 2026-10-30 改为供应商→后端流式（OpenRouter `stream`、Gemini `:streamGenerateContent`），后端拼完整条回复后才落库并一次性推前端；断流按可重试处理、用量拿不到记空 | [05](wiki/05-main-runtime.md#模型调用流式接收整条推送) |
| 系统提示词 | 2026-12-03 起改回经 `llm.Request.System` 写入各协议原生系统槽位（Gemini `systemInstruction`、Claude `system`、OpenAI Chat 首条 `role = system`、OpenAI Responses `instructions`），不落库、改动随部署对全部 Agent 生效；中途运行时提醒仍保留不可见 `user` 消息；同步收紧 `compact` 提示词仅总结对话消息、禁止复述系统提示词并清理旧摘要中残留的系统规则，同时允许在「必要背景」里继续保留极简版的用户个人沟通/调研铁律（避免 `/memories/memory.md` 未自动加载时首轮破功）；取代 2026-11-02 起作为第一条不可见 `user` 消息注入的做法。Main 的正文作为用户可见消息，耗时任务主动汇报。2026-11-13 起，Main 与后台 Subagent 共用表达指令，像熟人一样说话，直接讲判断、批评与分歧，把敏感话题和有用细节讲透。判断的力度以证据为准，拿不准就明说；2026-11-20 起明确“先搜集齐全上下文（查清对话/记忆/历史/附件并深入一手资料调研）→ 再确保明确需求（能查的自己查，关键歧义先问清不硬猜）→ 最后在约束范围内收敛给出最正确的那个结果（不抛回模棱两可的选择题）”三步纪律；2026-12-01 起取消「少使用要点式列表」限制，改为允许适当使用要点式列表、分段小标题或表格等结构化形式以增强可读性 | [05](wiki/05-main-runtime.md#系统提示词-已实现) |
| 请求组装与缓存 | 2026-11-02 先确认合并组装（已结束对话并成一条 user 消息），同日改为原生组装，2026-12-03 将固定系统指令迁回各协议原生系统槽位（`tools` → `system` → 对话 `messages` 顺序在普通请求与热压缩间保持逐字节一致，保住热前缀缓存命中率）：系统指令之后接上一个 compact 以来的全部对话消息原文（user/assistant 原样、tool 靠 tool_call_id 对应），前缀只追加、不改写。工具回执紧跟其 assistant 消息、按调用顺序排列；每条用户本人消息后插一条不可见 user 当前时间，取该消息的 `created_at`；时间与进度提醒都在组装时由消息算出、不落库，同一段历史每次组装逐字相同。发出前检查工具回执齐全（缺失在内存补中断回执）且最后一条为 user 或 tool；2026-11-08 删除该检查，由组装前补跑工具、只在还有活时组装来保证。理由是原生只追加同样利于前缀缓存，且省去合并转换层；压缩是唯一开启新世代的动作 | [05](wiki/05-main-runtime.md#请求组装规则2026-11-02) |
| 模型请求敏感词过滤 | 所有渠道的普通请求和压缩请求共用一份词表。2026-11-16 起，出站消息正文及工具回执中的命中片段替换为按音节分隔的拼音，便于模型理解原意，原始历史保留 | [05](wiki/05-main-runtime.md#模型请求敏感词过滤) |
| Gemini 工具回执与新输入 | 2026-11-05：同批工具回执合并为一条原生 user，新输入另起 user，时间跟随输入；按来源角色合并，避免新问题埋入工具结果。真实模型对照拆分后回答两题，但不保证先旧后新或两次回复 | [05](wiki/05-main-runtime.md#请求组装规则2026-11-02) |
| 模型调用失败 | 聊天显示通用失败提示，具体错误记日志与 `steps.error`；模型单次请求与含上下文准备、重试和退避的一轮调用均限 10 分钟，最多重试 3 次；2026-11-12 确认 ikun Claude 以 `max_tokens` 结束且既无有效正文也无工具调用时，共用预算自动补试一次；联网工具独立保留 120 秒 | [05](wiki/05-main-runtime.md#模型调用失败) |
| 工具执行与恢复 | 2026-10-28 确认先保存助手消息、工具执行后立刻存回执、恢复时按回执跳过已完成工具；外部工具允许重跑，用重复执行成本换取恢复简单（2026-11-09 扩展到正常停机，见「停机与开机」）；2026-10-30 改为同一步工具全部并行执行、不设并发上限，每个工具从连接池取自己的连接，锁连接由看守协程统一盯守；同日去掉联网工具原有的全局 2 秒启动间隔，调用立即发出 | [05](wiki/05-main-runtime.md#运行循环-已实现) |
| Subagent 与延迟工具加载 | 2026-12-04 升级为**同步通用子代理 `subagent(task)`**（在 2026-12-03 `00080_subagent_sync_delegate.sql` 同步断点续跑基础上扩展）：沿用「执行层写权限下放、用户通道与全局长期状态收归 Main」的前沿边界——Subagent 常驻 10 工具（8 只读/检索 + 按需 `launch_sandbox` + `call_tool`），调用 `launch_sandbox` 后解锁除 `sandbox_send_file` 外的 5 个电脑读写与桌面工具（含 `sandbox_fill_credential`），允许并发执行（实例开机仍受 `sandbox:ensure:<user_id>` 锁保护、接管锁统一拦截），单次超时上限放宽至 **15 分钟**；直接发文件到聊天（`sandbox_send_file`）、写 `/memories`、`schedule`、`credentials` 抽屉与递归派生仍物理收归 Main；维持单用户 5 并发 + 容器独立 `helperSlots`、`(parent_step_id, tool_call_id)` 断点续跑、孤儿清理，看板时间线同时兼容新 `subagent` 与历史 `delegate_research`（此前 2026-12-03 为 5 分钟只读 `delegate_research(question)`，2026-11-12 为异步后台 + `forward_subagent`） | [05](wiki/05-main-runtime.md#同步通用子代理-subagent-与延迟工具加载2026-12-04-更新) |
| 近期实现顺序 | 当前将客户端迁移为纯 Web/PWA，保留界面与通信行为 | [05](wiki/05-main-runtime.md#实现顺序) |
| 联网工具 | 沿用 Aether：`search(query, platform)` 使用 Serper 和 EveryInfra；`fetch_url(url)` 使用 Parallel 和 EveryInfra，供 Main 使用 | [05](wiki/05-main-runtime.md#search-与-fetch_url-已实现) |
| X（Twitter）搜索 | 2026-10-30 接入独立 `search_twitter(query, limit?, sort?)`，Main 使用看板 EveryInfra Key；默认 Top，不保证严格时间排序或全量结果；失败不自动重试，零结果正常返回，缺失计数不补零 | [05](wiki/05-main-runtime.md#search-与-fetch_url-已实现) |
| 读取图片 | 2026-11-09 增加 `read_image` 下载公网直接图片地址（拒绝本机、内网和链路本地地址），校验后写入该用户的 OSS，回执只保存 `oss://`，发送前再转 base64；2026-12-03 合并原 `sandbox_read_image` 为统一 `read_image(source)`，Main 与 Subagent 无差别支持公网 `http(s)://` 图片与 `/mnt/workspace/...` 只读工作区图片（`<= 20 MiB`） | [05](wiki/05-main-runtime.md#read_image-已实现) |
| 个人电脑沙箱与实时桌面 | 接入阿里云 FC Agent Sandbox + AgenticFS 持久化 `/mnt/workspace`（`00049`、`00050`）；2026-12-01 将空闲超时策略由 `pause` 改为 `kill`（消除深休眠期间的磁盘留存费，释放后下次调用自动重建并挂回原 `/mnt/workspace`）；2026-12-02 将实时桌面从纯只读升级为支持「接管控制（Take Control）」：默认打开仍只读（不唤醒、不续期、后端拒收键鼠），未运行时允许用户主动点「启动电脑」（`POST /api/sandbox/desktop/start` + Redis 启动互斥锁），点「接管控制」切换为 `control` 会话由后端持 30s TTL Redis 接管锁并自动续期保活，期间拦住 Agent 电脑工具防止争抢键鼠，退出控制或断线自动释锁退回只读；2026-12-03 新增常驻 `launch_sandbox` 合并按需开机与下发电脑工具 Schema，将沙箱工具精简合并为 5 个正交原语（`sandbox_execute_bash`、`sandbox_edit_file`、`computer_use`、`sandbox_import_file`、`sandbox_send_file`）；2026-12-04 升级 30 FPS H.264 WebCodecs 桌面流并实现**多用户一户一沙箱自动按需开通与双层隔离**：注册即见电脑入口与文件上传，首次开机/调用在 Redis 锁内以零依赖阿里云 ACS3 签名幂等创建专属 `AgenticSpace`（默认 10 GiB / 50,000 文件）+ `AccessPoint`（`EnabledRam=true`）+ 锁死 AP ARN 的独立 RAM Role，`desktop_stream.py` 升级 `h264v2` 强制握手校验每实例 `AIO_API_KEY` 配合云上安全组组内隔离防范同网段互访 | [07](wiki/07-sandbox.md) |
| 站点凭据抽屉与旁路代填 | 2026-12-04 确认新增（`00082_add_user_credentials.sql`）：平时聊天框不露入口，仅在 Agent 遇到登录页且无已保存凭据、登录失败或同站多账号时通过延迟工具 `credentials(request)` 按需唤起紧贴聊天输入框上方滑出的凭据抽屉（可折叠成窄条、支持同站已有账号快选或输入新账号密码）；提交后后端复用 `SERVICE_ENCRYPTION_KEY` 以 AES-GCM（AAD 绑定用户与主键）自动加密保存并经不可见 `credential_event` 唤醒 Main，由 `sandbox_fill_credential` 在后端短暂解密直接键入沙箱焦点框，密码明文永不进消息表、记忆、日志或模型上下文；后续同站再次登录自动静默复用；右上角账号菜单新增「已保存账号」弹层只读展示站点/账号/时间并支持行内改密与删除（不回显密码、不提供手动新建），对话中也可让 Agent 删除 | [07](wiki/07-sandbox.md#站点凭据抽屉与旁路代填2026-12-04) |
| 聊天与工作区双向文件流转 | 2026-11-11 确认：单文件与单条附件合计上限 50 MiB，全程流式读写私有 OSS；同日由启动自动补同步改为对称按需工具（`00054` 删同步游标）：aether 需要电脑处理聊天附件时通过 `sandbox_import_file` 导入 `/mnt/workspace` 指定路径（避免无关截图搬运与跨消息同名覆盖），再通过 `sandbox_send_file` 将最终产物作为独立气泡（`<= 20 MiB` 图片预览或带原文件名下载卡片）发回聊天；2026-12-02 起单图上限由 4 MiB 提升至 20 MiB 并移除独立 8 MiB 图片合计上限，与普通文件统一共用单条消息 50 MiB 总附件上限 | [07](wiki/07-sandbox.md#聊天--mntworkspace-双向文件流转2026-11-11) |
| 幻灯片 PDF 与沙箱预置办公工具链 | 2026-11-16 确认幻灯片采用「HTML/CSS + Playwright 复用系统 Chrome 直出矢量 PDF」路线，在 `/opt/aether/skills/slides/` 内置规范、DOM 越界校验与缩略图拼图脚本；2026-12-04 确认将 `infra/sandbox/build.sh` 升级为完整办公档（解决基础镜像 `/usr/local/bin/python3` 遮蔽系统 `apt` 包的问题）：预装无头 `libreoffice-{core,writer,calc,impress}-nogui`、`qpdf`、`pandoc`、`jq`、`zip`/`unzip`/`p7zip-full`、`uv`，并向默认 `python3` 安装 `pymupdf`/`pikepdf`/`pypdf`/`pdfplumber`/`reportlab`/`python-docx`/`openpyxl`/`xlsxwriter`/`python-pptx`/`markitdown`/`pandas`/`numpy`/`matplotlib`/`pillow` 且在构建期逐项自检；幻灯片仍走 HTML→Chrome 矢量 PDF 路线，通用 Office/PDF 改稿则通过无头 `soffice`（隔离临时配置目录）+ `pdftoppm` + `read_image` 完成公式重算与视觉验收 | [07](wiki/07-sandbox.md) |
| 引用与多模态输入 | 2026-11-02 对齐 Aether Start，Enter 换行、Ctrl+Enter 发送；选区引用可回看原文。2026-11-11 用户消息正文也可以选区引用，位置只计用户自己写的文字。2026-12-02 先将图片与工作区文件移至输入框上方单排横向滚动托盘（先占位后校验、`Semaphore(4)` + `FiberMap` 并发队列、`failed` 图层原地重试与类型图标），随后将引用也改为**原地极简批注浮层（仅自增高 textarea + 提交按钮）并合并进同一上方横向滚动托盘**（48px 等高卡片按添加顺序混排、点击可再编辑、`quote.comment` 可选字段向下兼容并经 `00078` 纳入搜索索引），同时移除不再需要的 Tiptap 依赖改回自增高原生 `<textarea>` | [04](wiki/04-messaging.md#引用图片与多模态输入框) |
| 图片存储与读取 | 2026-11-30 选择私有 Cloudflare R2，沿用原对象键、Bucket 名与 `oss://` 引用以兼容历史消息，浏览器经预签名 PUT 直传；2026-12-01 移除 Redis 图片旁路缓存（R2 零出站流量费且避免大二进制对象占用与阻塞单线程 Redis），模型请求前去重并行直连 R2 读取并校验魔数；2026-12-02 起发消息校验改用 R2 `Range: bytes=0-511` 核对魔数与总大小，单图上限 20 MiB、消息附件合计 50 MiB | [04](wiki/04-messaging.md) |

## 待确认问题

以下仅是待讨论事项，不构成已采用的方案；清单也不是完整的决策枚举。

- 文档语言（中文、英文或双语）。
- 后续是否引入按用户的用量与费用控制；首版已确认无限额度开放。
- 其他登录方式扩展（如 SSO）；项目已不以企业部署为首要目标，确有需要再单独讨论。
- 边生成边显示的推送方式，以及各平台的 WebSocket 连接恢复行为。
- 其余 HTTP 工具与 MCP 的接入方式和权限。
- Android、iOS、macOS、Windows 原生宿主的发布和验收方式（Linux 已确认仅要求浏览器）。
- 定期异机备份的自动化；维护者生产部署与核心线上验收已完成，记录见 [09](wiki/09-deployment.md)。
- 项目各部分的验收标准及验证环境。
