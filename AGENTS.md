# aether-personal

维护者自用、主要自行部署给本人及周边亲友使用的开源 personal agent（不面向公众开放运营）。

## 协作约束

- `main` 为 GitHub 受保护分支（要求通过 PR 合并且通过 `CI / Check` 检查，禁止直接推送或强推）。每次本地开发新 feature 或修复 bug 前，必须先获取远端最新 `origin/main` 并新建独立 worktree 与分支（如 `git fetch origin && git worktree add --no-track -b feat/<slug> .worktrees/<slug> origin/main`，修复用 `fix/<slug>`），在该 worktree 内开发并提交；首次完成后直接推送分支并创建指向 `main` 的 PR（无需询问用户），后续如有修改直接追加提交并推送到同一 PR 分支。**严禁代理调用任何工具或 CLI（如 `pull_request_merge`、`gh pr merge`、GitHub API 等）将 PR 直接合入 `main`，也不得开启 auto-merge；所有 PR 合并操作必须由维护者本人手动点击完成。**若当前会话已处于基于最新 `origin/main` 创建的独立 worktree 中，确认基线为最新 `origin/main` 后直接在该 worktree 开发，不在主仓库检出（`main`）直接改代码。PR 由维护者手动合并后，再清理本地 worktree 与分支。
- 跨模型 PR Review（如派发 GPT-6.3 Astra 只读 Review）仅在某次 PR 或追加提交的 diff 较大时触发；小改动或局部修复提交不触发，也不对小幅返工重新派发复审。
- 产品决策询问用户，一次讨论一个问题。命名、依赖、表结构、接口形状等技术实现由代理判断，不逐项询问；代码修改仍须遵守下一条的事前确认要求。
- 修改代码之前，必须先完成调查，向用户说明调查结论、拟修改的内容与影响范围，并取得用户对该修改方案的明确确认后再动手。用户提出修改需求不等于已确认具体方案。已确认范围内的实现细节无需逐项询问，超出该范围时须重新确认。已确认的代码修改可以同时更新与之对应的文档，使文档与实现保持一致；与本次改动无关的文档不改。单独修改文档仍须用户明确要求。这是用户在 2026-11-12 明确更新的协作方式。
- 维护者正通过本项目学习 Go 与后端知识。解释时说清楚背后的知识点，不要只给结论；涉及 Go 语言特性、标准库、并发、HTTP、数据库等概念时，结合本项目的具体代码讲清其作用与取舍，避免默认维护者已熟悉相关概念，也不要脱离当前任务展开无关教学。

## 编码原则

- 生产代码的简洁性、可维护性与易于理解，永远排在第一位。
- 尽可能少的抽象。只有会被两个及以上地方使用时才抽出函数或组件。
- 不做防御性编码：不写重复校验、不可达分支的兜底和中间层的降级或自行恢复；涉及第三方库／SDK 的错误类型、兼容差异或边界行为时，先查当前依赖版本的实际源码（如 Go 模块缓存或 `node_modules/`）确认真实契约，只处理确会返回的分支，不凭经验堆砌“以防万一”的多重兼容判断；每一层遇到错误直接向上抛（Go 里即 `return`，必要时只用 `%w` 补本层上下文），不在中间层吞错，由最外层统一记录并决定如何呈现。
- 变量名直观，禁止抽象命名；优先使用标准语义词根，不自造近义词（例如键／路径前缀统一用 `Prefix` 而非 `Start`，上限用 `Limit`／`Max`，超时用 `Timeout`）。
- 每个小模块前写注释：文件、类型、函数／方法、组件，以及函数内可独立理解的一段逻辑，开头都用一两句说明它负责什么、为什么存在，方便人类顺着注释逐个模块阅读。模块标题注释不逐行复述代码；模块内部的其他注释仍只写代码本身表达不了的约束。
- 每个手写源文件的第一行就是文件头注释：一两句说清这个文件负责什么，让人不用读代码就知道该不该打开它；修改文件时若其职责变了，同步更新文件头。范围只含手写源文件（Go 不含 sqlc 生成代码、TS/TSX/JS/CSS、手写 SQL 查询与脚本）；生成代码、历史迁移与 JSON 等不支持或不应手改的文件不加。Go 的文件头与 `package` 之间留空行，避免被当成包文档注释。
- 后端进程入口与依赖边界：`backend/cmd/` 下只允许保留唯一的常驻服务端 `server`，禁止新增其他 `cmd/` 入口或将一次性迁移、初始化、云资源管理脚本打进后端镜像与 `compose.yaml`；`backend/go.mod` 只引入 `cmd/server` 运行时必需的依赖（迁移等工具走 `tool` 指令），新增依赖须在修改方案中单列说明理由；不在业务层保留面向历史迁移的 `Legacy*` 字段、`Import*` 查询或过渡后门，数据迁移统一走 goose SQL。
- 性能敏感：改动涉及热路径、数据库查询或循环／并发时，顺手检查是否存在明显性能瓶颈（如 N+1 查询、无界扫描、多余拷贝或串行阻塞），在不牺牲简洁性与可读性的前提下优先消除。
- 优先做减法：修改时顺手清理因本次改动产生的死代码、冗余分支与多余抽象，保持最小必要代码量；只清理与本次改动直接相关的部分，不越界改动无关模块。
- 完整状态机：在提出修改方案前，改动涉及状态流转、生命周期或并发流程时，先画出完整状态机（覆盖全部状态、触发事件、迁移条件、终态，以及并发／中断／重试／失败等异常路径），并据此检查是否存在遗漏状态、非法迁移或竞态边界。
- 不做本地测试类验证：不编写或保留测试文件，不运行测试（如 `go test`）、端到端验证或临时验证脚本，也不为验证起临时数据库或后端进程；编译与静态检查（`go build`、`go vet`、前端类型检查）照常运行。

