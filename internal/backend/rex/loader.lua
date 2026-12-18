-- Written by `rex-agents menus install`, which replaces this file.
-- The agent menus come from rex-agents when Rex loads its config.
local program = "@PROGRAM@"
local rex_dir = "@REX_DIR@"
local saved_env = "@ENV@"

local function fetch()
  local env = { PATH = rex_dir .. ":" .. (os.getenv("PATH") or "") }
  for k, v in pairs(saved_env) do env[k] = v end
  local cmd = program .. " menus print"
  local look = " Run it in a terminal to see why, then run rex config reload."
  -- Rex fails a config that takes over 5 s to load, and kills 2 s after the timeout.
  local r, err = rex.exec({ program, "menus", "print" }, { env = env, timeout = 1 })
  if not r then
    return nil, "Could not run " .. program .. " (" .. tostring(err) .. "). Run rex-agents menus install again, then rex config reload."
  end
  if r.timed_out then return nil, cmd .. " did not answer within 1 s." .. look end
  if not r.ok then
    local said = r.stderr
    if said == "" then said = "it exited " .. tostring(r.code) end
    return nil, cmd .. " failed: " .. said .. look
  end
  local chunk, why = loadstring(r.stdout, "menus")
  if chunk then
    local ok, actions = pcall(chunk, program, rex_dir, saved_env)
    if ok and type(actions) == "table" and #actions > 0 then return actions end
    why = ok and "no actions in its output" or actions
  end
  return nil, cmd .. " printed no menus: " .. tostring(why) .. "." .. look
end

local actions, problem = fetch()
if not actions then
  local line = problem:gsub("%s*\n%s*", " ")
  local function say(title)
    return function() rex.ui.pick({ title = title, items = { { id = "ok", title = line } } }) end
  end
  actions = {
    { name = "agents_go", title = "Agents: Go to Agent…", run = say("Go to agent") },
    { name = "agents_answer", title = "Agents: Answer Prompt…", run = say("Answer a prompt") },
    { name = "agents_queue", title = "Agents: Queue Prompt…", run = say("Queue a prompt") },
    { name = "agents_interrupt", title = "Agents: Interrupt Agent…", run = say("Interrupt an agent") },
  }
end
for _, a in ipairs(actions) do rex.action(a) end
