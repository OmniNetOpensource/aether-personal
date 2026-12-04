# 07 Linux 沙盒工作环境与双向文件流转

2026-10-29 曾决定暂不考虑沙盒并删除早期原型（`00014`）。随后为满足维护者日常代码执行、数据处理与浏览器操作需求，重新接入基于 **阿里云函数计算 Agent Sandbox（FC E2B 协议）+ AgenticFS（NAS Access Point）** 的持久化个人 Linux 电脑，并在 2026-11-11 打通聊天与 `/mnt/workspace` 的双向文件流转。

## 架构与持久边界

- **计算实例可丢弃，工作区持久保留，全员自动按需开通（2026-12-04）**：每位用户在 `sandbox_workspaces` 表（`00049`）中绑定独立的 AgenticFS Access Point（`server_addr`）与最小权限 RAM 角色（`role_arn`，策略锁死 `nas:AccessPointArn`）。FC 计算实例将 Access Point 以 UID/GID `1000` 挂载到 `/mnt/workspace`。2026-12-01 将实例空闲超时策略从 `pause`（深休眠）改为 `kill`（直接销毁，关闭公网流量与自动唤醒）：实测 FC 深休眠期间无磁盘免费额度、持续产生按秒计费的磁盘留存费（占月度沙箱费用近九成），而个人文件、HOME 目录与浏览器 Profile 已全部持久化在 AgenticFS 中；实例超时释放后，下次调用工具收到控制面 404 时自动新建实例并重新挂回同一 `/mnt/workspace`。2026-12-04 新增服务端零依赖阿里云 OpenAPI V3（`ACS3-HMAC-SHA256`）自动开通器（`provision.go`）：部署配置齐备 `SANDBOX_ALIYUN_*` 与 `SANDBOX_NAS_*` 后，注册用户立即拥有电脑入口与文件上传能力（`Available` 返回 `true`，未建实例前 `Desktop` 返回 `unallocated`），首次点击「启动电脑」或调 `launch_sandbox` 时在 `sandbox:ensure:<user_id>` 锁内按确定性命名幂等完成 `CreateAgenticSpace`（默认 10 GiB / 50,000 文件配额）→ `CreateAccessPoint`（`EnabledRam=true` 并轮询至 `Active`）→ 专属最小权限 RAM Role & Policy 绑定 → 写库并建机（含 RAM 传播短退避重试）；全留空时退化为仅已绑定用户可用。
- **凭证与配置分层**：VPC、交换机、安全组（需开启组内隔离 / 企业安全组）、模板、空闲超时（`SANDBOX_*`）与自动开通受限 RAM 子账号（`SANDBOX_ALIYUN_*`、`SANDBOX_NAS_*`）统一来自部署基础设施环境变量；FC API Key 由 `ALIYUN_FC_API_KEY` 注入；每个运行实例的 AIO 令牌与流量访问令牌（`00050`）用部署主密钥 AES-GCM 加密保存在 `sandbox_workspaces`（AAD 绑定 `user_id`）。未配置沙箱不会阻止后端启动。
- **极简正交工具面、按需开机解锁与默认并发（2026-12-03）**：对照前沿 Agent 实践，2026-12-03 将沙箱工具从 13 个精简合并为 **5 个零重叠原语**：`sandbox_execute_bash`（命令、脚本与 `rg/find/ls` 检索）、`sandbox_edit_file`（精确局部文件编辑，底层透传 `aiod` 的 `sandbox_str_replace_editor`）、`computer_use`（后端统一封装的跨模型通用 X11 桌面截图与键鼠控制，显式声明全部动作字段并在发往 `aiod` 前校验，替代原 3 个 `browser_*` 工具，桌面 `1024x768` 与 Chrome CDP `http://127.0.0.1:9222` 写进守则）、`sandbox_import_file`、`sandbox_send_file`；移除冗余的 `sandbox_get_packages`、`sandbox_get_context`、`sandbox_load_skill`、`sandbox_file_operations`、`sandbox_execute_code`，并将原 `sandbox_read_image` 合并进常驻 `read_image(source)`（对 Main 与 Subagent 无差别支持公网 `http(s)://` 与 `/mnt/workspace/...` 只读图片）。Main 顶层常驻轻量工具 `launch_sandbox`（`OutsideTransaction: true`），调用时先校验桌面接管锁并经 `sandbox:ensure:<user_id>` 锁唤醒/复用实例、拉起 `start.sh` 并归还空闲超时，仅在成功就绪后一次性返回 `/mnt/workspace` 状态与这 5 个工具的完整 Schema 和操作守则（未开通工作区、用户接管中或启动失败时直接报错不灌 Schema；热压缩后可幂等重调恢复 Schema），随后模型经 `call_tool` 调用；2026-12-04 起同步通用子代理 `subagent` 同样配备按需 `launch_sandbox` 与 `call_tool`，解锁除 `sandbox_send_file` 外的全部电脑工具（含 `sandbox_fill_credential`），产物落盘 `/mnt/workspace/...` 后交回 Main 统一验收发给用户；`tool_search` 不再暴露电脑工具，收到电脑/桌面关键词时直接引导调用 `launch_sandbox`。同日移除 `Tool.Ordered` 串行特例，全部工具默认无序并发，提示词明确有先后依赖的步骤需分轮调用或在单条 `bash` 内用 `&&` 串联；MCP 返回的截图自动存入该用户的私有 OSS，消息表只留 `oss://` 引用。2026-11-16 在 `infra/sandbox/build.sh` 中预装 `poppler-utils`、`python3-pil`、补充中英文字体、`playwright-core`（复用系统 Chrome）与 `echarts`，并在 `/opt/aether/skills/slides/` 内置基于 Chromium 导出矢量 PDF 的幻灯片规范、DOM 越界检测脚本与缩略图拼图脚本。

