-- Raw facts about panes, over one connection. args: never_type, the states
-- whose screen is needed; pane, one full pane id (absent: every pane with a record).
local a, T = rex.args, "com.superlogical.terminal"
local never = {}
for _, s in ipairs(a.never_type or {}) do never[s] = true end

local function call(method, params)
  local r, err = rex.call(method, params)
  if not r then error(err, 0) end
  return r
end

-- nil is a block that closed or is not a terminal; any other failure ends the read.
local function block(q, method, params)
  local p = { session_id = q.session_id, block_id = q.block_id }
  for k, v in pairs(params or {}) do p[k] = v end
  local r, err = rex.block.call(T, method, p)
  if r then return r end
  err = tostring(err)
  local not_a_terminal = method == "program_status" and err:find("status=400", 1, true)
  if not_a_terminal or err:find("status=404", 1, true) or err:find("too_large", 1, true) then
    return nil, err
  end
  error(err, 0)
end

local function needs_screen(status)
  for _, r in ipairs(status.records or {}) do
    if never[r.state] then return true end
  end
  return false
end

local function read(s, w, b)
  local q = { session_id = s.session_id, block_id = b.block_id }
  local status = block(q, "program_status")
  if not status then return nil end
  if not a.pane and #(status.records or {}) == 0 then return nil end
  local out = { session_id = s.session_id, session_label = s.label, tab_id = w.window_id, tab_label = w.label,
    pane = b.block_id, label = b.label }
  if needs_screen(status) then
    local size = block(q, "size")
    if not size then return nil end
    out.rows = size.rows
    local screen, err = block(q, "format", { format = "vt" })
    if screen then
      out.screen = screen.content
    elseif err:find("too_large", 1, true) then
      out.too_large = true
    else
      return nil
    end
    -- Read after the screen: a prompt that replaced the one just read shows as a newer record.
    status = block(q, "program_status")
    if not status then return nil end
  end
  out.records = status.records
  local process = block(q, "process")
  if not process then return nil end
  out.foreground = process.foreground
  -- A pane that cannot say its title has none; the listing does not fail for it.
  local ok, title = pcall(rex.block.call, T, "title", { session_id = q.session_id, block_id = q.block_id })
  if ok and type(title) == "table" then out.title = title.title end
  return out
end

call("session.attach_all", { event_scope = "session" })
local panes = {}
for _, s in ipairs(call("session.list").sessions or {}) do
  local view, verr = rex.call("session.view", { session_id = s.session_id })
  if not view and not tostring(verr):find("status=404", 1, true) then error(verr, 0) end
  for _, w in ipairs(view and view.windows or {}) do
    for _, l in ipairs(w.layers or {}) do
      for _, b in ipairs(l.blocks or {}) do
        if not a.pane or b.block_id == a.pane then panes[#panes + 1] = read(s, w, b) end
      end
    end
  end
end
-- host_id is left out when the server has no state directory; a server that
-- cannot say who it is gives no ids, and the panes are read all the same.
local ok, status = pcall(call, "server.status")
if not ok then status = {} end
return { panes = panes, server = { host_id = status.host_id, instance_id = status.instance_id } }