## 界面与视觉设计

- 根目录 `DESIGN.md` 是本项目前端（`frontend/`）与管理看板（`admin/`）的统一视觉设计单一真相源，遵循 Google Labs `DESIGN.md` 规范。
- 凡涉及页面视觉设计、布局调整、新增或重构组件、配色、排版、圆角、阴影、动效或界面文案改动，动手前必须先读 `DESIGN.md`，**并先检索与阅读目标端已有的同类组件**（如消息提示条、抽屉、卡片），优先复用既有结构与语义 token，不凭通用 UI 惯性新造告警框、装饰图标或脱离配色变量的硬编码色值。
- 调整全局视觉 token、新增跨页面共享视觉模式或重设界面视觉方向时，同步更新 `DESIGN.md` 使其与 `frontend/src/styles/token.css` 及 `admin/src/styles/token.css` 保持一致；修改 `DESIGN.md` 后运行 `npx -y @google/design.md lint DESIGN.md` 确认校验通过。
- 视觉样式所见即所写：做静态预览、画设计稿或局部样式自检时，必须先核对并原样带入目标元素在生产页面继承的真实父级样式（如字体、字号、行高与边距）及目标端真实 `token.css` 中的变量，**禁止在设计稿或组件中临时发明 `token.css` 不存在的色值变量**；预览出图后须逐项对照 `DESIGN.md` 的 Do's / Don'ts（无多余装饰图标、无 `700` 粗体、语种一致不混排、深浅色无突兀色块）确认无违规再展示。落盘 CSS 须保留预览已确认的关键布局属性（`display`、`overflow`、`vertical-align`、`line-height`、`font-size` 等），若落地时修改了其中任一项，必须用最终落盘的 CSS 重新静态渲染核验（不依赖本地服务或 E2E），禁止凭脑内推导顺手修改布局属性后直接提交。
- 前端与管理看板的设计令牌一致性、硬编码色值与禁止字重由 `python3 scripts/check-design.py` 在本地 `make check` 与 CI 中强制拦截；确属刻意固定暗色遮罩或微标等特例时，须在同行附 `design-guard-allow: <原因>` 注释。

## Agent loop 三阶段

核心是 `backend/internal/agent/` 的 agent loop，每一轮依次走三个阶段：

- 请求前 `before_request.go`：整理状态并产出请求——清理上次进程退出的残留、补跑缺回执的工具、必要时在发请求前执行运行中自动压缩（200k）、读个人模型设置、开步骤、组装请求。
- 请求 `request.go`：发出请求并收回完整回复——发前在用户消息锁内校验租约与新输入并占位，发出后不再中断。
- 请求后 `after_request.go`：处理本轮结局——保存回复、必要时在同事务登记 15 分钟延迟热压缩（35k，到期后在 Main 租约内执行）、执行工具、被新输入取代、临时故障重试、失败收尾；前两个阶段的错误也交给它。
- 循环主体 `runner.go` 只判断还有没有活（含收尾任务提醒），按顺序调用三个阶段，不放业务逻辑。

