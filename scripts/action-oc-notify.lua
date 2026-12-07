-- scripts/action-oc-notify.lua
-- 消费 oc_notify_forward 转发到 action-oc-notify 的 OpenCode milestone JSON。
-- 输入示例：
-- {"milestone":"permission","session":"修复登录流程","project":"example-project",
--  "machine_name":"Work Laptop","source_topic":"raw-oc-work-laptop",
--  "title":"Permission · 修复登录流程","priority":4,"time":1796265895,"msg_id":"n6sbvnClsqOK"}

local MILESTONE = {
  idle       = "本轮结束",
  permission = "等待审批",
  question   = "等待回答",
  fault      = "异常结束",
}

local function present(s)
  return s ~= nil and s ~= ""
end

function on_message(m)
  local ok, note = pcall(ntfy.json.decode, m.message)
  if not ok or type(note) ~= "table" or not present(note.milestone) then
    ntfy.log("warn", "opencode 通知解析失败: " .. m.id)
    return { title = "OpenCode", body = m.message, priority = m.priority }
  end

  local label = MILESTONE[note.milestone]
  if label == nil then
    label = "未知通知"
    ntfy.log("warn", "opencode 未知 milestone: " .. tostring(note.milestone)
      .. " title=" .. tostring(note.title))
  end

  local machine = note.machine_name
  if not present(machine) then
    machine = note.source_topic
  end
  local title = label
  if present(machine) then
    title = title .. " @ " .. machine
  end

  local lines = {}
  local ts = tonumber(note.time) or m.time
  local stamp = ""
  if ts and ts > 0 then
    stamp = ntfy.format_time(ts, "01-02 15:04")
  end
  if present(note.session) then table.insert(lines, note.session) end
  local project_line = note.project
  if present(project_line) and present(stamp) then
    project_line = project_line .. " " .. stamp
  end
  if present(project_line) then table.insert(lines, project_line) end
  if #lines == 0 then
    if present(note.title) then
      lines[1] = note.title
    else
      lines[1] = m.message
    end
  end
  -- unknown 时附上原始标题，方便排查上游格式
  if note.milestone == "unknown" and present(note.title) then
    table.insert(lines, note.title)
  end

  local priority = tonumber(note.priority) or m.priority
  if priority <= 0 then priority = m.priority end

  return {
    title    = title,
    body     = table.concat(lines, "\n"),
    priority = priority, -- 3 → 默认提示音，4 → mail
  }
end
