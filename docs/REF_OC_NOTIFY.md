# OpenCode 通知转发（下游使用说明）

> 本文说明 `oc_notify_forward` 的输入、输出和消费方式：它把三个 `raw-oc-*` topic 上的 OpenCode milestone 通知解析为固定 JSON，转发到 `action-oc-notify`。下游只需订阅目标 topic 并解析消息正文。最后修改：2026-12-03。

## 一句话作用

OpenCode 的 `ntfy-opencode` 插件只发送「milestone + 会话标题 + 项目名」三样元数据。`oc_notify_forward` 把这些信息整理成稳定的 JSON，统一转发到 `action-oc-notify`，让下游不用关心来源机器和原始标题格式。

```text
raw-oc-work-laptop ─┐
raw-oc-server      ─┼─> oc_notify_forward ─> action-oc-notify
raw-oc-desktop     ─┘
```

## 消息格式

目标 topic 里每条 ntfy 消息的正文是一个 JSON 字符串。转发消息本身**不设置 title，priority 固定为 3**，需要原始优先级时读 JSON 里的 `priority`。

```json
{
  "milestone": "permission",
  "session": "修复登录流程",
  "project": "example-project",
  "machine_name": "Work Laptop",
  "source_topic": "raw-oc-work-laptop",
  "title": "Permission · 修复登录流程",
  "priority": 4,
  "time": 1796265895,
  "msg_id": "n6sbvnClsqOK"
}
```

| 字段           | 类型    | 说明                                                     |
| -------------- | ------- | -------------------------------------------------------- |
| `milestone`    | string  | `idle` / `permission` / `question` / `fault` / `unknown` |
| `session`      | string  | OpenCode 会话标题；取不到时为空串                        |
| `project`      | string  | 项目目录 basename                                        |
| `machine_name` | string  | 来源机器的可读名称；未配置时回退为 `source_topic`        |
| `source_topic` | string  | 原始 `raw-oc-*` topic                                    |
| `title`        | string  | 原始通知标题，格式 `<Milestone> · <session>`             |
| `priority`     | integer | 原始优先级，Idle 为 3，其余为 4                          |
| `time`         | integer | 来源消息的 epoch 秒                                      |
| `msg_id`       | string  | 来源 ntfy 消息 id，可用于幂等/排查                       |

## milestone 含义

| 值           | 含义                                                  |
| ------------ | ----------------------------------------------------- |
| `idle`       | 根会话回到提示符，等待下一次输入；**不代表任务成功**  |
| `permission` | 会话卡在工具审批，等待人工允许/拒绝                   |
| `question`   | 会话卡在提问，等待人工回答                            |
| `fault`      | 根会话的 turn 异常结束且未恢复                        |
| `unknown`    | 标题格式不符合预期；消息仍会转发，需要看 `title` 排查 |

## 如何消费

订阅 `action-oc-notify`，把 ntfy 消息的 `message` 字段再解析一次 JSON 即可。下游应使用自己的只读 token，不要复用 dispatcher 的写 token。

### Python 长连接示例

```python
import json
import os

import httpx

BASE_URL = "https://<base-url>"
TOKEN = os.environ["NTFY_TOKEN"]  # 下游自己的只读 token

with httpx.stream(
    "GET",
    f"{BASE_URL}/action-oc-notify/json",
    headers={"Authorization": f"Bearer {TOKEN}"},
    timeout=None,
) as response:
    response.raise_for_status()
    for line in response.iter_lines():
        if not line:
            continue
        event = json.loads(line)
        if event.get("event") != "message":
            continue
        note = json.loads(event["message"])
        if note["milestone"] in {"permission", "question", "fault"}:
            print(note["machine_name"], note["project"], note["session"])
```

### 一次性拉取示例

```bash
curl -fsS -H "Authorization: Bearer $TOKEN" \
  "<base-url>/action-oc-notify/json?poll=1&since=1h" \
  | jq -c 'select(.event == "message") | .message | fromjson'
```

## 过滤建议

- **需要人处理**：`permission`、`question`、`fault`。
- **只看状态**：`idle`；数量最多，不需要时可以直接忽略。
- **按机器分流**：`machine_name` 或 `source_topic`。
- **按项目分流**：`project`。
- **幂等**：同一条通知重试时 `msg_id` 不变，用它去重。
- **向前兼容**：忽略不认识的字段；以后新增机器时 `source_topic` / `machine_name` 会出现新值。

## 投递语义

- 引擎是 **at-most-once**：崩溃、队列满、重试耗尽都可能永久丢消息。
- 每个 handler 队列 200，满了丢新消息并记 WARNING。
- `oc_notify_forward` 对 `PublishError` 最多重试 3 次；响应丢失时可能重复投递，下游用 `msg_id` 做幂等。
- 进程重启后可能按去重时间窗补收最近一段时间的通知；来源 topic 的 ntfy 缓存为 24 小时。
- 标题无法解析时标 `milestone="unknown"` 并记 WARNING，不会丢弃。

## 隐私

转发内容只包含 milestone、会话标题、项目 basename 和机器名；不包含 prompt 正文、工具输出、完整路径或错误详情。topic 名在 ntfy 里约等于密码，导出日志或转发 JSON 时注意不要外泄。