# 04 消息与实时通信 `已实现`

用户原话：

> 我希望做成 web socket，即，一打开聊天页面，就建立起双向通信的通道。

> 我想采取类似这样的架构：生产者、共享存储、消费者。

> 把 messages 表里，没有发给用户的消息全部发给用户不就行了嘛？

2026-10-28，用户进一步要求：

> 修改一下项目的架构：访问主页直接与后端进行 web socket 连接，此时显示 loading 态，连接好了之后直接通过这个通道进行通信。

> 我想定义一下后端会传来的事件类型们，然后在一个文件里专门中转这些事件

2026-11-27，用户确认将聊天通信协议对齐为「**HTTP 负责全部请求-响应（认证、首屏与历史翻页、历史搜索/上下文、发消息、图片与文件直传预签名），WebSocket 仅作为已登录用户的单向实时推送通道**」（取代 2026-10-28 的全量 WebSocket RPC 方案）。选择理由是：消除前后端手搓 `request_id`/`Deferred` RPC 层与单连接命令串行队头阻塞、让弱网或滚动发布期间发消息与搜索不再受 WS 断连阻断、避免未登录用户占用长连接，并与已有的 `/uploads/presign`、`/model-settings`、`/memory-files` 等 HTTP 接口统一鉴权与可观测性模型。

服务器实时推送事件仍先集中定义、再由一个文件统一中转：后端推送事件结构只定义在 `backend/internal/httpapi/events.go`（仅保留 `ready` 与 `messages`）并经 `eventRelay` 写出；前端在 `frontend/src/lib/serverEvents.ts` 定义对应的校验结构，`frontend/src/lib/ServerEventRelay.ts` 是前端唯一接触聊天 WebSocket 的文件，负责首帧 `hello` 鉴权与下行事件解码。

## 整体结构

