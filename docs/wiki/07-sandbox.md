# 07 Linux 沙盒工作环境与双向文件流转

2026-10-29 曾决定暂不考虑沙盒并删除早期原型（`00014`）。随后为满足维护者日常代码执行、数据处理与浏览器操作需求，重新接入基于 **阿里云函数计算 Agent Sandbox（FC E2B 协议）+ AgenticFS（NAS Access Point）** 的持久化个人 Linux 电脑，并在 2026-11-11 打通聊天与 `/mnt/workspace` 的双向文件流转。

## 架构与持久边界

- **计算实例可丢弃，工作区持久保留**：每位开通电脑的用户在 `sandbox_workspaces` 表（`00049`）中绑定独立的 AgenticFS Access Point（`server_addr`）与最小权限 RAM 角色（`role_arn`）。FC 计算实例将 Access Point 以 UID/GID `1000` 挂载到 `/mnt/workspace`。2026-12-01 将实例空闲超时策略从 `pause`（深休眠）改为 `kill`（直接销毁，关闭公网流量与自动唤醒）：实测 FC 深休眠期间无磁盘免费额度、持续产生按秒计费的磁盘留存费（占月度沙箱费用近九成），而个人文件、HOME 目录与浏览器 Profile 已全部持久化在 AgenticFS 中；实例超时释放后，下次调用工具收到控制面 404 时自动新建实例并重新挂回同一 `/mnt/workspace`。
- **凭证与配置分层**：VPC、交换机、安全组、模板与空闲超时（`SANDBOX_*`）属于部署基础设施环境变量；FC API Key 保存在管理看板「服务配置」的 `aliyun_fc` 加密记录中；每个运行实例的 AIO 令牌与流量访问令牌（`00050`）用部署主密钥 AES-GCM 加密保存在 `sandbox_workspaces`。未配置沙箱或未绑定工作区不会阻止后端或看板启动。
- **按需开机解锁工具与有序执行（2026-12-03）**：沙箱内部运行固定版本的 AIO MCP 服务（`sandbox_execute_bash`、`sandbox_execute_code`、`sandbox_file_operations`、`sandbox_str_replace_editor`、`sandbox_load_skill`、`browser_*` 等，定义见 `sandbox_tools.json`；2026-12-03 移除可用 `bash` 替代的 `sandbox_get_packages` 及仅返版本号与路径的 `sandbox_get_context`）。Main 顶层常驻轻量工具 `launch_sandbox`（`OutsideTransaction: true`、`Ordered: true`），调用时先校验桌面接管锁并经 `sandbox:ensure:<user_id>` 锁唤醒/复用实例、拉起 `start.sh` 并归还空闲超时，仅在成功就绪后一次性返回 `/mnt/workspace` 状态与全部 11 个沙箱/浏览器工具的完整 Schema 和操作守则（未开通工作区、用户接管中或启动失败时直接报错不灌 Schema；热压缩后可幂等重调恢复 Schema），随后模型经 `call_tool` 调用；`tool_search` 不再暴露电脑工具，收到电脑关键词时直接引导调用 `launch_sandbox`。所有电脑工具在 `tools.Tool` 上标记 `Ordered: true`，同一轮模型回复中的多个电脑调用在同一协程内严格按模型列出的顺序串行执行，避免并发争抢桌面或终端状态；MCP 返回的截图自动存入该用户的私有 OSS，消息表只留 `oss://` 引用。2026-11-16 新增 `sandbox_read_image`（仅用于模型视觉自检 `/mnt/workspace` 中 `<= 20 MiB` 的 PNG/JPEG/GIF/WebP 图片并写入 OSS，不发送到聊天；2026-12-02 起由 4 MiB 提升），同时在 `infra/sandbox/build.sh` 中预装 `poppler-utils`、`python3-pil`、补充中英文字体、`playwright-core`（复用系统 Chrome）与 `echarts`，并在 `/opt/aether/skills/slides/` 内置基于 Chromium 导出矢量 PDF 的幻灯片规范、DOM 越界检测脚本与缩略图拼图脚本。

