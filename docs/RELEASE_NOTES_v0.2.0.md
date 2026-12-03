## ntfy-notifier v0.2.0

新增配置热重载、多 topic 403 隔离和 Toast 定向管理。

### 新增

- **`config.toml` 热重载**：监听配置文件变化，校验通过后重建内部运行时；解析失败时保留旧实例。托盘新增「重载配置」。
- **多 topic 403 降级**：组内某个 topic 无权限导致整条流 403 时，自动拆成按 topic 独立连接，健康 topic 继续工作。
- **Toast `Tag`/`Group`**：默认 `group=topic`、`tag=消息 id`，重复消息会替换旧通知；Lua 脚本可返回 `tag` / `group` 覆盖。超过 16 字符时使用 SHA-256 前缀，兼容旧版 Windows 10。
- **定向删除**：ntfy 的 `message_delete` / `message_clear` 会调用 Windows Toast History，从通知中心删除对应通知。
- **测试命令修正**：`--test-message` 明确接受 JSON 文件路径；`--test-toast` / `--test-message` 在单实例检查之前执行，使用只读 `state.json`，可与托盘实例同时运行。

### 升级说明

- 直接替换 exe 即可，`config.toml` 和 `state.json` 向前兼容。
- 新增本地 fork 的 `winrt-toast`，用于设置 Toast `Tag`/`Group` 及调用 History API。
- 脚本自定义 `tag`/`group` 后，`message_delete` / `message_clear` 仍按默认键匹配，需要脚本保持默认键。

### 已知限制

- 点击 Toast 后主动从通知中心删除仍未实现；当前只处理服务端 `message_delete` / `message_clear`。
- 未签名 exe，首次运行会有 SmartScreen 提示。
- 当前只提供 Windows amd64 构建。
- 多 topic 403 降级和 Toast History 行为建议在目标 Windows 版本上再跑一次真机冒烟。