- **预置完整办公与文档工具链（2026-12-04）**：2026-11-16 仅在 `infra/sandbox/build.sh` 预装了幻灯片渲染依赖（`poppler-utils`、`python3-pil`、中英文字体、`playwright-core` 复用系统 Chrome、`echarts` 与 `/opt/aether/skills/slides/`）。2026-12-04 复盘真实 PDF 改字任务后发现，缺文档库不仅迫使模型手搓二进制流，而且基础镜像的 `/usr/local/bin/python3` 会遮蔽 `apt` 安装到 `/usr/bin/python3` 的包（如 `python3-pil`）。因此升级 `infra/sandbox/build.sh` 预置完整办公档工具链并加入构建期导入/命令自检：
  - **系统 CLI 与无头 LibreOffice**：通过 `--no-install-recommends` 安装 `qpdf`、`pandoc`、`jq`、`zip`、`unzip`、`p7zip-full`，以及无头 `libreoffice-core-nogui`、`libreoffice-writer-nogui`、`libreoffice-calc-nogui`、`libreoffice-impress-nogui`（剥离 GUI 桌面与 Java 重依赖，用于通用 Office 转 PDF 视觉验收与表格公式重算；幻灯片制作仍沿用 HTML/CSS + Chrome 矢量 PDF 路线）。
  - **统一默认 Python 与 `uv`**：向 `PATH` 默认命中的 `python3`（`command -v python3`）安装 `uv` 及 `pymupdf`（`fitz`）、`pikepdf`、`pypdf`、`pdfplumber`、`reportlab`、`python-docx`、`openpyxl`、`xlsxwriter`、`python-pptx`、`markitdown[pdf,docx,pptx,xlsx,xls]`、`pandas`、`numpy`、`matplotlib`、`pillow`（`desktop_stream.py` 仍保持显式使用 `/usr/bin/python3`）。
  - **按需守则同步**：`sandboxGuidelines` 与 `subagentSandboxGuidelines` 在 `launch_sandbox` 成功后同步告知预置工具链、`uv pip install` 扩展方式，以及以独立用户目录 `-env:UserInstallation=file:///tmp/lo_profile_$$` 运行无头 `soffice` 转 PDF 后经 `pdftoppm` + `read_image` 视觉验收的流程。

## 实时桌面与接管控制（30 FPS H.264 over WebSocket / WebCodecs）