2026-11-11 更新：后端采用对齐 LangSmith Data Plane 的**对等无状态多容器架构**（生产单机部署 `api-1`、`api-2` 与纯内存 `redis`），每个容器同时接收 WebSocket 与运行 Main。选择理由是在不增加额外主机成本的前提下，消除发布更新与单容器异常期间的连接中断，详见 [05](05-main-runtime.md#对等多实例调度与停机交接2026-11-11)。

- 消息、记忆和轨迹 100% 保存在 PostgreSQL，进程与 Redis 均不保存业务持久状态。
- WebSocket 负载均衡无需配置 Sticky Session：HTTP `Upgrade` 完成后即固定在所连容器，跨容器实时推送通过 Redis Pub/Sub 频道 `chat:notify` 广播用户 ID，持有该用户连接的容器收到后各自查表推送。
- 用户消息提交后，`Manager.Wake` 通过单次 Redis Pipeline 发布 `agent:input`（跨实例打断未占位思考）并去重推入 `agent:wake_queue`（唤醒空闲容器竞争消费）。
- PostgreSQL 不再占用池外 `LISTEN` 长连接，完全回归短事务读写。

## 一条消息的完整路径

```mermaid
sequenceDiagram
    participant App
    participant API as 接入容器：HTTP API
    participant WS as 接入容器：WebSocket 推送
    participant DB as PostgreSQL
    participant Redis as Redis（纯内存信号）
    participant Runner as 执行容器：Main 运行时
    participant Model as 模型供应商

    App->>API: GET /api/auth/session + GET /api/messages（并行）
    API-->>App: 会话信息 + 首屏历史 + change_cursor + Main 状态
    App->>WS: hello {token, last_change_cursor}
    WS-->>App: ready {change_cursor} + 增量 messages
    App->>API: POST /api/messages {client_message_id, parts}
    API->>DB: 事务：按用户加写入锁，插入消息（幂等返回行）
    API->>Redis: 去重入队 agent:wake_queue + PUBLISH chat:notify
    API-->>App: 200 {message, change_cursor}（本端立即进列表并清空输入框）
    Redis-->>WS: 广播唤醒该用户的其他设备/标签页补推
    Redis-->>Runner: BLPOP 取出 user_id，抢租约并递增 main_lease_epoch
    Runner->>Redis: 抢锁成功，PUBLISH chat:notify
    Redis-->>WS: 收到该用户广播，唤醒连接查表
    WS-->>App: messages {main_thinking: true}
    Runner->>DB: 读取上下文
    Runner->>Model: 指令注入（不可见 user）+ 按组装规则展开的原生消息 + 工具
    Model-->>Runner: assistant 消息（正文即回复，可含工具调用）
    Runner->>DB: 事务：校验 main_lease_epoch，保存模型输出与工具结果
    Runner->>Redis: 释放租约，PUBLISH chat:notify
    Redis-->>WS: 收到该用户广播，唤醒连接查表
    WS-->>App: messages {Main 的回复, main_thinking: false}
```

### 用户发消息

1. App 调用 `POST /api/messages`（Bearer 鉴权），`client_message_id` 由 App 生成；消息暂不进入消息列表，输入框保留内容并显示“发送中…”。发送走独立 HTTP 请求，不再受 WS 临时断线重连阻断。
2. 后端校验：`client_message_id` 为合法 UUID；支持文字、引用、图片与工作区文件组成的 `parts` 列表；至少一项非空，正文与引用合计不超过 64,000 个字符（防止超长消息撑爆上下文、耗费模型费用）。不合法返回 `400 Bad Request` 与错误提示，不断开 WebSocket。
3. 存入 `messages`，`id` 与 `sequence` 都由数据库在插入时生成；同一用户下 `client_message_id` 已存在时不重复保存，直接返回已存在的原消息行。
4. 事务提交后立刻唤醒 Main（`Manager.Wake`）并发布 Redis `chat:notify` 让同账号其他端同步，同时 HTTP `200 OK` 直接返回带预览签名的 `message` 与 `change_cursor`。App 收到 `200` 立即把消息合并进列表并清空输入框（不提前跳大 `last_change_cursor`，避免跳过此前尚未推到的助手消息）；WS 后续推回同一条消息时按 `id` 幂等去重。请求超时或失败时输入框显示错误并保留内容，再按发送仍沿用同一个 `client_message_id` 重发。
5. 空闲 Runner 抢到 Redis 执行租约后广播 `chat:notify` 亮起思考气泡；运行结束释放租约后再次广播收起思考气泡并推回 AI 回复。Main 的运行见 [05 Main 运行时](05-main-runtime.md)。

## WebSocket

使用 `coder/websocket` 库，连接地址 `GET /api/ws`。2026-11-27 起，WebSocket 仅用于**已登录用户**的单向实时推送（增量消息、Main 思考态与失败态），登录、首屏与历史翻页、历史搜索、消息发送及分享管理全部走标准 HTTP。

- 浏览器中的 WebSocket 不能自定义 `Authorization` 请求头，因此建连后前端立刻发送唯一的上行帧 `hello`（携带 `token` 与可选 `last_change_cursor`）；5 秒内未收到合法 `hello` 即断开，令牌缺失或失效直接以 `"unauthorized"` 关闭。不把令牌放在网址中，避免被写入访问日志。
- 鉴权靠 `hello` 中的令牌而非 Cookie，跨站页面无法冒用身份，因此不校验 Origin（Web 客户端可能部署在其他域名）。
- 握手通过后后端调用 `connection.CloseRead(ctx)` 自动处理底层 Ping/Pong/Close 控制帧并在对端关闭或发来非法业务帧时退出，主循环只响应 Redis 唤醒信号与 30 秒心跳 Ping。
- 2026-11-03，用户确认切换标签页或把浏览器切到后台时保持连接：页面隐藏不再主动关闭 WebSocket，也不暂停自动重连；网络恢复时即使页面仍在后台也尝试重连，返回前台时确保连接存在。真正离线或离开页面时仍关闭连接，恢复网络或返回页面后重连；手机系统冻结或回收网页后靠重连与变更游标补齐。

前端建连后发往后端的唯一上行帧：

| 帧 | 说明 |
| --- | --- |
| `{"type": "hello", "token": "...", "last_change_cursor": "123"}` | 建连后的第一帧；`token` 必填，`last_change_cursor` 为最后收到的变更序号（十进制字符串），用于续推补齐 |

后端发往前端的推送事件只在 `events.go` 与 `serverEvents.ts` 两处对应定义，并分别由后端 `eventRelay` 与前端 `ServerEventRelay` 中转：

| 事件 | 说明 |
| --- | --- |
| `{"type": "ready", "change_cursor": "123"}` | 鉴权通过并已注册订阅，返回本次连接的起始同步游标 |
| `{"type": "messages", "messages": [...], "main_thinking": false, "main_failed": false, "change_cursor": "123"}` | 增量可见消息与 Main 处理、失败状态；失败时列表底部显示重试提示，新输入清除，重连或刷新从数据库恢复 |

2026-11-03，助手开始输出时先占住行位置，整条回复完成后才对用户可见。一条旧行可能晚于后来的用户消息推送，因此聊天按 `position` 排序，实时同步单独用 `change_cursor`。新可见消息用写入时的序号，隐藏行转为可见时分配一个新的变更序号。首屏 `GET /api/messages` 先读取推送游标再取历史，期间提交的消息在 WS 续推时按 ID 去重。历史翻页 `GET /api/messages?before=...` 只推进历史断点。

### 推送的消息

| 字段 | 说明 |
| --- | --- |
| `id` | 显示 ID：用户与 Main 的消息都用所在行 ID（Main 一行至多一条正文消息） |
| `position` | 所在行的 ID，用于显示排序和向前翻页 |
| `client_message_id` | 仅用户消息有；对应 App 发送时生成的 ID |
| `sender` | `user` 或 `main` |
| `text` | 正文文字，兼容旧客户端 |
| `parts` | 用户消息的有序多模态内容；图片项的 `url` 是本次读取生成的临时预览地址 |
| `created_at` | 写入时间 |

## 引用、图片与多模态输入框

2026-11-02，用户要求引用和图片上传对齐 Aether Start，并进一步要求多模态输入框、图片存入阿里云 OSS，由后端转为 base64 再发给模型。

输入框以 Enter 换行、Ctrl+Enter 发送，中文输入法确认候选字不发送。2026-12-02 先将图片与工作区文件移至输入框上方单排横向滚动的独立托盘，随后进一步确认将**引用也升级为原地批注式引用并合并进同一上方横向滚动托盘**：选中消息正文点击「引用」后，不再立即把裸引用塞入正文行内，而是在选区处弹出极简浮层（仅含自增高 `<textarea>` 与提交按钮，打开期间通过 `CSS.highlights` 保留原文高亮，`Enter` 插入、`Shift+Enter` 换行、`Esc` 或点击外部关闭，留空也允许插入纯引用），确认后作为 48px 高的引用卡片与图片、文件按添加顺序混排在上方托盘中；点击托盘引用卡可原地再次编辑批注，点 `×` 移除。随着图片、文件、引用全部迁至上方托盘，主输入区不再存在行内节点，同步移除 Tiptap 依赖并改回自增高原生 `<textarea>`（保留粘贴文件直入托盘与当前标签页 `sessionStorage` 文字草稿；附件与引用草稿只保留在内存，卸载或切换会话时自动中断在途上传、释放 `blob:` URL 并清空）。2026-12-04 起，已开通工作区账号单次粘贴超过 4,000 字符或 100 行的纯文本时，输入框自动拦截并封装为 UTF-8 `.md` 文件（`pasted-YYYYMMDD-HHMMSS.md`）直入上方托盘上传，同时保留输入框既有文字，避免大段粘贴撑爆聊天正文与首轮上下文；剪贴板含图片/文件时仍按原文件粘贴逻辑优先处理，未开通工作区账号保持原生纯文本粘贴。上传队列仍采用「先直接插入占位符 → 再逐个校验入队（Effect `Semaphore(4)` + `FiberMap`）」，上传期间不锁入口、不显示底部“正在上传附件…”文字行与 error toast，单文件失败保留卡片并叠加可点击重试的 `failed` 图层且不占配额。托盘存在上传中或失败卡片时禁用发送，全部就绪后按「托盘条目（按插入顺序） + 主输入框正文」拼装标准 `parts` 提交。

同日按用户要求细调输入框内部元素：面板内边距 12px，内容区与工具栏相隔 8px，正文行高 32px，相邻段落相隔 4px。引用与图片节点统一为 44px 高、两侧各留 4px；缩略图为 36px 方形并完整显示，引用过长时单行省略、悬停可读全文。删除按钮在节点内居中，占用独立空间，不覆盖文字或图片。工具栏按钮在桌面为 40px，触屏为 44px；桌面展示 Ctrl+Enter 提示，焦点和悬停状态沿用当前主题。空输入框不显示占位文字。这样文字与附件混排时有稳定的对齐和间距，也更容易点选与删除。 已在桌面与 320px 内容宽度下检查长引用和图片混排，无横向溢出，引用与图片的删除、撤销均可正常使用。

用户进一步要求光标不要与节点重合。节点外壳在卡片两侧各保留 4px 内边距，让原生光标落在卡片边框之外；不向正文添加空格或零宽字符，避免改变发送内容和方向键的移动次数。已检查引用前、相邻节点之间、图片后的落点，以及节点之间的文字插入与撤销。

选中同一条消息内的可见文字后显示“引用”按钮，点击后原地弹出极简批注浮层，输入后插入到主输入框上方托盘。引用保存文字快照、可选用户批注（`comment`）、消息 ID 与可见正文中的起止位置；发出后带批注的引用在用户气泡内按「可点击回看原文的引文块 + 紧贴下方的批注文字」成组展示（批注本身标为可引用正文，纯引用保持原样式不变），发给模型时紧跟 `批注：<comment>` 一一对应。历史中的引用可以回到原文，必要时继续加载更早历史；浏览器支持 CSS Highlight 时高亮所选文字，否则提示整条消息。代码工具栏和公式隐藏 MathML 不计入正文位置。迁移 `00078` 同步更新 `chat_message_text` 将非空引用批注纳入搜索索引（无批注历史行输出保持不变）。

2026-11-11，用户确认自己发出的消息也可以这样引用。位置只计用户自己写的文字，按各段原文顺序拼接；气泡里已有的引用卡片、图片、文件名和「展开全文」不计入。理由是回看高亮和发给模型的快照都要落在选中的原文上，附件和操作按钮不是正文。引用数据结构、条数上限和模型看到的「引用（参考原文）」格式不变。

消息的 `parts` 有四种类型：`text` 保存正文，`quote` 保存引用快照与位置，`image` 保存文件名、OSS 对象引用、字节大小和 MIME 类型，`file`（2026-11-11 新增，面向已绑定工作区的账号）保存任意格式工作区文件的文件名、OSS 持久引用、字节大小和 MIME 类型。发送、重发、历史展示与模型内容均保留这些项的先后顺序。允许只发引用、只发图片或只发文件。2026-12-02 起单图上限由 4 MiB 提升至 20 MiB 并移除独立的 8 MiB 图片合计上限：每条最多 20 段引用、8 张视觉图片（单张 `<= 20 MiB`，支持 PNG、JPEG、GIF 和 WebP）、10 个工作区文件（单个与整条消息全部图片加文件合计均 `<= 50 MiB`）。按需导入工作区（`sandbox_import_file`）与 `sandbox_send_file` 独立气泡详见 [07](07-sandbox.md#聊天--mntworkspace-双向文件流转2026-11-11)。

聊天附件通过 `POST /api/uploads/presign` 获取 10 分钟有效的 R2 PUT 地址和 24 小时预览或下载地址。签名绑定大小、媒体类型、缓存策略与 `If-None-Match: *`。浏览器自动填写 Content-Length，图片与文件直传超时统一为 300 秒。图片提交时通过 R2 `Range: bytes=0-511` 仅拉取头部校验真实魔数并从 `Content-Range` 核对总大小（避免校验阶段把大图整块读入内存），工作区文件通过 HeadObject 核对大小。模型请求前由后端去重并并发从 R2 读取图片转换为 base64。

对象存储采用私有 Cloudflare R2。沿用原 Bucket 名、对象键与 `oss://` 引用，使历史消息无需重写。2026-11-30 起，R2 的 Account ID、Bucket 与 S3 凭证统一改由部署环境变量（`R2_ACCOUNT_ID`、`R2_BUCKET`、`R2_ACCESS_KEY_ID`、`R2_ACCESS_KEY_SECRET`）提供并在后端启动时构造单一复用客户端，不再放入管理看板。2026-12-01 起移除 Redis 图片旁路缓存（不再写入 Redis 或在上下文 `compact` 后执行缓存淘汰）：理由是 R2 本身零出站流量费，去掉几 MB 级别的图片大对象后可消除单线程 Redis 的 Big Key 阻塞风险并保持架构简洁，同时在 `ResolveMessages` 中对多张唯一图片采用受限并发（上限 8）拉取以控制多图延迟。切换步骤见[部署说明](09-deployment.md#聊天附件迁移到-cloudflare-r2)。

新增迁移 `00022` 修复多段内容搜索文本提取时的 SQL 运算顺序问题，`00023` 将 `aliyun_oss` 纳入服务目录。两项均在隔离数据库中验证执行、回滚、再执行。 已实际验证文字与引用混排、删除与撤销、上传失败保留草稿、Enter 换行与 Ctrl+Enter 发送。OSS 图片实际上传后，消息中为对象引用，模型调用存档中为 base64，OpenRouter 与 ikun Gemini 均正确识别了用于验收的红色正方形与蓝色圆形。粘贴图片、纯图片发送和刷新后恢复也已通过实际验收；未登录上传、不支持的格式、超大图片和跨用户图片引用均被入口拒绝。

## 消息状态

用户原话：

> 我希望给用户发的消息添加这么几个状态：sending，delivered，read

| 状态 | 含义 | 判断方式 |
| --- | --- | --- |
| `sending` | App 已发出，后端尚未确认 | 只存在于 App |
| `failed` | 请求未发送成功（如断网），用户可点击重发 | 只存在于 App |
| `delivered` | 已存入数据库，Main 尚未加入上下文 | `sequence` 为空 |
| `read` | Main 已加入上下文 | `sequence` 有值 |

不新增列，后端返回消息时由 `sequence` 算出 `delivered` / `read`。

2026-11-02，用户要求去掉已读状态，并重新规定消息状态：

> 把已读什么的状态去掉。

> 只有发送成功或失败，但是只有发送失败才显示错误

> 输入框负责展示发送中状态，message list不展示这个状态。

本段取代上表。消息只有发送成功与发送失败两种结果，消息列表里的消息不带任何状态标记：

- 发送中：消息不进入列表，内容留在输入框，输入框显示“发送中…”，发送按钮不可用。
- 发送成功（收到 `delivered`）：消息随后端推送出现在列表中，输入框清空，不显示任何回执。
- 发送失败（超时或断线）：输入框显示“发送失败：原因”并保留内容；再按发送沿用同一个 `client_message_id`，后端若其实已经保存过就不再重复保存。

后端同时删除待读机制（`sequence` 入库即分配，见 [05](05-main-runtime.md#运行循环-已实现)），`messages` 与 `history` 事件不再带 `read_up_to`。选择理由：已读只反映 Main 何时把消息放进上下文，对用户没有可以采取的行动；真正需要用户处理的只有发送失败。把发送中的状态放在输入框里，列表中就只有已经存进数据库的消息，前端不必再维护本地临时消息与服务器消息的对应和排序。

## 推送

- 每条 WebSocket 连接记录自己推送到的消息位置。同一用户可有多条连接（多设备或连在不同后端容器），因此不能在消息上标记“已发送”。
- 收到 Redis `chat:notify` 频道中该用户的广播后，持有其连接的容器唤醒本地连接，从 `messages` 查出变更序号大于该连接断点的可见消息，连同 Main 处理状态推送给 App。
- 前端首屏通过 `GET /api/messages` 拿到最新一页历史、`change_cursor` 与 Main 状态，随后在 `hello` 中带上该游标建立推送连接；断线重连时同样在 `hello` 中带上最后收到的变更序号补齐增量；向前翻页通过 `GET /api/messages?before=<id>` 拉取。
- 每个后端容器用 `ChannelWithSubscriptions` 订阅 Redis `chat:notify`，首次连接与断线重连收到 `subscribe` 确认后自动触发 `wakeAll()` 让本机所有聊天连接补查，避免断连窗口漏推。

## 助手消息宽度

2026-11-02，用户先要求 assistant message 的宽度变成 full，随后改为 `w-fit`、最大宽度不超过消息区域。助手消息列使用 `width: fit-content` 与 `max-width: 100%`，短回复按内容收缩，长回复可以使用消息区域的完整可用宽度，不再受 `84%` 与 `720px` 的单条消息上限约束。消息区域原有的居中最大宽度、左右留白和消息间距保持不变，用户消息宽度也保持不变。选择理由是让短回复紧凑，同时保留长回复的阅读宽度。

## Main 思考气泡 `开发中`

2026-10-23，用户要求：“我希望main在thinking的时候，展示小气泡”。聊天列表底部显示一个与 Main 消息同色的小气泡，内含三个圆点（2026-11-25 起前端移除全部动画与过渡，改为静态展示、直接显隐）；完成、失败或断线后收起。不新增聊天消息，不展示思考内容，也不根据回复文本或固定计时猜测是否结束。

WebSocket 的每个 `messages` 帧包含 `main_thinking` 布尔快照。当前用户的 Main 持有 Redis 执行租约或有运行中的后台 Subagent 时为 true（2026-11-12 起由持有租约与后台运行状态决定，排队等待领单期间保持 false，真正认领开跑时才亮起）；Main 已释放租约且无运行中 Subagent 时为 false。状态依据 Redis 租约与数据库查询，首次连接与重连都会同步，历史翻页不覆盖这个实时状态。Runner 抢占租约与释放租约时均通知连接重新查询，30 秒心跳也重新同步以补偿漏通知。

用户上翻历史时，不因气泡变化强制滚动。读屏标签为“aether 正在处理”。选择理由是用户能确认 Main 仍在处理，同时保持只有消息列表和输入框的界面。

已通过 Go 构建、静态检查、现有 PostgreSQL 集成检查，以及 Flutter 静态检查、14 项现有测试与 Web 构建。真实聊天任务中已观察到三点气泡，并确认任务完成后自动收起，刷新后的空闲状态无残留；未新增测试文件。

## 用户能看到的消息

当前实现中，用户只能看到两类消息内容：自己发的消息，以及 Main 模型生成的正文（2026-10-30 起取代旧的 `send_message(to=user)` 方式，详见 [05](05-main-runtime.md#main-如何回复用户)）。

2026-11-02 起用 `messages.visible` 列显式记录（`00021`）：聊天查询只取 Main 列表中 `visible = true` 的行。真人消息写入时即为 true，Main 助手行落库时为 true，其正文仍在 Go 代码中提取（`agent.AssistantTextToUser`），正文非空才产生一条显示消息；指令、Agent 间投递、运行时提醒、工具回执与摘要为 false。文字仍只存一份，不加 `user_visible_text` 列。
- 后端等模型整条回复生成结束、助手消息落库后才经 NOTIFY 推送整条正文，不向前端逐段推送生成中的文字。

## 历史消息

历史消息与搜索均走标准 HTTP（Bearer 鉴权）：

- `GET /api/messages`：首屏取最新一页（50 条可见消息）以及当前 `change_cursor`、`main_thinking`、`main_failed`。
- `GET /api/messages?before=<uuid>`：以 UUIDv7 消息 ID 为游标向前翻页，每页 50 条可见消息。
- `GET /api/messages/search?q=<keyword>&before=<uuid>`：按关键词搜索当前用户可见消息。
- `GET /api/messages/files?kind=all|file|image&q=<keyword>&before=<uuid>:<part_index>`：2026-12-02 新增，依托 `messages_chat_attachments_idx` 部分索引（`00077`）按 `(message_id, part_index)` 复合游标分页返回当前用户主对话中双向收发的全部文件与图片（不含模型内部视觉自检截图），现场签发 24 小时 R2 预览和原文件名下载链接，并可跳回原消息上下文。
- `GET /api/messages/{id}/context?direction=around|older|newer`：按锚点加载独立历史上下文窗口。
- `POST /api/messages/{id}/speech`：2026-12-03 新增，按当前用户校验助手消息归属，返回私有 R2 的 24 小时可拖动 WAV 预签名播放链接。

## 助手消息朗读（Read Aloud，2026-12-03）

- **语音合成与凭证**：复用管理看板已配置的官方 Google Gemini 服务凭证（`services.Gemini`），固定使用低延迟模型 `gemini-3.8-flash-lite-tts` 与默认音色 `Kore`，不新增第三方服务或前端音色配置项。
- **轻量 Markdown 清洗与长文分段**：后端在调用 TTS 前剥离代码块（有正文时替换为「代码略」，纯代码块返回 400）、图片、链接地址、表格分隔符与粗体/标题符号，超过 1,500 字符的长文按段落与句末标点切块顺序合成，将 24 kHz 16-bit 单声道 PCM 直接拼接并补写 44 字节标准 WAV 头（纯 Go 零外部依赖）。
- **一次性生成 + R2 唯一事实缓存 + Redis 跨容器去重**：不在 PostgreSQL 建表或持久化每条消息的音频生成状态，避免多份事实不同步与进程重启后的僵尸 `generating` 状态；直接以私有 R2 确定性路径 `aether-chat/<user_id>/speech/<message_id>/<model>_<voice>_<hash>.wav` 为唯一事实，首次未命中时通过纯内存 Redis 短锁（90s TTL）+ Pub/Sub 跨 `api-1` / `api-2` 去重生成（脱离客户端取消完成落盘，仍遵守停机排空），再次重听经 `HeadObject` 命中后直接签发 24 小时 R2 预签名链接供浏览器原生 `<audio>` 秒播与拖动进度。
- **前端气泡内联声波 UI**：仅在已登录聊天主列表的有正文助手气泡底部呈现（公开分享页与历史搜索窗口保持纯净）；待机时顶部带虚线、左对齐「朗读」按钮，点开后原地展开纸面内嵌胶囊（播放/暂停、56 根均匀细圆头声波支持点击/拖拽定位、时长、1×–2× 倍速与收起），复用单一 `<audio>` 元素在点击同步调用栈解锁以兼容 iOS Safari / PWA，并接入 `MediaSession` 锁屏控制；仅当正在朗读的气泡滚出当前视口时，右上角浮现同材质回跳小胶囊，点击平滑滚回原消息。

- 部分行（Main 未发消息给用户的 `assistant` 行）不产生可见消息，因此后端会继续往前查，直到凑满一页或没有更早的行。

## 消息 ID 与重发

- 所有消息的 `id` 由数据库生成（`uuidv7()`），用于排序：若由 App 生成，UUIDv7 中的时间来自手机，手机时钟不准或被伪造时顺序会错乱。
- `messages.client_message_id`（App 生成，同一用户下唯一）只用于识别重发：断网导致 `delivered` 未送达时，用户在输入框再按发送会带同一个 `client_message_id`，后端发现已存在则不再保存，直接回复 `delivered`。输入框内容被修改或发送成功后才换新的 `client_message_id`。

## 写入顺序

`id` 与 `sequence` 都在执行插入语句时分配，提交后才能被查到。即使只有一个进程，WebSocket、Runner 与定时调度器也可能同时写入同一用户的消息，先分配到编号的事务可能后提交；连接若已把推送位置更新到较大的编号，较小的那条会被永远跳过。

因此，往某个用户的消息列表插入消息时，在同一事务中先执行 `pg_advisory_xact_lock`（按用户区分）再插入，提交时自动释放。同一用户的写入因此排队进行，先分配编号的一定先提交，按“位置之后”查询不会漏。每次只排队几毫秒，不同用户互不影响。

UUIDv7 的时间来自数据库服务器时钟；时钟被人为往回调时，新 `id` 可能小于旧 `id`。服务器时钟同步通常是逐渐校准，风险可接受。

写入锁与 Main 的串行执行是两回事：

| 机制 | 范围 | 作用 |
| --- | --- | --- |
| 写入锁 `pg_advisory_xact_lock('messages:<user_id>')` | 单个插入/校验事务，提交时自动释放 | 同一用户的插入与代数校验按单向锁序排队，保证 `id` 顺序与提交顺序一致且不死锁 |
| Redis 用户租约 `agent:lease:<user_id>` + `users.main_lease_epoch` | Main 运行全程（30s TTL，每 10s 续期），结束后释放 | 跨容器保证同一用户同一时间只有一个有效 Runner；栅栏代数阻止超时残留的旧容器改写新容器数据，见 [05](05-main-runtime.md#对等多实例调度与停机交接2026-11-11) |

## 暂不采用、以后再评估

- 将“连接服务器”与“agent worker”拆成两组机器：当前规模下每个后端容器对等兼任两种角色，运维最简单；未来超大规模时可按需拆分。
- 多台主机分布式部署：当前在单机上部署双容器与同机纯内存 Redis（零新增云账单），后续若跨多主机只需将 `DATABASE_URL` 与 `REDIS_URL` 指向 VPC 内的托管实例。
- 边生成边显示：Redis Pub/Sub 通道已就位，后续如需逐段流式推送可直接复用。

`待确认`：边生成边显示的推送方式；各平台的 WebSocket 连接恢复行为；其他平台的连接与部署验收。
