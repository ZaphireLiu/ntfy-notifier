-- 最小骨架：每个 topic 脚本只需要实现 on_message(m)。
-- 挂载方式（config.toml）：
--   [[topic]]
--   name   = "demo"
--   script = "scripts/example_basic.lua"
--
-- on_message 的返回值决定通知如何显示：
--   table        -> 使用其中的字段（见下）
--   string       -> 只设置正文
--   nil / false  -> 丢弃这条消息，不弹通知
--
-- 消息对象 m 的常用字段：
--   m.id m.time m.topic m.title m.message m.priority
--   m.click m.icon m.sender m.raw
--   m.tags        -- 数组，例如 { "warning", "skull" }
--   m.actions     -- 数组，ntfy 消息自带的 action 按钮
--   m.attachment  -- 有附件时存在：{ name, url, type, size, expires }

function on_message(m)
  -- 空消息直接丢弃：返回 nil 表示「不显示」
  if m.message == "" then
    return nil
  end

  local title = m.title
  if title == "" then
    title = "来自 " .. m.topic
  end

  -- 返回 table 时只设置需要的字段；
  -- priority 留空则沿用消息自带的 m.priority
  return {
    title    = title,
    body     = m.message,
    priority = m.priority,
    tag      = m.tags[1], -- 第一个 tag 作为通知的 tag
  }
end
