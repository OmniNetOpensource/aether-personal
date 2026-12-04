# aether 本机消息采集器（macOS）

独立于 `backend/` 的本机只读采集端：通过读取 macOS 通知中心数据库（`~/Library/Group Containers/group.com.apple.usernoted/db2/db`），将配置范围内的新通知按批次幂等上报到 `aether-personal` 的 `POST /api/collector/events`。后端每天 **10:00、13:00、16:00、19:00、22:00（Asia/Shanghai）** 将未处理事件打包为一次不可见系统触发消息唤醒 Main。

## 快速接入

1. **在 aether 网页端生成采集令牌**
   - 登录 aether，点击右上角「账号」→「消息采集」→ 输入名称（如 `MacBook 通知中心`）生成令牌，复制**上报地址**与**令牌明文**。
2. **创建本机配置**
   ```sh
   cd collector
   cp config.example.json config.json
   ```
   把 `endpoint` 和 `token` 填入 `config.json`（修改 `config.json` 后运行中的采集器会自动热加载，无需重启）。
3. **打包 `.app` 并授予完全磁盘访问权限**
   ```sh
   chmod +x scripts/build-app.sh
   ./scripts/build-app.sh build
   ./scripts/build-app.sh reveal
   ```
   打开「系统设置 → 隐私与安全性 → 完全磁盘访问权限」，将 Finder 中选中的 `AetherCollector.app` 拖入并开启。
   > 提示：若以后重新编译二进制，使用 ad-hoc 签名（默认 `-`）可能需要在「完全磁盘访问权限」里删除再重新拖入一次；如果在钥匙串中创建了本地代码签名证书，可用 `CODESIGN_IDENTITY="你的证书名" ./scripts/build-app.sh build` 保持权限跨版本有效。
4. **启动或安装开机自启**
   ```sh
   ./scripts/build-app.sh start            # 手动后台启动
   ./scripts/build-app.sh logs             # 查看运行日志
   ./scripts/build-app.sh install-launchd  # 安装开机自启（推荐）
   ```

## 通用上报协议（接入其他来源）

任意脚本或外部服务都可以用同一枚采集令牌直接调用 `POST /api/collector/events`：

```json
{
  "events": [
    {
      "source": "macos_notification",
      "app": "com.tencent.xinwechat",
      "channel": "2023级就业交流群",
      "sender": "",
      "body": "张三: 明天下午两点开会",
      "metadata": { "rec_id": 5821 },
      "external_id": "macbook:5821",
      "occurred_at": "2026-12-03T02:00:00Z"
    }
  ]
}
```

相同 `(user_id, source, external_id)` 重复上报会自动幂等去重，单批最多 100 条。
