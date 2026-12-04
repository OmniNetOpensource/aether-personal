# 09 Web 生产部署

2026-10-26，用户选择向公众开放注册，并确认 Web 使用 Cloudflare，聊天域名为 `aether.forkicks.fun`。选择理由是将页面分发和公网入口交给 Cloudflare，保留现有 Go 与 PostgreSQL 架构。

## 服务位置

| 服务 | 位置 | 入口 |
| --- | --- | --- |
| Web/PWA 静态资源与 Worker 代理 | Cloudflare Workers Static Assets | `aether.forkicks.fun` |
| Go API、Agent Runtime（`api-1`、`api-2` 双对等无状态容器） | 阿里云新加坡的应用主机 | `origin-aether.forkicks.fun`，要求源站凭证，由 Caddy 轮询与健康检查 |
| PostgreSQL 18 | 应用主机的独立生产数据卷 | 不发布宿主机端口 |
| Redis 8（纯内存无持久化） | 应用主机的内部容器网络 | 不发布宿主机端口，仅传递跨容器信号与临时租约 |
| 管理看板 | 应用主机的独立 Node 容器（双后端上游自动故障切换） | `admin-aether.forkicks.fun`，由 Cloudflare Access（Zero Trust）保护 |

源站和管理子域名由部署实现选定。2026-10-30 已在维护者个人阿里云账号的新加坡轻量服务器部署，并连接 Cloudflare；实际验收进度见下方记录。这些域名不作为其他 fork 的默认生产入口。

## 本地准备

从远端最新 `main` 的基础整理发布版本。不要把 `.env` 或数据库打包进去。推送公开 GitHub 仓库需要用户授权，也可以将已检查的源码归档直接传到服务器。

在仓库根目录构建 Web 并检查 Worker 打包：

```sh
make edge-dry-run
```

`frontend/build/web` 是 Vite+ + TanStack Router 纯静态构建生成的资源目录，包含入口 `index.html` 与带内容哈希的 JS/CSS/字体资源（不再生成 `frontend/build/server`）。页面固定使用当前域名访问 API，不再提供跨域 API 构建参数。2026-12-02 起，所有业务 API（认证、消息、共享文件、实时推送 `/api/ws`、沙箱桌面、预签名上传、模型设置、记忆查看与 OAuth 前端交互接口）统一收口至 `/api/*` 前缀下，Worker 按前缀整段转发 `/api/*` 至 Go 源站并由 Go `ServeMux` 做精确路径与 HTTP Method 校验（消除此前手写 20+ 条路由白名单导致新增接口易漏配的问题）；根路径仅保留必须固定的 `/healthz`、外部 OAuth 2.1 / MCP 协议端点（`/.well-known/*`、`/mcp/memory`、`/oauth/{register,token,revoke}`）与 SPA 页面外壳（`/memories`、`/oauth/authorize`、`/s/*`），`/admin/*` 在边缘与 Caddy 双层拒绝。静态资源由 ASSETS 提供，缺失文件返回 404，不将脚本请求回退成 HTML。

`infra/cloudflare/pnpm-lock.yaml` 与 `infra/cloudflare/pnpm-workspace.yaml` 固定部署工具依赖与构建白名单。`infra/cloudflare/wrangler.jsonc` 配置域名和源站地址。其他人自行部署时修改这些公开配置，不能使用维护者的域名。

PWA 的 `manifest.webmanifest` 与静态图标（`public/icons/`）包含在同一产物中，无需额外服务。站点需要 HTTPS，iOS 在 Safari 分享菜单中「添加到主屏幕」，Android 使用浏览器安装入口以独立窗口打开。2026-11-27 起不再生成或注册 Service Worker（`sw.js`），入口 `/` 与 `/index.html` 通过 `_headers` 配置 `Cache-Control: no-cache` 确保联网打开获取最新部署；反向代理对缺失的 `/sw.js` 保持返回 404，使此前已安装旧版 Service Worker 的客户端自动卸载。

## 准备应用主机

应用主机需要 Linux、Docker Engine 和 Docker Compose v2。入站开放 80、443，SSH 仅允许运维来源。应用、看板和数据库容器均不发布独立端口，只有 Caddy 对外监听。