- **按需展示入口**：聊天认证会话接口下发 `desktop_available`（2026-11-11），当实例已配置 `SANDBOX_*` 且开启自动开通（或当前用户在 `sandbox_workspaces` 中已有绑定记录）时，聊天右上角显示电脑入口按钮；未配置沙箱时隐藏入口。
- **30 FPS H.264 推流、防延迟累积与双令牌鉴权（2026-12-04 升级 `h264v2`）**：
  - 早期使用 `x11vnc -noxdamage + websockify + noVNC`，受 `x11vnc` 轮询扫屏、不支持 RFB `ContinuousUpdates` 与跨国 RTT 串行往返限制，帧率长期徘徊在 2–5 FPS。2026-12-04 全面替换为沙箱内 `/opt/aether/desktop_stream.py`（由 `infra/sandbox/build.sh` 生成）+ Go 按帧背压代理（`desktop_stream.go`）+ 前端原生 **WebCodecs `VideoDecoder`**（`H264DesktopPlayer.ts`），同时移除 `x11vnc`、`websockify` 与 `@novnc/novnc`；随后升级至 `aether.desktop_stream = "h264v2"`，在 `desktop_stream.py` WebSocket 握手中强制以常量时间比对校验 `Authorization: Bearer <AIO_API_KEY>`（由后端 `Desktop.Open` 与 `E2b-Traffic-Access-Token` 一并携带），与云端安全组组内隔离共同防范多租户同网段越权连接（旧实例自动提示 `needs_update`）。
  - 沙箱端在 0 观众时不启动编码器（0% CPU 开销），有观众连入时按需拉起 `ffmpeg`（`x11grab` 30 FPS、`libx264 -preset ultrafast -tune zerolatency -profile:v baseline -bf 0 -g 45 -x264-params repeat-headers=1:aud=1`、`2M/3M` VBV 限码），按 AUD 边界组帧并打包 9 字节帧头（`flags` + 微秒时间戳）推送二进制 WebSocket 帧；Go 后端代理维护有界帧缓冲（4 帧），浏览器写慢时自动丢弃增量 P 帧直到下一个 ≤1.5s 关键帧，前端解码队列超限（>3 帧）时同步重置等待新关键帧，避免跨国 TCP 队头阻塞累积延迟。
- **默认只读不唤醒，按需手动开机（2026-12-02 确认）**：
  - 点击入口建立 `GET /api/sandbox/desktop` WebSocket，首帧发送 `{type: "hello", token, mode: "view" | "control"}` 完成认证与模式声明（避免令牌进 URL）；就绪后后端返回 `{type: "ready", protocol: "h264v1", width: 1024, height: 768}`。
  - 默认 `view` 只读模式下，后端 `sandbox.Store.Desktop` 仅调用 `GetSandboxInfo` 查询状态并直连 `18092` 端口，绝不唤醒或延长实例计时；前端不绑定画布键鼠监听，后端 `desktop_stream.go` 丢弃下行剪贴板并拒绝一切上行控制消息。
  - 当电脑未运行、已释放或休眠时，弹窗提供「启动电脑」按钮，显式调用独立的 `POST /api/sandbox/desktop/start` 接口拉起或重建实例（`sandbox.Store.ensure` 经 Redis 互斥锁 `sandbox:ensure:<user_id>` 跨容器串行化，避免与 Agent 工具并发创建双实例），绝不由只读重连循环自动触发。
- **显式接管控制与独占互斥（2026-12-02 确认）**：
  - 点击「接管控制」切换至 `mode: "control"` 重新握手：后端 `desktop_stream.go` 按白名单校验并转发 `mouse_move`、`mouse_button`、`mouse_wheel`、`key`、`text`（≤4 KiB）、`clipboard`（≤64 KiB）与 `release_all`；沙箱端常驻 `ctypes` 句柄调用 `libX11`/`libXtst` 注入键鼠、`libxdo` 注入中文/Unicode 文本、并用 `xclip` 双向同步剪贴板，连接断开或窗口失焦时自动释放残留按键；前端聚焦隐藏 IME 输入框承接中文输入与粘贴并禁用 `Esc` 误关弹窗。
  - 控制连接生命周期严格绑定一把 Redis 接管锁 `sandbox:desktop:control:<user_id>`（随机令牌、30s TTL、后台 5 秒巡检以 Lua 脚本原子续期，连接断开时 `defer` 原子释放；同用户新控制窗口直接抢占，旧窗口巡检发现令牌失效后以 `4003` 断流并退回只读；任何意外断线或切到后台均自动退回只读而不静默重抢）。
  - 控制期间巡检按 `min(max(SANDBOX_TIMEOUT/2, 30s), 2m)` 调用 `SetSandboxTimeout` 自动保活，退出控制或关窗后恢复空闲自动销毁。
  - 接管锁生效期间，Agent 所有沙箱工具入口（`Call`、`ImportFile`、`SendFile`、`ReadImage`）先于实例唤醒检查该锁，命中时直接返回明确提示让 Agent 暂停电脑操作并等待用户释放控制，避免双方在桌面争抢键鼠；系统提示词同步引导模型在需要登录或验证码时提示用户接管电脑完成操作。