## 实时桌面与接管控制（noVNC / RFB）

- **按需展示入口**：聊天认证会话接口下发 `desktop_available`（2026-11-11），仅当实例已配置 `SANDBOX_*` 且当前用户在 `sandbox_workspaces` 中已有绑定记录时，聊天右上角才显示电脑入口按钮；未开通实例或普通未绑定账号不渲染无效按钮。
- **默认只读不唤醒，按需手动开机（2026-12-02 确认）**：
  - 点击入口建立 `GET /api/sandbox/desktop` WebSocket，首帧发送 `{type: "hello", token, mode: "view" | "control"}` 完成认证与模式声明（避免令牌进 URL）。
  - 默认 `view` 只读模式下，后端 `sandbox.Store.Desktop` 仅调用 `GetSandboxInfo` 查询状态并直连 `18092` VNC 端口，绝不唤醒或延长实例计时；前端 noVNC 开启 `viewOnly`，后端 `desktop_rfb.go` 只放行画面协商与刷新并丢弃剪贴板、拒绝一切键鼠输入。
  - 当电脑未运行、已释放或休眠时，弹窗提供「启动电脑」按钮，显式调用独立的 `POST /api/sandbox/desktop/start` 接口拉起或重建实例（`sandbox.Store.ensure` 经 Redis 互斥锁 `sandbox:ensure:<user_id>` 跨容器串行化，避免与 Agent 工具并发创建双实例），绝不由只读重连循环自动触发。
- **显式接管控制与独占互斥（2026-12-02 确认）**：
  - 点击「接管控制」切换至 `mode: "control"` 重新握手：`infra/sandbox/start.sh` 移除 `x11vnc -viewonly`（仍仅监听回环并受 FC 私有流量令牌保护，需重建更新 `SANDBOX_TEMPLATE` 生效），后端 `desktop_rfb.go` 按白名单放行 `KeyEvent`、`PointerEvent`（含扩展鼠标 7 字节帧）、`QEMUExtendedKeyEvent` 与 64 KiB 上限的 `ClientCutText`；前端关闭 `viewOnly`、聚焦画布并禁用 `Esc` 误关弹窗。
  - 控制连接生命周期严格绑定一把 Redis 接管锁 `sandbox:desktop:control:<user_id>`（随机令牌、30s TTL、后台 5 秒巡检以 Lua 脚本原子续期，连接断开时 `defer` 原子释放；同用户新控制窗口直接抢占，旧窗口巡检发现令牌失效后以 `4003` 断流并退回只读；任何意外断线或切到后台均自动退回只读而不静默重抢）。
  - 控制期间巡检按 `min(max(SANDBOX_TIMEOUT/2, 30s), 2m)` 调用 `SetSandboxTimeout` 自动保活，退出控制或关窗后恢复空闲自动销毁。
  - 接管锁生效期间，Agent 所有沙箱工具入口（`Call`、`ImportFile`、`SendFile`、`ReadImage`）先于实例唤醒检查该锁，命中时直接返回明确提示让 Agent 暂停电脑操作并等待用户释放控制，避免双方在桌面争抢键鼠；系统提示词同步引导模型在需要登录或验证码时提示用户接管电脑完成操作。

## 聊天 ↔ `/mnt/workspace` 双向文件流转（2026-11-11）

采用**「私有 OSS 持久存储 + 对称按需工具传输（入站 `sandbox_import_file` + 出站 `sandbox_send_file` 独立气泡）」**双层结构，单文件与单条消息附件合计上限均为 **50 MiB**（远低于 Cloudflare 100 MB 请求上限，全程 `io.Reader` 流式传输，不占宿主机内存，也不要求修改已有 OSS Bucket 的私有权限或新增 `DeleteObject` 授权）。2026-11-11 稍早曾原型实现按 `sandbox_workspaces.synced_through_sequence`（`00051`）把全部聊天图片与文件自动补写进 `/mnt/workspace/uploads/`，同日确认改为显式 `sandbox_import_file` 并由 `00054` 移除同步游标列——理由是绝大多数聊天截图仅用于视觉理解、无关沙箱调用（如只用浏览器查网页）不应搬运历史附件、跨消息同名附件自动平铺会互相覆盖，且把 `oss://` 固定引用留在消息文本与 `search_text` 中后，即使对话压缩或工作区文件误删也可随时重新按需拉回原件：

