-- 多态通知示例：按状态选择提示音和图标。
-- 挂载方式（config.toml）：
--   [[topic]]
--   name   = "opencode"
--   script = "scripts/example_alerts.lua"
--
--   状态键到声音的映射写在 topic 子表里：
--   [topic.alert_sounds]
--   done    = "assets/opencode-done.wav"
--   error   = "mail"
--   waiting = "off"
--
-- 资源路径（alert_sound / icon）可以是绝对路径，也可以相对脚本目录。
-- 例如把 opencode.png / opencode-done.wav 放在 scripts/assets/ 下。
-- 文件不存在或不是 .wav 时，主程序会告警并回退到 topic/global 的 alert_sound。

function on_message(m)
  -- 这里用最简单的关键字判断；真实脚本可以解析 m.raw 里的 JSON。
  local state = "done"
  if m.title:find("失败") or m.message:find("error") then
    state = "error"
  elseif m.message:find("等待") or m.message:find("waiting") then
    state = "waiting"
  end

  local title = m.title
  if title == "" then
    title = "[" .. m.topic .. "]"
  end

  return {
    title       = title,
    body        = m.message,

    -- 只返回状态键，具体播放哪个声音由 TOML 决定
    alert_sound = state,

    -- 图标：相对脚本目录；icon_crop = "none" 关闭圆形裁切
    icon        = "assets/opencode.png",
    icon_crop   = "none",
  }
end