## 聊天 ↔ `/mnt/workspace` 双向文件流转（2026-11-11）

采用**「私有 OSS 持久存储 + 对称按需工具传输（入站 `sandbox_import_file` + 出站 `sandbox_send_file` 独立气泡）」**双层结构，单文件与单条消息附件合计上限均为 **50 MiB**（远低于 Cloudflare 100 MB 请求上限，全程 `io.Reader` 流式传输，不占宿主机内存，也不要求修改已有 OSS Bucket 的私有权限或新增 `DeleteObject` 授权）。2026-12-03 起，后端 `files.go` 的 `ImportFile`、`SendFile`、`ReadImage` 全部从以 `root` 运行的 E2B `envd` 文件接口切换至以 UID `1000`（`user`）运行在 `18091` 端口的 `aiod` `/v2/fs/*` 接口（`POST /v2/fs/mkdir`、`POST /v2/fs/upload` 经零缓冲 `io.Pipe` + `multipart.Writer` 边读边发、`GET /v2/fs/download` 流式读取并携带 `Content-Length`），与 MCP 共用双令牌鉴权——彻底根治阿里云 NAS（AgenticFS）`root_squash` 导致 `envd` 写文件 `chown` 报 `operation not permitted` 以及无法读取 `umask 077` 新建 `0600` 文件的问题，无需放宽工作区权限或重建沙箱镜像。2026-11-11 稍早曾原型实现按 `sandbox_workspaces.synced_through_sequence`（`00051`）把全部聊天图片与文件自动补写进 `/mnt/workspace/uploads/`，同日确认改为显式 `sandbox_import_file` 并由 `00054` 移除同步游标列——理由是绝大多数聊天截图仅用于视觉理解、无关沙箱调用（如只用浏览器查网页）不应搬运历史附件、跨消息同名附件自动平铺会互相覆盖，且把 `oss://` 固定引用留在消息文本与 `search_text` 中后，即使对话压缩或工作区文件误删也可随时重新按需拉回原件：

1. **用户发文件给 aether（浏览器 Presigned PUT 直传私有 OSS，需要时 `sandbox_import_file` 按需导入）**
   - 已绑定工作区的账号在聊天输入框可选择、粘贴或拖放任意格式文件：2026-11-28 起图片与工作区文件统一先向 `POST /api/uploads/presign` 申请 10 分钟一次性预签名 PUT 链接再由浏览器直传私有 OSS。2026-12-02 起单图上限由 4 MiB 提升至 20 MiB 并移除独立的 8 MiB 图片合计上限：`<= 20 MiB` 的 PNG/JPEG/GIF/WebP（单条最多 8 张）存入 `aether-chat/<user_id>/<UUID>.<扩展名>` 并在发送消息时经 Range 请求核对前 512 字节魔数与总大小；其余任意格式文件及超过 20 MiB 的大图（单条最多 10 个，全部图片与文件合计 `<= 50 MiB`）存入 `aether-chat/<user_id>/files/<UUID>`，聊天流与历史记录中立即展示可点击下载的文件卡片。
   - 下载链接在读取历史或实时推送时由后端通过 OSS `Presign` 本地签发（有效期 24 小时），附带 RFC 5987 `response-content-disposition` 响应参数，浏览器保存时自动还原原始中英文文件名。
   - 发给模型的用户消息不塞入文件字节，也不在上传或开电脑时强行唤醒沙箱写盘，只附带一行结构化说明，指明文件名、字节数、媒体类型及其不可变的 `source: oss://...` 引用（不含签名，不破坏模型前缀缓存，同时进入 `messages.search_text` 支持日后检索）。
   - 当 aether 确实需要在电脑中读取或处理某个聊天文件或图片时，显式调用 `launch_sandbox`（若尚未解锁）后再通过 `call_tool` 调用 `sandbox_import_file(source="oss://...", path="/mnt/workspace/...")`：后端先在唤醒沙箱前校验当前用户对 `oss://` 对象的归属与 `/mnt/workspace` 内的目标路径，自动递归建好父目录后将 OSS 对象字节直接流式写入工作区；多版同名附件可由模型指定不同目标路径共存。2026-12-03 起全部工具默认无序并发，导入完成后再在下一轮执行依赖该文件的命令。

