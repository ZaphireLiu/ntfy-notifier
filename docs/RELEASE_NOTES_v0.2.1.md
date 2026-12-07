## ntfy-notifier v0.2.1

针对「网络抖动被放大成几分钟断联」的一组重连修复。

### 改进

- **拨号超时**：HTTP Transport 增加 8s 拨号超时（Windows 默认约 21s）。断网时单次重试从 20–25s 缩短到 8s 以内。
- **重连退避**：指数退避上限从 60s 降到 15s，网络恢复后最坏重连时间从约 80s 降到约 23s。
- **心跳超时语义**：watchdog 触发不再上报为错误（托盘不再闪「重连中」），日志改为一条 `reconnecting stream reason="stream heartbeat timeout"`；同时修掉 watchdog 被误判成 `stream read: context canceled` 的问题。
- **断线诊断**：每次连接结束记录 `stream closed`，包含 `alive` / `idle` / `delivered` / `stale` / `reason`，便于定位「活了多久、静默多久、补发/丢弃几条」。
- **网络变化与唤醒**：新增 `internal/netwatch`。本地网卡地址变化或系统从睡眠恢复时，5 秒内主动重连，不再等满 90s。
- **按 topic 的补发年龄**：`[[topic]] max_message_age` 可覆盖全局值，`0s` 表示该 topic 的断线补发不按年龄过滤（验证码 topic 建议 `0s`）。
- **过期消息可见**：`stale message dropped` 日志从 debug 提升到 info，断线丢消息不再无声无息。
- **watchdog 可配置**：新增 `[server] watchdog`，默认 `90s`（ntfy 两个 keepalive 周期）。
- **`tls_ca`**：改为在系统根证书基础上追加，不再替换系统根证书，避免配置自签 CA 后公网证书全部校验失败。

### 升级说明

- 直接替换 exe 即可，`config.toml` 向前兼容。
- 想让验证码在断线后不丢，建议给对应 topic 加 `max_message_age = "0s"`。
- 本地出口网络对跨境 TCP 的间歇性阻断无法由客户端完全规避；本次改动缩短的是「发现断线」和「恢复连接」的时间。

### 已知限制

- 断线补发仍受 ntfy 服务端缓存时长限制（默认 12h）。
- 未签名 exe，首次运行会有 SmartScreen 提示。
- 仅提供 Windows amd64 构建。