在 DNS 中将 `origin-aether.forkicks.fun` 的 A 记录设为 DNS-only 指向应用主机，由 Caddy 申请证书；将 `admin-aether.forkicks.fun` 的 A 记录设为 **Proxied（橙色小黄云）** 并配置 Cloudflare Access 保护（SSL/TLS 使用 `Full (strict)`）。聊天域名由 Worker 的 Custom Domain 管理，不预先建立指向源站的同名记录。不要修改该域已有邮件记录。

在服务器源码目录创建生产配置：

```sh
cp infra/prod/.env.example infra/prod/.env
chmod 600 infra/prod/.env
```

在服务器上生成两份不同的随机十六进制值，分别写入 `POSTGRES_PASSWORD` 和 `ORIGIN_AUTH_SECRET`。例如使用 `openssl rand -hex 32`，不要把结果发进聊天或提交到仓库。数据库密码使用十六进制，避免连接串中的保留字符。

另用 `openssl rand -base64 32` 生成 `SERVICE_ENCRYPTION_KEY`，保存到生产 `.env` 并单独备份（用于加密部署级 ChatGPT OAuth 令牌与用户沙箱访问令牌）。在生产 `.env` 设置热压缩触发线 `HOT_COMPACT_AT_TOKENS`（留空默认 `60000`）以及所需第三方服务凭证（`OPENROUTER_API_KEY`、`GEMINI_API_KEY`、`RESEND_API_KEY`、`RESEND_EMAIL_FROM`、`SERPER_API_KEY`、`PARALLEL_API_KEY`、`EVERYINFRA_API_KEY`、`ALIYUN_FC_API_KEY`）。Resend 发件人必须属于该账户已验证的域名。如需挂载部署级 ChatGPT 订阅，在本机运行 `python3 scripts/chatgpt-auth.py --url https://<ADMIN_DOMAIN> connect` 完成 OAuth 授权。`APP_ENV=prod` 和内部数据库地址由 Compose 设置。开发数据库和生产数据库不共用数据卷与主加密密钥。恢复数据库时必须同时恢复原主密钥。