修改 agent loop 前，先说明改动属于哪个阶段；业务改动只落在三个阶段内。阶段之间只通过 `modelRequest` 与 `chatResponse` 交接，不互相调用阶段入口（共用的函数除外，如压缩复用 `sendModelRequest`、请求前补跑工具复用 `executeToolCalls`）。修改循环主体本身须单独取得用户确认。

## 技术栈

- 后端：Go `1.27.2`、标准库 `net/http`、`log/slog`、pgx v5（`pgxpool`）、`redis/go-redis` v9。
- 数据库与信号协调：PostgreSQL 18 + pgvector（保存全部持久状态与租约栅栏代数，主键 `uuidv7()`）；Redis 8（纯内存无持久化，传递跨实例唤醒队列、用户临时租约、思考打断与聊天推送广播）。
- 迁移：goose（`go tool goose`，版本固定在 `go.mod`）。
- 数据库访问：sqlc `v1.31.1`（单独安装），手写 SQL 在 `backend/db/queries/`，生成代码在 `backend/internal/database/` 并提交进仓库，不要手改。
- 模型：内置 OpenRouter（环境变量 `OPENROUTER_API_KEY`）、官方 Google Gemini（环境变量 `GEMINI_API_KEY`）与部署级 ChatGPT 订阅（OAuth 2.0 + PKCE，由 `scripts/chatgpt-auth.py` 授权并加密存库），底层共用与供应商无关的 `backend/internal/llm/` 协议包（OpenAI 兼容、OpenAI 原生 Responses、Gemini 原生，上下文压缩沿用发起步骤的模型）；存储与沙箱：私有 Cloudflare R2（直连并发读取）、阿里云 FC Agent Sandbox + AgenticFS 持久工作区。
- 前端：Vite+ + TanStack Router + React 19 + TypeScript + Effect 4（`effect` + `@effect/atom-react`），纯静态 SPA，移动端使用 PWA；聊天前端位于 `frontend/`（输出 `frontend/build/web`），管理看板位于 `admin/`（输出 `admin/build/web`，生产由零依赖 `admin/server.mjs` 托管）。

## 常用命令（在 `backend/` 下）

```sh
cp .env.example .env   # 首次
make db-up             # 启动本地 PostgreSQL 与纯内存 Redis（等到可连接才返回）
make migrate           # 执行迁移
make run               # 运行后端；dev 下登录验证码打印在日志中
make db-down
sqlc generate          # 修改 db/queries 后重新生成
go build ./... && go vet ./...
```

## 排查生产

接到线上排查任务时，从仓库根目录调用 `python3 infra/prod/inspect-prod.py`。CLI 读取 `.local/publish.json` 中的公网地址和 SSH 配置。

- 用 `python3 infra/prod/inspect-prod.py health` 查公网 `/healthz` 的 HTTP 状态和正文。这个端点检查 PostgreSQL 和 Redis 的连通性。
- 用 `python3 infra/prod/inspect-prod.py status` 查生产容器状态、健康检查结果和镜像版本。输出为 JSON Lines。
- 用 `python3 infra/prod/inspect-prod.py logs --since 30m --tail 200` 查两个 Go API 容器的近期日志。用 `--service api-1`、`--service api-2` 选单个 API 实例，用 `--service postgres` 查 PostgreSQL 日志（含超过 200ms 的慢查询与锁等待）。按绝对时间查询时，给 `--since` 和 `--until` 传带时区的 RFC 3339 时间。
- 用 `python3 infra/prod/inspect-prod.py sql` 查持久状态。通过 stdin 传入一条返回结果集的 SQL 查询。PostgreSQL 在只读事务中执行，`psql` 输出带表头的 CSV，时间字段按 UTC 显示。按问题选择列和时间窗口，使用 `LIMIT` 控制结果量。

例如，按以下方式查最近的执行步骤。

```sh
python3 infra/prod/inspect-prod.py sql <<'SQL'
SELECT id, user_id, model, purpose, input_tokens, output_tokens,
       error, started_at, finished_at
FROM steps
WHERE started_at >= now() - interval '1 hour'
ORDER BY started_at DESC, id DESC
LIMIT 30;
SQL
```

