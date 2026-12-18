-- The session that holds a forwarded call's blocks, found or made in the same
-- script that checks which machine this is, so the machine cannot change in
-- between. args: want, the host id the server must have ("" for any); label.
-- A server whose ids cannot be read while one is wanted answers status_error:
-- it is not known to be another machine.
local a = rex.args

local function call(method, params)
  local r, err = rex.call(method, params)
  if not r then error(err, 0) end
  return r
end

local ok, status = pcall(call, "server.status")
if not ok then
  if a.want ~= "" then return { status_error = tostring(status) } end
  status = {}
end
local ids = { host_id = status.host_id, instance_id = status.instance_id }
if a.want ~= "" and status.host_id ~= a.want then
  ids.other = true
  return ids
end

local best
for _, s in ipairs(call("session.list").sessions or {}) do
  if s.label == a.label and (not best or s.session_id < best) then best = s.session_id end
end
ids.session = best or call("session.create", { label = a.label }).session_id
return ids