2. **aether 从电脑发文件给用户（`sandbox_send_file` 独立气泡）**
   - aether 在 `/mnt/workspace` 中生成最终交付物（报告、表格、压缩包、代码或图表）后，显式调用 `sandbox_send_file(path="/mnt/workspace/...")`；中间草稿与临时文件留在工作区不打扰用户。
   - 后端校验路径位于 `/mnt/workspace` 内且为非空普通文件（`<= 50 MiB`）：对 `<= 20 MiB` 的文件先嗅探前 512 字节魔数，若确认是受支持的 PNG/JPEG/GIF/WebP，则读入完整字节存入图片路径并在聊天中生成可放大预览的独立图片气泡；否则通过 `io.MultiReader` 保持流式存入 `files/` 路径并在聊天中生成带文件名、体积和下载按钮的独立文件气泡（避免大体积非图文件整块读入内存）。
   - 该独立气泡直接复用 `sandbox_send_file` 自身的 `role = 'tool'` 回执记录（标为 `sender = 'main'`、`visible = true`，并在 JSON 中附带展示用的 `parts`）：请求组装时自动剥离 `parts`，模型上下文仍只看到标准文本回执，不破坏 `main_work` 尾部判断，且进程重启恢复时天然幂等、不会重复发送。

## 站点凭据抽屉与旁路代填（2026-12-04）

为解决在个人 Linux 沙箱电脑中登录网站时反复接管 VNC 桌面以及无法自动安全保存账号密码的问题，新增**「加密凭据库 + 输入框上方滑出抽屉 + 后端旁路代填」**机制，全程保持密码明文绝不进入 `messages`、记忆、日志或模型上下文：

- **数据与加密边界（`00082_add_user_credentials.sql`）**：
  - `user_credentials` 按 `(user_id, site, username)` 唯一存储归一化站点标识（小写主机名去 `www.`）、站点展示名、账号名及经 `SERVICE_ENCRYPTION_KEY` AES-GCM 加密的 `password_ciphertext`（AAD 绑定 `"credential:<user_id>:<id>"`，同站同账号再提交自动覆盖更新，同站多账号可共存）。
  - `credential_requests` 通过部分唯一索引保证每用户至多一条 `pending` 请求（新请求同事务将旧 `pending` 标为 `superseded`），确保刷新页面、滚动重启与多端在线时抽屉状态完全一致。
- **Agent 工具与静默复用**：
  - 延迟检索工具 `credentials`（`list` / `request` / `delete`）让 Main 在无需启动电脑时即可查询站点/账号元数据（绝无密码）或按用户要求删除旧凭据；沙箱内遇到登录页时优先 `list` 检查该站点——命中唯一已保存账号即直接调用随 `launch_sandbox` 下发的 `sandbox_fill_credential(credential_id, field, press_enter)` 静默代填，无需打扰用户；无记录、登录失败或同站多账号时调用 `credentials(request)` 唤起抽屉并结束本轮，释放租约与并发槽位。
  - `sandbox.Store.FillCredential` 校验桌面接管锁与归属后，仅在后端内存短暂解密密码并直接向 `aiod` 发送 `TYPING`（可选紧跟 `Enter`），工具回执只返回状态文案而不携带任何明文；提示词约束模型仅在确认焦点位于掩码密码框后才填写密码。
- **前端抽屉与账号管理弹层**：
  - 平时聊天输入框保持极简不露入口；首屏 `GET /api/messages` 与 WebSocket `messages` 推送在存在 `pending` 请求时同步 `pending_credential_request`，在聊天输入框正上方以一体式滑出抽屉呈现（支持顶部拉手折叠成窄索引条、一键选用同站已有账号或填写新账号密码自动加密保存、取消与多端 409 静默收起），提交/取消后后端在用户消息锁内写入不可见 `credential_event` 唤醒 Main 并广播收起各端抽屉。
  - 右上角账号菜单新增「已保存账号」弹层（`GET /api/credentials`、`PATCH /api/credentials/{id}`、`DELETE /api/credentials/{id}`），仅展示站点、账号名与更新时间，不回显密码，支持行内覆盖更新密码与删除，不提供手动新建。