在[生产管理看板](https://admin-aether.forkicks.fun)按用户和时间查看运行过程时间线（输入、推理与工具轨迹）。到容器日志里找同一次故障时，用该记录的 `user_id` 和调用时间附近的窗口匹配。

需要使用浏览器工具打开控制台（如阿里云、Cloudflare 等）时，默认统一使用 `convergeai` profile，不额外打开或切换到 `Default` 等其他 profile，避免登录态分散隔离。维护者已统一授权云控制台（阿里云 RAM/FC、Cloudflare 等）与生产运维配置操作：凡代理可在浏览器或命令行直接完成的点击、创建、授权、凭证落盘（存入 `.local/` 且权限 `0600`）与模板/部署更新一律自主执行，不再反复询问权限或请维护者代点，仅在遇短信验证码/扫码登录等纯人工风控校验时请维护者配合。需要操作 Cloudflare 控制台配置（如 Zone Settings 等超出 `wrangler` CLI 权限的开关）时，直接通过浏览器工具打开 Cloudflare Dashboard 并点击已保存的维护者账号登录操作（本机账号与直达链接备忘见 `.local/cloudflare.md`）。

## 约定

- 提示词语言：`backend/internal/agent/prompt.go` 中的系统指令、上下文压缩与事件触发提示词（以及后续新增或调整的 Agent 提示词）一律使用平实、紧凑的中文编写，并按语义拆段或分点排布以便快速扫读；协议消息名常量（`current_time`、`schedule_event`、`collector_digest`、`credential_event`、`form_event`）与技术标识符（环境变量、HTTP API 路径与参数、沙箱路径、工具名、JSON 字段名、OpenUI 组件名等）保持原样不译。
- 基础设施与第三方服务凭证（`OPENROUTER_API_KEY`、`GEMINI_API_KEY`、`SERPER_API_KEY`、`PARALLEL_API_KEY`、`EVERYINFRA_API_KEY`、`ALIYUN_FC_API_KEY`、`AMAP_API_KEY`、`FLYAI_API_KEY`、`R2_*`、`SANDBOX_*`）统一来自环境变量；上下文压缩策略（`hotCompactAtTokens = 35000`、`hotCompactDelay = 15m`、`hotCompactMaxOverrun = 10m`、`runtimeCompactAtTokens = 200000`）作为 Agent 运行时常量维护在 `after_request.go`。每用户模型配置保存在 PostgreSQL `user_model_settings`（新用户创建时写入主模型 `chatgpt:gpt-6.3-astra`、备用模型 `openrouter/free`、朗读模型 `google/gemini-3.8-flash-lite-tts` 与音色 `Kore`，按需直接改库，App 不暴露模型选择器）；管理看板仅提供运行过程观测，不再承担配置职责；部署级 ChatGPT 订阅由维护者本机运行 `scripts/chatgpt-auth.py` 授权并加密存库。`SERVICE_ENCRYPTION_KEY` 由部署端提供并单独备份（用于加密 ChatGPT OAuth 与沙箱令牌）；`APP_ENV` 必须为 `dev` 或 `prod`，无默认值。缺少业务服务 Key 不阻止启动，调用该服务时报未配置。
- 迁移文件按 `00001_...sql` 顺序编号，包含 Up 与 Down；新增迁移后不在本地执行、回滚或再执行来验证。自 `00097` 起永远禁止在迁移或运维 SQL 中执行任何 `DROP` 或 `TRUNCATE` 操作（由 `scripts/check-migrations.py`、CI/部署流水线与 PostgreSQL `forbid_sql_drop` 事件触发器共同强制拦截）。
- 表结构：固定取值的字段用 `text` + `CHECK`，不用 enum；外键一律 `ON DELETE CASCADE`。
- sqlc 生成类型：不能为空的列用普通类型，能为空的列加 `*`（`nil` 表示空）；UUID 用 `google/uuid`，时间用 `time.Time`，`numeric` 用 `shopspring/decimal`。
- 密码哈希使用 Argon2id（PHC 编码），登录令牌在数据库中只存 SHA-256 哈希值；ChatGPT OAuth 与沙箱令牌使用独立主密钥以 AES-GCM 加密保存，主加密密钥与数据库分开保存。
- 新增依赖一律通过包管理器拉取当前最新稳定版（Go 用 `go get <module>@latest`，JS/TS 用 `pnpm add <pkg>`），不手写历史版本号；已有依赖通过 `.github/dependabot.yml` 每周自动检测更新。
- 提交信息使用 Conventional Commits（`feat(backend): ...`、`docs: ...`、`chore: ...`）。
- 提交时采用小规模、自包含的 commit：一次提交只包含一个能独立成立的改动。