1. **用户发文件给 aether（浏览器 Presigned PUT 直传私有 OSS，需要时 `sandbox_import_file` 同轮按序导入）**
   - 已绑定工作区的账号在聊天输入框可选择、粘贴或拖放任意格式文件：2026-11-28 起图片与工作区文件统一先向 `POST /api/uploads/presign` 申请 10 分钟一次性预签名 PUT 链接再由浏览器直传私有 OSS。2026-12-02 起单图上限由 4 MiB 提升至 20 MiB 并移除独立的 8 MiB 图片合计上限：`<= 20 MiB` 的 PNG/JPEG/GIF/WebP（单条最多 8 张）存入 `aether-chat/<user_id>/<UUID>.<扩展名>` 并在发送消息时经 Range 请求核对前 512 字节魔数与总大小；其余任意格式文件及超过 20 MiB 的大图（单条最多 10 个，全部图片与文件合计 `<= 50 MiB`）存入 `aether-chat/<user_id>/files/<UUID>`，聊天流与历史记录中立即展示可点击下载的文件卡片。
   - 下载链接在读取历史或实时推送时由后端通过 OSS `Presign` 本地签发（有效期 24 小时），附带 RFC 5987 `response-content-disposition` 响应参数，浏览器保存时自动还原原始中英文文件名。
   - 发给模型的用户消息不塞入文件字节，也不在上传或开电脑时强行唤醒沙箱写盘，只附带一行结构化说明，指明文件名、字节数、媒体类型及其不可变的 `source: oss://...` 引用（不含签名，不破坏模型前缀缓存，同时进入 `messages.search_text` 支持日后检索）。
   - 当 aether 确实需要在电脑中读取或处理某个聊天文件或图片时，显式调用 `sandbox_import_file(source="oss://...", path="/mnt/workspace/...")`：后端先在唤醒沙箱前校验当前用户对 `oss://` 对象的归属与 `/mnt/workspace` 内的目标路径，自动递归建好父目录后将 OSS 对象字节直接流式写入工作区。由于 `sandbox_import_file` 与其他电脑命令共享 `Ordered: true` 单协程串行队列，aether 可在同一轮回复内同时发出导入与脚本处理调用，无需多耗一轮模型推理，且多版同名附件可由模型指定不同目标路径共存。

2. **aether 从电脑发文件给用户（`sandbox_send_file` 独立气泡）**
   - aether 在 `/mnt/workspace` 中生成最终交付物（报告、表格、压缩包、代码或图表）后，显式调用 `sandbox_send_file(path="/mnt/workspace/...")`；中间草稿与临时文件留在工作区不打扰用户。
   - 后端校验路径位于 `/mnt/workspace` 内且为非空普通文件（`<= 50 MiB`）：对 `<= 20 MiB` 的文件先嗅探前 512 字节魔数，若确认是受支持的 PNG/JPEG/GIF/WebP，则读入完整字节存入图片路径并在聊天中生成可放大预览的独立图片气泡；否则通过 `io.MultiReader` 保持流式存入 `files/` 路径并在聊天中生成带文件名、体积和下载按钮的独立文件气泡（避免大体积非图文件整块读入内存）。
   - 该独立气泡直接复用 `sandbox_send_file` 自身的 `role = 'tool'` 回执记录（标为 `sender = 'main'`、`visible = true`，并在 JSON 中附带展示用的 `parts`）：请求组装时自动剥离 `parts`，模型上下文仍只看到标准文本回执，不破坏 `main_work` 尾部判断，且进程重启恢复时天然幂等、不会重复发送。
