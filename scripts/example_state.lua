-- 跨消息状态：setup(ctx) 在脚本加载时调用一次。
-- 挂载方式：
--   [[topic]]
--   name   = "demo"
--   script = "scripts/example_state.lua"
--
-- ctx.topic 是当前 topic 名。
-- ctx.kv 是一个会被持久化的 table：每次 on_message 返回后都会写回
-- state.json，重启或重新加载脚本后原样恢复。
-- 修改 kv 里的字段即可，不要把它替换成新的 table。

local kv

function setup(ctx)
  kv = ctx.kv
  kv.count = kv.count or 0
  ntfy.log("info", "脚本已加载，topic=" .. ctx.topic ..
    "，历史消息数=" .. kv.count)
end

function on_message(m)
  -- 去重：同一条消息只处理一次（断线重连补发时很有用）
  if kv.last_id == m.id then
    return nil
  end
  kv.last_id = m.id
  kv.count = kv.count + 1

  return {
    title = "第 " .. kv.count .. " 条",
    body  = m.message,
  }
end
