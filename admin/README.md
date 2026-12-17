# aether 管理看板

本仓库 `admin/` 目录中的 Agent 运行过程观测后台，2026-11-27 起随聊天前端统一迁移为 Vite+ + TanStack Router + React 19 + TypeScript + Effect 4（`effect` + `@effect/atom-react`）纯静态 SPA，构建出静态产物后由本目录的零依赖 Node 服务 `server.mjs` 托管，并把管理 API 按固定白名单代理到 Go 后端。2026-12-04 起看板移除「配置」页与密码登录，改为极简单栏降序 Trace 阅读流，生产统一由 **Cloudflare Access（Zero Trust）** 在边缘完成身份认证。

## 本地启动

需要 Node.js `22.18+` / `24.11+`（建议 Node 24）与 pnpm `10`，Go 后端已完成迁移并运行。

```sh
cd admin
cp .env.example .env
pnpm install --frozen-lockfile
pnpm run build
pnpm start
```

以上命令从仓库根目录执行；也可直接在根目录运行 `make admin`（自动完成安装、构建与启动），或通过 `./start.sh` 统一启动聊天前后端与看板。

仅开发看板页面时，先启动 8080 端口的后端，再在 `admin/` 执行 `pnpm run dev`，打开 http://127.0.0.1:5174 。Vite+ 开发服务器把 `/api` 去掉前缀后代理到后端，本机热更新不经过 `server.mjs`；正式运行与部署仍以构建产物 + `server.mjs` 为准。

打开 http://127.0.0.1:5174 即可直接进入看板：本地 `APP_ENV=dev` 且未配置 `CF_ACCESS_*` 时免认证直连；生产环境在 Cloudflare Zero Trust 为看板域名启用 Access，并在后端 `.env` 配置 `CF_ACCESS_TEAM_DOMAIN` 与 `CF_ACCESS_AUD` 校验边缘注入的 `Cf-Access-Jwt-Assertion`（RS256）。`pnpm start` 实际执行 `node --env-file-if-exists=.env server.mjs`，自动加载本目录的 `.env`。也可直接配置进程环境变量后执行 `node server.mjs`。

`API_UPSTREAM` 是服务端固定的 Go 后端源站（支持逗号分隔多个对等后端实例，单容器滚动重启连接失败时自动切换下一个实例）；不支持 URL 路径、凭证或任意目标代理。浏览器只访问同源 `/api`，不需要 CORS，也不包含 OpenRouter、数据库或供应商密钥。

## 文件职责

| 文件 | 职责 |
| --- | --- |
| `index.html`、`vite.config.ts` | SPA 入口 HTML 模板、Vite+ 构建、TanStack Router 文件路由插件、开发代理与格式化/检查规则 |
| `src/main.tsx`、`src/routeTree.gen.ts` | 浏览器入口、`RegistryProvider`、TanStack Router 挂载与自动生成的文件路由类型（不手改生成文件） |
| `src/routes/__root.tsx`、`src/routes/index.tsx` | 根路由出口与看板首页路由 |
| `src/api.ts`、`src/state.ts` | `Schema` 接口定义、`Data.TaggedError`、`effect/http` `AdminApi` 服务、全局 `Atom.runtime` 状态树与格式化工具 |
| `src/AdminApp.tsx` | 管理看板主壳（顶部提供使用统计、运行过程、Wiki、定时安排、系统提示词与 Collector 六视图及账号筛选，认证托管给 Cloudflare Access） |
| `src/Timeline.tsx` | 轮次降序 Trace 阅读流（轮次之间最新在上，单轮内多步模型输出横向并列，涵盖用户输入、推理、工具参返与压缩摘要） |
| `src/Schedules.tsx` | 定时安排只读观测视图（支持查看全站或单账号的一次性与周期安排、触发倒计时、Cron 规则与执行上下文） |
| `src/Markdown.tsx` | 助手回答的安全 Markdown 渲染器（remark/rehype + `rehype-sanitize`、GFM、中文标点优化、可滚动表格与可复制代码块） |
| `src/ui.tsx`、`src/style.css` | 共用小组件（空状态、轻量复制 ID、超长渐隐截断展开 `Clampable`）与 Forest Study 样式 |
| `server.mjs` | 生产入口：托管 `build/web` 静态产物，按白名单流式／缓冲代理 `/api` 到 Go 后端，并统一安全响应头 |
| `public/app-icon.png` | 产品图标，构建时复制进静态产物 |

`pnpm run build` 先生成文件路由并执行 Vite+ 静态打包，再运行 `pnpm run check`；唯一部署产物是 `build/web`（不再生成 `build/server`）。

## 部署

将本目录按 `infra/prod/Dockerfile.admin` 构建镜像单独部署：构建阶段在镜像内 `pnpm install --frozen-lockfile && pnpm run build`，运行阶段只带 `server.mjs` 与 `build/web`，运行 `node server.mjs`，由 HTTPS 反向代理转发到 `127.0.0.1:5174`，前层经 Cloudflare Access 代理保护。配置 `HOST`、`PORT`、`API_UPSTREAM` 环境变量；`CF_ACCESS_TEAM_DOMAIN` 与 `CF_ACCESS_AUD` 只存在后端环境。不要把 `.env` 作为静态资源发布。看板代码与后端位于同一 Git 仓库，独立运行，不嵌入聊天客户端构建产物。

## 数据口径

- 调用是新日志记录的模型 HTTP 尝试，和包含工具、等待、重试恢复的执行步骤分开。崩溃窗口可能留下中断 / 结果未知。
- 费用为已知 USD 小计（OpenRouter 取上游返回的 `usage.cost`，官方 Gemini 与 ChatGPT 订阅渠道的 GPT-6 系列按官方 API Standard Tier 单价表估算）；缺少费用的调用单独计数。它不包含搜索等服务成本。
- Token 缺失显示未知，明确返回的 0 才是已知 0。平均耗时只计算观测到完成的请求。
- 工具分布是模型提出的工具调用名称，不能当作已经执行成功。
- 历史步骤未接入调用日志时不回填，不混入新调用统计。
- 「运行过程」按轮次降序展示所选用户的输入、推理、工具调用与结果，单轮内的步骤从左到右排列。每页最多 100 条记录，一次返回已保存的全文和截图链接。长内容可在本地展开或收起，无需再次请求。分页浏览时暂停自动刷新，刷新或更改筛选条件后恢复。时间按浏览器时区显示，请求使用 UTC。
- 验证：`pnpm run check`（`vp check --no-fmt` Oxlint + TypeScript 类型检查 + `server.mjs` 语法检查）；格式化：`pnpm run format`（`vp fmt`）。不包含测试文件。

## 配置与 ChatGPT 订阅授权

全局运行参数（`HOT_COMPACT_AT_TOKENS`）与第三方服务凭证（`OPENROUTER_API_KEY`、`GEMINI_API_KEY`、`SERPER_API_KEY`、`PARALLEL_API_KEY`、`EVERYINFRA_API_KEY`、`ALIYUN_FC_API_KEY`）统一通过部署环境变量配置，每用户模型配置保存在 PostgreSQL `user_model_settings`（App 不暴露模型设置入口，由开发者按需直接改库）。

部署级 ChatGPT 订阅（OAuth 2.0 + PKCE）由维护者本机执行 `python3 scripts/chatgpt-auth.py --url <后端或看板地址> connect` 完成授权，`server.mjs` 保留 `/api/admin/chatgpt*` 代理白名单供脚本使用，看板前端不暴露配置页。
