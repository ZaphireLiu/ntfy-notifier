-- 动作示例：on_click（点击通知正文）和 buttons（通知上的按钮）。
-- 挂载方式：
--   [[topic]]
--   name   = "demo"
--   script = "scripts/example_actions.lua"
--
-- 每个动作是下列形式之一：
--   { copy = "文本", sensitive = true }   -- 复制到剪贴板
--   { open = "https://..." }              -- 用浏览器打开
--   { type = "http", http = { ... } }     -- 发 HTTP 请求（需 allow_http）
--   { type = "run",  run  = { ... } }     -- 运行命令（需 allow_run）
--
-- http / run 默认在 config.toml 的 [actions] 中受限：
--   allow_http = true, http_allow_hosts = ["127.0.0.1"], allow_run = false
-- 未开启时动作会被拒绝，按钮仍然显示，但点击不会生效。

function on_message(m)
  -- 有链接就打开，否则复制消息 id
  local click = { copy = m.id }
  if m.click ~= "" then
    click = { open = m.click }
  end

  return {
    title    = "动作示例",
    body     = m.message,
    on_click = click,

    buttons = {
      -- 复制正文（sensitive = true 时内容不写日志）
      { label = "复制", copy = m.message, sensitive = true },

      -- 打开固定链接
      { label = "打开 ntfy", open = "https://ntfy.sh" },

      -- 显式 type 形式；http 子表还支持 method/headers/body/timeout（秒）
      {
        label = "上报",
        type  = "http",
        http  = {
          url     = "http://127.0.0.1:8080/hook",
          method  = "POST",
          headers = { ["Content-Type"] = "application/json" },
          body    = m.raw,
          timeout = 5,
        },
      },

      -- run 动作：cmd 是程序，args 是参数数组
      {
        label = "运行",
        type  = "run",
        run   = { cmd = "cmd.exe", args = { "/c", "echo", "hello" } },
      },
    },
  }
end
