-- ntfy 工具库示例。
-- 挂载方式：
--   [[topic]]
--   name   = "demo"
--   script = "scripts/example_helpers.lua"
--
-- 注意：ntfy.match / ntfy.gsub 使用 Go 正则表达式（RE2），
-- 不是 Lua 的 string 模式；ntfy.format_time 的第二个参数是 Go 时间布局，
-- 例如 "2006-01-02 15:04:05" 表示 年-月-日 时:分:秒。

function on_message(m)
  ntfy.log("debug", "收到消息 id=" .. m.id)

  -- 1) JSON：decode 失败返回 nil；encode 接受 table / 字符串 / 数字
  local data = ntfy.json.decode(m.message)
  local body = m.message
  if type(data) == "table" then
    body = ntfy.json.encode(data) -- table 重新序列化
  end

  -- 2) 正则：判断与替换（RE2 语法：\d 表示数字，替换串用 ${1} 引用分组）
  local digits = ntfy.gsub(m.message, "[^0-9]", "") -- 只保留数字
  local looks_like_code = ntfy.match(digits, "^\\d{6}$")

  -- 3) 时间：m.time 是 unix 秒；now() 返回当前 unix 秒
  local stamp = ntfy.format_time(m.time, "2006-01-02 15:04")
  local age   = ntfy.now() - m.time

  -- 4) 脱敏：把手机号中间部分替换掉
  local masked = ntfy.gsub(body, "(1[3-9])[0-9]{9}", "${1}XXXXXXXXX")

  return {
    title = looks_like_code and ("验证码 " .. digits) or "工具库示例",
    body  = masked .. "\n" .. stamp .. "（" .. age .. " 秒前）",
  }
end
