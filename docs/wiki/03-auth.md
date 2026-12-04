# 03 认证 `已实现`

2026-12-04 起，终端用户彻底改用**用户名 + 密码**注册与登录（迁移 `00084_username_password_auth.sql`），移除邮箱验证码、Resend 发信依赖与 `login_codes` 表。理由是国内手机用户日常极少打开邮箱 App，收发邮件验证码链路割裂；改为纯用户名 + 密码并规范表单 `autoComplete` 属性后，手机系统自带密码管理器可自动保存并面容/指纹填充，无需切换 App 且不受国内短信/微信企业资质门槛限制。

所有认证与聊天读写统一走标准 HTTP（`GET /api/auth/config`、`POST /api/auth/register`、`POST /api/auth/login`、`PATCH /api/auth/account`、`POST /api/auth/dev-login`、`GET /api/auth/session`、`POST /api/auth/logout`），未登录时不建立聊天 WebSocket，登录拿到 Bearer 令牌后才连接 `/api/ws` 接收实时推送（见 [04 消息与实时通信](04-messaging.md#websocket)）。管理看板由 Cloudflare Access 在边缘托管认证，见 [08](08-admin-observability.md#权限与-api)。

## 生产注册范围

2026-10-26，用户确认首版直接向公众开放注册，不要求邀请码或人工审核。2026-10-30，用户确认先无限额度开放，不设置每用户每日输入次数、模型费用额度或全站模型费用上限，由注册与登录防刷保护守住入口边界。

## 本地开发登录

2026-10-28，用户确认本地 dev 默认无需登录，直接使用固定测试账号。`APP_ENV=dev` 时后端在 `GET /api/auth/config` 中标记 `dev_login: true`，前端未登录时自动调用 `POST /api/auth/dev-login`，创建或复用 `dev@example.com` 并签发普通聊天会话。自动登录失败时保留「开发测试登录」按钮供重试。`prod` 的 `GET /api/auth/config` 返回 `dev_login: false` 及 Turnstile 公开站点密钥，且后端 `POST /api/auth/dev-login` 返回 403。

## 流程

```mermaid
sequenceDiagram
    participant App
    participant API as Go 后端
    participant CF as Cloudflare Turnstile
    participant DB as PostgreSQL

    App->>API: GET /api/auth/config
    API-->>App: {dev_login, turnstile_site_key}
    App->>CF: 完成安全验证，获取一次性 turnstile_token
    alt 注册
        App->>API: POST /api/auth/register {username, password, turnstile_token}
        API->>CF: siteverify (action = register)
        API->>DB: 写入 users(username, argon2id_hash) 与 sessions
    else 登录
        App->>API: POST /api/auth/login {username, password, turnstile_token}
        API->>CF: siteverify (action = login)
        API->>DB: 按 username 查询并恒定时间校验 Argon2id 哈希；新增 sessions
    end
    API-->>App: 200 {"token": "...", "username": "..."}

    App->>API: 后续 HTTP 请求带 Authorization: Bearer；WS 建连首帧 hello 带令牌
    API->>DB: 按令牌哈希查 sessions，必要时延期
```

## HTTP 认证接口

| 接口 | 成功响应 | 失败响应 |
| --- | --- | --- |
| `GET /api/auth/config` | `200 {dev_login, turnstile_site_key?}` | 公开接口，无需令牌 |
| `POST /api/auth/register` | `200 {token, username}` | 格式无效或 Turnstile 失效返回 `400`，用户名已存在返回 `409`，限流返回 `429`，配置缺失返回 `503` |
| `POST /api/auth/login` | `200 {token, username}` | Turnstile 失效返回 `400`，用户名或密码错误返回 `401`，限流返回 `429`，配置缺失返回 `503` |
| `PATCH /api/auth/account` | `200 {username}`，需 Bearer 会话 | 参数无效或当前密码错误返回 `400`，令牌失效返回 `401`，新用户名冲突返回 `409` |
| `POST /api/auth/dev-login` | `200 {token, username}`，仅 dev | prod 返回 `403` |
| `GET /api/auth/session` | `200 {username, desktop_available}` | 令牌缺失或失效返回 `401` |
| `POST /api/auth/logout` | `204 No Content`，只退出当前设备 | 令牌缺失或失效返回 `401` |

- 用户名去除首尾空格并转为小写后保存与比对（兼容手机输入法自动首字母大写），限制 2 到 64 个字符且不含空白与控制字符。
- 密码长度限制 8 到 128 字节（且不少于 8 个字符），不强制符号组合，减轻手机端输入阻力。
- 已登录用户可在聊天页右上角账号菜单「账号与密码」中随时修改用户名或校验旧密码后更新密码。

## 规则与理由

### 密码哈希与防枚举

- 使用 `golang.org/x/crypto/argon2`（Argon2id，`memory=19 MiB, time=2, threads=1, keyLen=32, salt=16 bytes`），以标准 PHC 字符串保存在 `users.password_hash`，校验时使用 `crypto/subtle.ConstantTimeCompare` 恒定时间比对。
- 登录查无此用户时仍执行一次同参数伪 Argon2id 计算后再返回统一的 `401 用户名或密码错误`，避免通过响应耗时枚举已注册用户名。
- 修改用户名或密码在数据库事务内对 `users` 行执行 `SELECT ... FOR UPDATE`，防止并发改密绕过当前密码校验。

### 登录凭证

- 使用随机令牌 + 数据库记录（`sessions` 表），不使用 JWT：退出登录或管理员删除用户时删除记录，令牌立即失效；删除用户时经级联删除自动清除。
- 令牌在 HTTP 请求中通过 `Authorization: Bearer` 传递，在 WebSocket 建连后的首帧 `hello` 中传递，不使用 Cookie，也不放在网址里。
- 允许多设备同时登录，每次登录新增一条 `sessions` 记录。
- `POST /api/auth/logout` 只退出当前设备（删除当前令牌的记录），前端随即断开推送 WebSocket。
- 滑动过期：连续 30 天不活跃才失效。中间件在距上次延期超过一天时将过期时间推迟到 30 天后，避免每次请求都写库。

### 生产防刷与防爆破

生产 `POST /api/auth/register` 与 `POST /api/auth/login` 均要求携带 Turnstile 的一次性令牌。公开 site key 随 `GET /api/auth/config` 下发，秘密 Key 只在后端；后端调用 Cloudflare Siteverify，要求成功、hostname 与部署配置完全一致，且 `action` 分别匹配 `register` 与 `login`。缺少配置、验证服务不可用或验证失败均拒绝请求，dev 不加载挑战。

IP 只取 Worker 覆盖写入的 `X-Aether-Client-IP`，不信任浏览器传来的同名头或任意 `X-Forwarded-For`。Caddy 的源站凭证和不公开的 API 容器共同构成信任边界。IPv4 归一化，IPv6 按 /64 计数。数据库计数只存地址或用户名的 SHA-256 哈希；超过两天的旧窗口记录会清理。

PostgreSQL 共享以下固定窗口，重连或重启不重置：

| 用途 | 默认限制 |
| --- | --- |
| 调用挑战验证 | 全站每分钟 100 次；每个 IP 每分钟 5 次、每小时 30 次 |
| 注册建号 | 每个 IP 每小时 5 次；全站每分钟 30 次、每 24 小时 500 次 |
| 密码登录 | 每个 IP 每分钟 10 次；每个用户名每 15 分钟 10 次 |

## 远程记忆 MCP OAuth 2.1（2026-11-25）

2026-11-25，用户确认将记忆提取为现有后端直接挂载的远程 MCP 插件（`/mcp/memory`，无状态 Streamable HTTP），并一步到位实现标准 **MCP OAuth 2.1（PKCE `S256` + 动态客户端注册 DCR）**，以支持 ChatGPT Developer Mode、Gemini Apps Developer Mode、Claude、Cursor 等外部产品与 aether 实时双向共享同一份 `/memories` 数据。选择理由是 ChatGPT 与 Gemini 网页端不支持手动填入静态 Bearer Token，而标准 OAuth 2.1 既满足消费级网页端接入，也兼容全部本地开发工具，且将外部权限严格限定在 `scope=memory`（无法访问聊天记录、模型设置或沙箱电脑）。

- **对外源地址配置**：通过环境变量 `PUBLIC_ORIGIN`（如 `https://aether.forkicks.fun`，dev 默认 `http://localhost:$PORT`）统一生成发现文档与回调元数据，避免生产容器经 Caddy 收到源站域名时拼错地址；prod 未配置时不阻断主服务启动，仅 MCP/OAuth 接口返回 503。
- **发现与注册**：
  - `GET /.well-known/oauth-protected-resource` 与 `GET /.well-known/oauth-protected-resource/mcp/memory`（RFC 9728）：声明受保护资源 `<PUBLIC_ORIGIN>/mcp/memory`、授权服务器 `<PUBLIC_ORIGIN>` 与 `memory` 范围；`/mcp/memory` 鉴权失败时在 `401` 响应头携带 `WWW-Authenticate: Bearer resource_metadata="...", scope="memory"`。
  - `GET /.well-known/oauth-authorization-server`（RFC 8414）：声明授权页、换票、注册与撤销端点，以及 `PKCE S256`、`token_endpoint_auth_methods_supported: ["none"]` 和 `authorization_response_iss_parameter_supported: true`（RFC 9207，使 ChatGPT 稳定使用固定回调地址）。
  - `POST /oauth/register`（RFC 7591 DCR）：仅允许 `https://` 或本机回环 `http://`（不含 fragment 与内嵌密码）的回调地址；生产环境复用 `login_rate_limits` 按 IP 与全局窗口限流。不启用 CIMD 远端拉取，避免引入 SSRF 攻击面。
- **SPA 授权确认页（`/oauth/authorize`）**：因系统不使用 Cookie（登录态保存在 `localStorage`）且 Cloudflare Worker 拒绝源站 `3xx` 重定向，`/oauth/authorize` 由前端 SPA 渲染。页面先调用 `GET /api/oauth/authorize/context` 校验客户端与已注册回调（绝不向未验证回调地址重定向），未登录时就地复用现有账号密码/开发登录流程，登录后由用户点击“允许/拒绝”调用 `POST /api/oauth/authorize/decision`（经 `requireChatUser` 鉴权）换取带 `iss` 的回调地址并由浏览器跳转。
- **授权码与令牌生命周期**：迁移 `00067_add_mcp_oauth.sql` 新增 `oauth_clients`、`oauth_authorization_codes` 与 `oauth_tokens`，授权码与访问/刷新令牌在数据库中一律只存 SHA-256 哈希。授权码有效期 5 分钟并在 `POST /oauth/token` 中单次原子删除消费且以恒定时间比对 PKCE `S256`；访问令牌有效期 1 小时，刷新令牌 90 天滑动有效并在每次刷新时单语句原子轮换。`/mcp/memory` 鉴权通过后以 5 分钟节流更新 `last_used_at`。
- **撤销与管理**：提供 `POST /oauth/revoke`（RFC 7009）以及经 `requireChatUser` 保护的 `GET /api/oauth/connections` 与 `DELETE /api/oauth/connections/{id}`，用户在账号菜单「查看记忆 → MCP 接入」弹窗即可复制接入地址、查看已授权应用并随时一键撤销。

## 表结构

迁移 `00001_create_core_tables.sql`、`00002_create_auth_tables.sql` 与 `00084_username_password_auth.sql`：

- `users`：`id`、`username`（非空唯一，由原 `email` 重命名）、`password_hash`（非空 Argon2id PHC 字符串）、`created_at` 等。
- `sessions`：`id`、`user_id`（级联删除，带索引）、`token_hash`（唯一）、`expires_at`、`created_at`。滑动延期不需要额外的列：剩余不足 29 天即说明距上次延期超过一天。
- `login_rate_limits`：`scope`、`key_hash`、`attempts`、`window_started_at`，跨实例共享 Turnstile 挑战、注册、登录与 OAuth DCR 频率窗口。

迁移 `00067_add_mcp_oauth.sql`：

- `oauth_clients`：`id`（`client_id`）、`client_name`、`redirect_uris`、`created_at`。
- `oauth_authorization_codes`：`code_hash` 主键、`client_id`、`user_id`、`redirect_uri`、`code_challenge`、`scope`（`CHECK (scope = 'memory')`）、`resource`、`expires_at`、`created_at`。
- `oauth_tokens`：`id`、`client_id`、`user_id`、`scope`、`resource`、`access_token_hash`（唯一）、`access_expires_at`、`refresh_token_hash`（唯一）、`refresh_expires_at`、`created_at`、`last_used_at`。

## 涉及代码

- `backend/internal/httpapi/auth.go`：登录配置、用户名密码注册与登录、账号改名改密、开发登录、会话查询/登出与 Bearer 鉴权中间件。
- `backend/internal/httpapi/password.go`：Argon2id 密码加盐哈希、恒定时间校验与防枚举伪计算。
- `backend/internal/httpapi/login_protection.go`：Turnstile 校验与 PostgreSQL 共享频率窗口。
- `backend/internal/httpapi/oauth.go`：MCP OAuth 2.1 发现文档、DCR、授权校验与决策、令牌换取/轮换/撤销与连接管理。
- `backend/internal/httpapi/mcp_memory.go`：无状态 Streamable HTTP `/mcp/memory` 处理器与 OAuth Bearer 鉴权中间件。
- `backend/internal/httpapi/websocket.go`：已登录用户的单向实时推送连接（首帧 `hello` 鉴权）；服务器推送事件定义与写出中转见 `backend/internal/httpapi/events.go`。
- `backend/db/queries/auth.sql`、`backend/db/queries/oauth.sql`：认证、限流与 OAuth 的查询。
- `frontend/src/components/login/LoginPage.tsx`、`frontend/src/components/PasswordInput.tsx`、`frontend/src/components/chat/account/ChatAccountSettings.tsx`：登录/注册页、共享密码输入框与账号密码设置弹窗。
- `frontend/src/components/oauth/OAuthAuthorizePage.tsx`、`frontend/src/lib/oauth.ts`：OAuth 授权确认页与前端请求封装。

## 尚未包含

- 其他登录方式扩展（如 Passkey / SSO）。`待确认`
- 过期会话的定期清理。`待确认`
