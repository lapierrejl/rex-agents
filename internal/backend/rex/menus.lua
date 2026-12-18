-- The agent menus, printed by `rex-agents menus print` and run by the installed loader.
-- Every rule is in rex-agents: these actions show what it says and run it.
local program, rex_dir, saved_env = ...

local function say(title, text)
  local line = text:gsub("%s+$", ""):gsub("%s*\n%s*", " ")
  rex.ui.pick({ title = title, items = { { id = "ok", title = line } } })
end

local function command(args)
  local argv = { program }
  for _, a in ipairs(args) do argv[#argv + 1] = a end
  local env = { PATH = rex_dir .. ":" .. (os.getenv("PATH") or "") }
  for k, v in pairs(saved_env) do env[k] = v end
  return argv, { env = env }
end

local function missing(err)
  return "Could not run " .. program .. " (" .. tostring(err) .. "). Run rex-agents menus install again."
end

-- run returns what the command printed, or nil and why it failed.
local function run(args)
  local argv, opts = command(args)
  local r, err = rex.exec(argv, opts)
  if not r then return nil, missing(err) end
  if r.ok then return r.stdout end
  local said = r.stderr
  if said == "" then said = r.stdout end
  if said == "" then said = "rex-agents exited " .. tostring(r.code) end
  return nil, said
end

local function run_json(args)
  local out, err = run(args)
  if not out then return nil, err end
  return rex.json.decode(out)
end

-- target is what rex-agents says reaches the pane, whichever machine it is on.
local function window(a)
  return "--window=" .. a.target
end

-- The instance id of the server in front, as Rex gives it; one that cannot be
-- read is a word no server has, so nothing is taken to be in front.
local function front_instance()
  local status = rex.call("server.status")
  return status and status.instance_id or "unknown"
end

local function every() return true end
local function is_waiting(a) return a.waiting end
local function is_working(a) return a.working end

-- agents lists every machine's agents that keep takes, waiting first, and adds
-- the machines that did not answer to the title. nil means the person was told
-- why.
local function agents(title, keep)
  local list, err = run_json({ "list-agents", "--all-hosts", "--json" })
  if not list then
    say(title, err)
    return nil
  end
  local down = {}
  for _, u in ipairs(list.unreachable or {}) do down[#down + 1] = u.host end
  if #down > 0 then title = title .. " (no answer from " .. table.concat(down, ", ") .. ")" end
  local out = {}
  for _, waiting in ipairs({ true, false }) do
    for _, a in ipairs(list.agents) do
      if a.waiting == waiting and keep(a) then out[#out + 1] = a end
    end
  end
  return out, title
end

local function choose(list, title)
  local items = {}
  for i, a in ipairs(list) do
    local parts = {}
    if a.doing ~= "" then parts[#parts + 1] = a.doing end
    if a.session_label and a.session_label ~= "" then parts[#parts + 1] = a.session_label end
    parts[#parts + 1] = a.host or "this machine"
    items[i] = { id = tostring(i), title = a.name, subtitle = table.concat(parts, " · "), detail = a.state }
  end
  local id = rex.ui.pick({ title = title, items = items })
  if not id then return nil end
  return list[tonumber(id)]
end

local function go_to(a, ctx)
  local r, err = run_json({ "focus-pane", window(a), "--show", "--front=" .. front_instance() })
  if not r then return say("Go to " .. a.name, err) end
  if r.select then rex.client.queue("session.select", r.select) end
end

local function answer(a, ctx)
  local title = "Answer " .. a.name
  local function with(args)
    args[#args + 1] = window(a)
    if a.machine then args[#args + 1] = "--rex-only" end
    return args
  end
  while true do
    local view, err = run_json(with({ "peek-prompt", "--json" }))
    if not view then return say(title, err) end
    if not view.waiting then return say(title, a.name .. " is not waiting (" .. view.state .. ")") end
    local prompt = view.prompt
    local lines, items = view.lines or {}, {}
    if prompt then
      lines = prompt.question
      if #lines == 0 then lines = { "Choose an answer" } end
    elseif #lines == 0 then
      lines = { a.name .. " is waiting" }
    end
    -- A question row comes first, so a stray Enter answers nothing.
    for i, line in ipairs(lines) do items[#items + 1] = { id = "line" .. i, title = line } end
    for _, o in ipairs(prompt and prompt.options or {}) do
      items[#items + 1] = { id = "option" .. o.n, title = o.n .. ". " .. o.label }
    end
    items[#items + 1] = { id = "go", title = "Go to this agent" }
    local id = rex.ui.pick({ title = title, items = items })
    if not id then return end
    if id == "go" then return go_to(a, ctx) end
    local n = id:match("^option(%d+)$")
    if n then
      local out, refused = run(with({ "respond", n, "--prompt=" .. prompt.id }))
      if out then return end
      say(title, refused)
    end
  end
end

return {
  {
    name = "agents_go",
    title = "Agents: Go to Agent…",
    run = function(ctx)
      local list, title = agents("Go to agent", every)
      if not list then return end
      if #list == 0 then return say(title, "No agents are running") end
      local a = choose(list, title)
      if a then go_to(a, ctx) end
    end,
  },
  {
    name = "agents_answer",
    title = "Agents: Answer Prompt…",
    run = function(ctx)
      local list, title = agents("Answer a prompt", is_waiting)
      if not list then return end
      if #list == 0 then return say(title, "No agent is waiting") end
      local a = list[1]
      if #list > 1 then a = choose(list, title) end
      if a then answer(a, ctx) end
    end,
  },
  {
    name = "agents_queue",
    title = "Agents: Queue Prompt…",
    run = function()
      local list, title = agents("Queue a prompt", every)
      if not list then return end
      if #list == 0 then return say(title, "No agents are running") end
      local a = choose(list, title)
      if not a then return end
      local text = rex.ui.input({ title = "Queue for " .. a.name })
      if not text or not text:match("%S") then return end
      local out, err = run({ "queue", window(a), "--", text })
      say("Queue for " .. a.name, out or err)
    end,
  },
  {
    name = "agents_interrupt",
    title = "Agents: Interrupt Agent…",
    run = function()
      local list, title = agents("Interrupt an agent", is_working)
      if not list then return end
      if #list == 0 then return say(title, "No agent is working") end
      local a = choose(list, title)
      if not a then return end
      local out, err = run({ "interrupt", window(a) })
      say("Interrupt " .. a.name, out or err)
    end,
  },
}