在 Cloudflare 创建仅允许聊天域名的 Turnstile widget，把公开 site key、秘密 Key、聊天域名分别填入 `TURNSTILE_SITE_KEY`、`TURNSTILE_SECRET_KEY`、`TURNSTILE_HOSTNAME`。hostname 只填域名，不含协议和路径，例如 `aether.forkicks.fun`。缺少这些配置不阻止管理看板启动，但生产不发送登录验证码。不要将官方测试 Key 用于公开部署。验证与限流行为见 [03 生产验证码防刷](03-auth.md#生产验证码防刷)。

在 Cloudflare Zero Trust → Access → Applications 为 `admin-aether.forkicks.fun` 创建 Self-hosted 应用（仅放行维护者邮箱，会话时长建议 1 个月），将团队域名和 Application Audience (AUD) Tag 写入 `infra/prod/.env`：

```sh
CF_ACCESS_TEAM_DOMAIN=your-team.cloudflareaccess.com
CF_ACCESS_AUD=<application-aud-tag>
```

留空会关闭生产后端管理入口。若需从本机运行 `scripts/chatgpt-auth.py`，在同一 Access 应用中添加 Service Token 并通过 `CF_ACCESS_CLIENT_ID` / `CF_ACCESS_CLIENT_SECRET` 环境变量传入。

将 `RELEASE_TAG` 设置为本次发布的提交 SHA 或唯一版本号。先构建、启动数据库，再单独迁移，最后启动服务：

```sh
make prod-build
make prod-db-up
make prod-migrate
make prod-up
make prod-status
```

迁移不在后端启动时自动执行。`prod-up` 等待后端与看板健康。Caddy 的启动不表示证书签发成功，还需要通过公开 HTTPS 访问验证。

## 连接 Cloudflare

在本机 `infra/cloudflare` 下执行 `pnpm exec wrangler login`，使用有权管理 `forkicks.fun` 的账号。将服务器 `ORIGIN_AUTH_SECRET` 的相同值通过交互提示保存到 Worker Secret：

```sh
cd infra/cloudflare
pnpm exec wrangler secret put ORIGIN_AUTH_SECRET
```

Worker 覆盖浏览器传来的 `X-Aether-Origin-Key`，只向固定源站发送真实凭证。Caddy 验证凭证并在转发 Go 前移除此头。源站拒绝直接访问，`/admin` 在源站始终返回 404。管理看板通过内部网络调用 Go 管理接口。

Worker 不跟随源站重定向，避免将源站凭证带到其他目标。HTTP API 响应带 `Cache-Control: no-store`，部署账号中也不能配置覆盖这些 API 的强制缓存规则。WebSocket 不缓冲、不改写数据帧。

完成下面的公众上线条件后，在仓库根目录发布：

```sh
make edge-deploy
```

部署会更新 `aether.forkicks.fun` 的公开站点。`dry-run` 只检查打包，不上传或发布。首次 Secret 保存也可能创建 Worker，因此在目标账号和部署配置确认后执行。

## 公众上线条件

开放注册已经确认。公众上线需要完成以下验收；维护者实例的实测结果见下方记录：

- 验证码申请的 IP、邮箱和全站共享频率限制及发信预算，以及真实域名上的 Turnstile 服务端校验。代码已补充，不能用本地或测试 Key 验证代替生产验收。
- 真实 Resend 收信、真实模型回复、WebSocket 断线补消息和管理看板权限验收。

2026-10-30，用户确认首版先无限额度向公众开放，不设置每日输入次数、每用户模型费用额度或全站模型费用上限。费用控制不再作为本次上线前置条件；验证码防滥用与真实端到端验收保留为上线条件。该决定的理由与范围见 [03 生产注册范围](03-auth.md#生产注册范围)。

`/healthz` 同时检查 PostgreSQL 与 Redis 连通性，不能证明模型和邮件可用。

### 2026-10-30 维护者生产部署记录

部署使用冻结版本 `20261030-release`：基于当次已同步的 `main`，仅包含本次审查过的登录防护与部署改动，未混入其他会话正在开发的改动，也未推送公开 GitHub 仓库。

- Cloudflare Worker 版本 `e1404deb-f3f3-479e-902c-6822059bd672` 已接收全部流量，公开健康检查返回 200。
- 阿里云新加坡主机已启动 PostgreSQL、Go API、管理看板和 Caddy；数据库已迁移至 19。只有网关发布 80/443，数据库、API 与看板服务端口均未发布至宿主机。
- 两个源站域名已配置 DNS-only A 记录，Caddy 已取得受信任证书。源站无凭证返回 403，源站和 Worker 的管理路径返回 404；管理看板未登录返回 401，登录、退出和令牌撤销已验证。
- 真实 Turnstile 验证通过，Resend 登录验证码已送达收件箱，并通过网页版邮箱完成真实验证码登录；六项服务凭证均能使用生产主密钥解密。生产开发登录被拒绝，空 Turnstile 令牌不能发码。
- 按用户指定，生产主模型已保存为 `ikun:gemini-4-argon`，Subagent 跟随 Main。真实聊天回复、`search` 搜索、`fetch_url` 网页读取及模型工具续接均已验证，供应商请求返回 HTTP 200。ikun 未返回实际费用，调用日志保留未知值。
- 浏览器收到消息送达回执后模拟断网，确认 WebSocket 关闭；恢复网络后自动携带令牌和 `last_position` 重连，收到已认证 `ready` 与遗漏消息，页面补回断网期间的回复。一次自然断线时未送达的消息经页面重发后成功送达，最终只保留一条用户消息。
- 生产数据库已备份，并在独立空库恢复，核对迁移版本 19 和六条服务配置。备份另存到维护者本机，主密钥单独保存；定期异机备份尚未自动化。
- 临时部署 SSH 公钥已撤销，并确认新连接被拒绝；本机临时私钥也已删除。

详细构建、校验和、权限、网络与验收证据保存在本机被 Git 忽略的 `.local/deploy-20261030/`，其中含受保护的配置和备份，不可公开上传整个目录。

## 备份与更新

### Push 后自动发布（GHCR + 固定目录滚动更新）

2026-11-30，用户确认彻底简化发布链路：统一只通过 GitHub Actions 自动发布（`push` 到 `main` 或网页手动 `workflow_dispatch`），移除本机直发脚本 `scripts/publish.py`（`make publish`）与 `scripts/prune-publish-backups.sh`，改用免费的 GitHub Container Registry（`ghcr.io`）分发镜像，并将生产机目录收敛为固定单目录 `/opt/aether-personal/prod/`。选择理由是消除手工 `docker save` / `pigz` / `scp` / `docker load` 与本机发版状态机的冗余复杂度，利用 Docker 原生分层增量拉取与 SHA-256 校验提速发版，同时 100% 保留双容器无损滚动更新能力。

工作流位于 `.github/workflows/deploy.yml`，主机端脚本位于 `scripts/deploy-host.sh`。

1. **串行防撞与跳过过时提交**：工作流只接受 `main` 的 `push` 或手动运行，使用统一 concurrency group（`aether-personal-production`）且 `cancel-in-progress: false`，避免新 push 打断正在执行的迁移。真正启动前通过 `git ls-remote origin refs/heads/main` 核对远端最新提交，若排队期间已有更新的提交则直接跳过。
2. **静态检查与前端构建**：固定 Go（读 `backend/go.mod`）、Node（读 `.node-version`）与 pnpm `10.32.1`，执行 `go build ./...`、`go vet ./...` 与 `make edge-dry-run`（编译 `frontend/build/web` 静态产物并检查 Worker）。
3. **构建并推送镜像到 `ghcr.io`**：使用 `docker/build-push-action` 构建 `linux/amd64` 的后端与管理看板镜像，借助 `GITHUB_TOKEN`（`packages: write`）免密推送到 `ghcr.io/omninetopensource/aether-personal/backend:<git-sha>` 与 `.../admin:<git-sha>`，并按 `scope=backend` / `scope=admin` 启用 `type=gha` 构建层缓存。镜像仅包含公开源码与构建产物，不含任何生产密钥。首次推送若组织策略将新建 Package 默认设为私有，需在 GitHub Packages 页面一次性将 `backend` 与 `admin` 设为 Public，之后应用主机拉取公开镜像无需任何登录凭证。
4. **主机无损滚动更新（`scripts/deploy-host.sh`）**：Actions 仅通过 SSH/SCP 上传 `compose.yaml`、`Caddyfile` 与 `deploy-host.sh`（总计几 KB）到 `/tmp/aether-deploy-*`，主机脚本取得 `/opt/aether-personal/publish/install.lock` 排他锁后按顺序执行：
   - 检查主机架构（`x86_64`）与磁盘可用空间（至少预留最近一份备份大小 + 2 GiB 余量）。
   - 首次从旧 `releases/<id>/` 布局升级时，自动从正在运行的 `api-1` 容器定位并复制原生产 `.env` 到固定目录 `/opt/aether-personal/prod/.env`；此后生产密钥始终留在固定目录，仅更新 `compose.yaml`、`Caddyfile` 与 `.env` 中的 `RELEASE_TAG=<git-sha>`，并先在临时目录跑 `docker compose config --quiet` 校验后再落盘。
   - 执行 `docker compose pull` 按层增量拉取新镜像（若拉取失败直接退出，线上零影响），拉取后再复查一次磁盘余量。
   - **不停服在线热备**：利用 PostgreSQL MVCC 一致性快照在线执行 `pg_dump -Fc` 导出至 `/opt/aether-personal/backups/pre-<12位SHA>-<UTC时间>.dump`，并用 `pg_restore --list` 校验归档可读。
   - **数据库迁移与双后端滚动切换**：执行一次性容器 `compose run --rm --pull never migrate`（`goose up`），随后依次执行 `up -d --wait --pull never redis api-1`、`up -d --wait --pull never api-2`、`up -d --wait --pull never --remove-orphans api-1 api-2 admin gateway`，最后对 `gateway` 执行 `caddy reload` 使固定路径挂载的 `Caddyfile` 热生效。滚动期间新旧容器短暂并存，数据库迁移需保持向后兼容（如删列分两步提交）；一旦开始迁移失败，保留现场与备份，不自动执行 `goose down`。
   - **状态验收与自动清理**：核对 `redis`、`api-1`、`api-2`、`admin` 全部 `healthy`、三个业务容器的 `org.opencontainers.image.revision` 等于本次提交 SHA，且数据库 `goose_db_version` 等于运行镜像内最新迁移文件编号。全部通过后自动保留 `/opt/aether-personal/backups/pre-*.dump` 最新的 **3 份**（删除更早的旧备份），并执行 `docker image prune -af` 清理未被容器引用的旧镜像。
5. **Cloudflare 边缘原子切换与公网核验**：后端健康后运行 `wrangler deploy --no-autoconfig` 原子发布新前端静态资源与 Worker，校验最新部署 100% 流量指向本次 Version ID，并逐一核验公网 `/`（含与本次构建 `index.html` 的 SHA-256 一致性）、`/manifest.webmanifest`（含 SHA-256 一致性）、`/sw.js`（404）、`/healthz`（200）、`/admin`（404）。注意该顺序决定了**先滚动更新 Go 后端，随后约 10–30 秒再切流 Cloudflare Worker 与前端静态资源**：若某次改动调整了已有 API 路径且采用一步切换，该窗口期及发版前已打开页面的旧版前端在刷新前请求旧路径会短暂返回 404，刷新页面即可恢复；未来面向外部公众要求零感知切换破坏性路径变更时，需分两步先在后端兼容旧路径、待边缘切流后再清理。最后由 `if: always()` 清理 runner 临时 SSH 凭证。

紧急回退应用时，若数据库仍兼容旧代码，可在生产主机修改 `/opt/aether-personal/prod/.env` 中的 `RELEASE_TAG` 为旧提交 SHA 并执行 `docker compose --project-name aether-personal-prod --env-file /opt/aether-personal/prod/.env -f /opt/aether-personal/prod/compose.yaml up -d --wait api-1 api-2 admin`。不要自动对有生产数据的库执行 `goose down`。Cloudflare 的静态资源和 Worker 一起版本化，可通过 Cloudflare 部署回退功能恢复旧 Web 版本。

#### 配置 GitHub production 环境

在仓库 Settings → Environments 创建 `production`，将允许部署的分支限制为 `main`，不设置人工审批，保证 push 后自动运行。为该环境配置以下 Secrets：

| Secret | 内容 |
| --- | --- |
| `PROD_SSH_HOST` | 已有生产主机的地址 |
| `PROD_SSH_USER` | 已有可无人值守 `sudo -n` 权限的部署用户 |
| `PROD_SSH_PRIVATE_KEY` | 专供 Actions 使用的 SSH 私钥；对应公钥在服务器使用 `restrict` 授权 |
| `PROD_SSH_KNOWN_HOSTS` | 经可信渠道核对的主机公钥记录；不在发布时自动信任 keyscan |
| `CLOUDFLARE_API_TOKEN` | 限定维护者账号与目标 Zone 的部署 Token，具备 Workers Scripts Edit、Account Settings Read、Zone Read、Workers Routes Edit 权限 |

为同一环境配置以下 Variables：

| Variable | 内容 |
| --- | --- |
| `CLOUDFLARE_ACCOUNT_ID` | Worker 所属账号 ID |

镜像推送复用 Actions 内置 `GITHUB_TOKEN`（`packages: write`），无需新增仓库 Secret。SSH 严格核对主机公钥，生产 `.env` 与数据库快照始终留在阿里云主机，不复制到 GitHub。

#### 线上排查配置

本机使用 `python3 infra/prod/inspect-prod.py` 排查生产健康、容器日志与只读 SQL 时，读取被 Git 忽略的 `.local/publish.json`：

```sh
mkdir -p .local
cp infra/prod/publish.example.json .local/publish.json
chmod 600 .local/publish.json
```

`ssh_host` 填本机可无人值守登录且具备 `sudo -n docker` 权限的 SSH alias 或 `user@host`，`ssh_config` 填本机 SSH 配置路径（使用默认 `~/.ssh/config` 时可删去该字段），`public_url` 填公开 HTTPS 聊天地址。

#### 手工备份与恢复

需要手工额外备份时（原 `prod-*` 命令仍可用于首次安装和手工运维）：

```sh
make prod-backup
```

成功后文件位于被 Git 忽略的 `infra/prod/.local/backups/`。脚本使用 PostgreSQL 自定义格式，失败时删除未完成的文件，文件仅当前用户可读写。自动发布生成的最近三份快照位于主机 `/opt/aether-personal/backups/pre-*.dump`；同机快照用于防范迁库或误操作，需要异机容灾归档时另行复制并妥善保管主加密密钥 `SERVICE_ENCRYPTION_KEY`。

恢复时先停止写入，并使用独立空数据库验证。将备份文件传给 PostgreSQL 容器中的 `pg_restore --exit-on-error --no-owner --no-acl -U aether -d <空数据库>`，核对 goose 版本与关键表行数后再安排切换。不要直接在正在使用的生产库中验证恢复。

## 本地验证记录

2026-10-26，在独立 Compose 项目与数据库中完成以下验证，没有发布 Cloudflare，也没有使用生产供应商凭证：

- 前端 TypeScript、Lynx 与 Web 构建通过，构建过程仍有 Lynx ObjectRef 警告。
- Worker 通过语法检查与 Wrangler dry-run，部署工具依赖审计为零漏洞。`undici` 覆盖到兼容的 `7.30.1` 修复上游工具依赖中的漏洞。
- Go 与管理看板镜像构建成功，PostgreSQL 18 完成全部 12 个迁移，后端和看板健康检查通过。
- 实际经过本地 Workers Runtime、Caddy、生产模式 Go 和 PostgreSQL，验证静态资源、预置验证码验证登录、历史读取、退出及会话撤销。该预置验证码不证明 Resend 已送达邮件。
- 聊天与桌面 WebSocket 均完成 Upgrade，并收到 Go 对无效令牌返回的 1008 关闭码。没有用该检查冒充真实桌面画面验收。
- 源站无凭证返回 403，源站管理 API 返回 404，Worker 不提供开发登录和管理 API。检查中发现并修正了 Caddy 指令排序导致管理路径未被先行拦截的问题。
- 使用实际备份脚本导出数据库，在另一空数据库恢复，核对迁移版本 12 与用户行数 1。备份权限为 600，文件名在 macOS 与 Linux 使用兼容的随机后缀。

2026-10-27 前端改为 React Web/PWA，当前本地验收见 [`frontend/README.md`](../../frontend/README.md)。上述 Lynx 构建记录保留为历史，不代表当前 PWA 的真机或生产验收。

## 官方资料

- [Workers Static Assets](https://developers.cloudflare.com/workers/static-assets/)
- [静态资源和 Worker 路由配置](https://developers.cloudflare.com/workers/static-assets/binding/)
- [Workers WebSocket](https://developers.cloudflare.com/workers/runtime-apis/websockets/)
- [Caddy 反向代理](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)

### 聊天附件迁移到 Cloudflare R2

1. 在 Cloudflare 控制台的 R2 Object Storage 创建私有 Bucket。现有实例使用原名 `aether-personal-images-20261102`，因为历史消息的 `oss://` 引用包含 Bucket 名。保持公共访问关闭。
2. 打开 Bucket → Settings → CORS Policy，将 `infra/r2/cors.json` 粘贴到 JSON 编辑器。自建实例把 AllowedOrigins 改成实际聊天站点。
3. 在 R2 → Manage API Tokens 创建仅限该 Bucket 的 Object Read & Write 凭证，保存 Access Key ID、Secret Access Key，并记下 Cloudflare Account ID。迁移前单独保管旧 OSS 凭证，数据库迁移 00073 删除旧配置，Down 只能恢复约束。
4. 用 `rclone config` 配置两个 S3 remote，分别命名为 `oldoss` 和 `newr2`。源选择 Alibaba，填源地域和 OSS endpoint，源身份需列举与读取对象。目标选择 Cloudflare，endpoint 填 `https://<account_id>.r2.cloudflarestorage.com`。按原对象键复制和逐字节核对：

   ```sh
   bucket=aether-personal-images-20261102
   rclone copy "oldoss:$bucket" "newr2:$bucket" --progress
   rclone check "oldoss:$bucket" "newr2:$bucket" --one-way --download
   ```

5. 切换期间暂停旧应用的附件写入，并等已签发的 PUT 链接过期（10 分钟）。再执行一次复制与核对以覆盖新增对象，将 `R2_ACCOUNT_ID`、`R2_BUCKET`、`R2_ACCESS_KEY_ID`、`R2_ACCESS_KEY_SECRET` 写入生产 `.env` 后发布新版本。
6. 恢复写入，打开一张历史图片、下载一个旧文件，再从聊天页面新上传一个附件并刷新预览。切换验收完成前保留旧 Bucket。
