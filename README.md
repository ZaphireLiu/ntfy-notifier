# ntfy-notifier

订阅自建 ntfy 的多个 topic，按需用 Lua 处理后，以 Windows Toast 提醒。

## 状态

M0 / M0.5 已在 Windows 真机验证（Toast、scheme、剪贴板、清理），M1 / M2 主体完成：

- ntfy JSON 流订阅、token/basic 认证、重连、`since` 续传、去重
- 多 topic 403 自动降级：某个 topic 无权限时拆成按 topic 独立连接，不影响其他 topic
- `config.toml` 与 Lua 脚本热重载
- 每 topic 一个 Lua VM、沙箱、200ms 超时、热重载
- 默认映射与脚本自定义映射
- Windows Toast（本地 fork 的 `winrt-toast`，纯 Go COM）
- Toast `Tag`/`Group`：默认 `group=topic`、`tag=消息 id`，重复消息替换；`message_delete` / `message_clear` 定向删除
- 点击动作：自定义 URI scheme + pending 文件 + 短命实例（copy/open/http/run）
- 托盘、暂停、开机自启、日志轮转

## 开发

```bash
go test ./...
go build ./cmd/ntfy-notifier

# 交叉编译 Windows 版本
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 \
  go build -trimpath -ldflags "-s -w -H=windowsgui" \
  -o dist/ntfy-notifier.exe ./cmd/ntfy-notifier
```

WSL 里可以直接运行 `/mnt/c/.../ntfy-notifier.exe` 验证 Windows Toast。

## 使用

1. 复制 `config.example.toml` 为 `config.toml`，填入自建 ntfy 地址和 token，并把 `app.app_id` 改成自己的唯一 ID（例如 `com.yourname.ntfynotifier`）。
2. 按需修改 `scripts/<topic>.lua`，文件名必须与 topic 一致。
3. 运行 exe，托盘会出现图标；首次启动会注册 `ntfy-notifier://` 协议。
4. 验证通知：`ntfy-notifier.exe --test-toast`。
5. 调试脚本：准备一个 JSON 消息文件，运行 `ntfy-notifier.exe --test-message msg.json`。
6. 卸载注册项：`ntfy-notifier.exe --unregister`。

## CLI

| 参数 | 说明 |
| --- | --- |
| `--config <path>` | 配置文件路径，默认 exe 同目录 `config.toml` |
| `--console` | 同时输出日志到 stderr |
| `--debug` | 调试日志 |
| `--test-toast` | 发一条测试 Toast 后退出 |
| `--test-message <file>` | 读取 JSON 消息文件，喂进完整管线后退出 |
| `--unregister` | 删除 URI scheme、AUMID 和开机自启项 |
| `--version` | 版本号 |

`--test-message` 只接受文件路径，不接受内联 JSON。测试命令不会写入 `state.json`，可以与托盘实例同时运行。

## 配置要点

- `config.toml` 与脚本均支持热重载；配置解析失败时保留当前实例，新配置启动失败会记录日志并可在托盘重试。
- 首次启动不回放历史；之后按 `lastSeen` 续传。
- 断线补发只通知 `max_message_age`（默认 `5m`）以内的消息；更早的只推进游标、不弹 Toast。设为 `0` 关闭该过滤。
- 重启后不会重复上一条通知：最后一条消息的 id 记在 `state.json`，启动时预热去重表。
- Toast 默认 `group=topic`、`tag=消息 id`；脚本可返回 `tag` / `group` 覆盖。相同 tag/group 的通知会替换旧通知。
- ntfy 的 `message_delete` / `message_clear` 会从 Windows 通知中心删除对应通知；脚本自定义 `tag`/`group` 时，删除仍按默认键匹配，需要脚本保持默认键。
- tag/group 超过 16 字符时会取 SHA-256 前缀，兼容旧版 Windows 10 的长度限制。
- `max_per_min` 在 `[[topic]]` 下可覆盖全局；设为 `0` 表示不限流（验证码 topic 建议如此）。
- `max_message_age` 同样可在 `[[topic]]` 下覆盖；`0s` 表示该 topic 的断线补发不按年龄过滤。验证码这类时效性强的 topic 建议设短一些（如 `1m`），更早的补发已经没用了。
- `duration` 控制 Toast 横幅停留时长，Windows 只有 `short`（约 7 秒）/ `long`（约 25 秒）两档。不配置时按优先级决定：`priority >= 5` 用 `long`，其余 `short`；`[[topic]]` 下可覆盖，脚本返回的 `duration` 优先级最高。`short` 的具体秒数还会受 Windows「轻松使用 → 显示通知的时长」影响。
- `alert_sound` 默认关闭，此时声音完全由 Windows Toast 决定，系统专注助手/勿扰会静音。配置后改为程序独立播放（`PlaySound`），**能穿透系统免打扰，但仍遵循 `quiet_hours`**；横幅行为不变。
- `alert_sound` 可填 `default` / `mail` / `reminder` / `sms` / `alarm` / `alarm1`–`alarm10`，或 `.wav` 路径（相对路径按配置文件目录解析）；`[[topic]]` 下可覆盖全局，`off` 表示该 topic 关闭。配置后对应通知的 Toast 自身声音会被静音，避免免打扰关闭时响两遍。
- 脚本可按消息返回 `alert_sound`：内置声音名、`.wav` 路径（相对路径按脚本目录 → `scripts.dir` → 配置目录解析），或 `[topic.alert_sounds]` 中定义的状态键；显式返回 `off` 会关闭程序播放并保留 Toast 原生声音。脚本返回 `sound = "silent"` 时优先级最高，Toast 与程序声音一起关闭。
- `[topic.alert_sounds]` 用于把脚本状态映射到声音，适合“成功/失败/等待”这类多态通知：
  ```toml
  [[topic]]
  name   = "opencode"
  script = "opencode.lua"

  [topic.alert_sounds]
  done    = "assets/opencode-done.wav"
  error   = "mail"
  waiting = "off"
  ```
  键大小写不敏感，不能与内置声音名或 `off` 冲突；值在启动时校验，缺失或非法时回退到 topic/global 的 `alert_sound`。
- 脚本 `icon` 支持绝对或相对路径（解析顺序同上），显示在通知正文左侧；`icon_crop = "none"` 可关闭 Windows 对 `appLogoOverride` 的默认圆形裁切，显示完整方形图。`icon_crop` 只作用于脚本成功提供的图标，回退全局图标时仍按默认圆形。
- `alert_sound` 只支持 WAV，且系统静音或音量为 0 时仍然没有声音。
- `server.watchdog` 控制心跳超时（默认 `90s`，即 ntfy 两个 keepalive 周期）；本机网络变化或系统从睡眠恢复时几秒内就会重连，不必等满 90s。
- 脚本返回 `nil` 表示吞掉通知；返回 table 即通知描述，字段见 `docs/PLAN_Init.md` §8.4。
- 点击动作的 payload 落在 `%LOCALAPPDATA%\ntfy-notifier\pending`，TTL 默认 10 分钟。
- `run` 动作默认关闭，需要显式 `allow_run = true`。

## 目录

- `%APPDATA%\ntfy-notifier\state.json`：lastSeen 与脚本 KV
- `%APPDATA%\ntfy-notifier\logs\app.log`：日志
- `%LOCALAPPDATA%\ntfy-notifier\pending\`：点击动作载荷
