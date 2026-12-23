-- One `kun dev --json` process (docs/PROTOCOL.md), and the commands for a session that
-- was started somewhere else.
local kun = require("kun")
local ui = require("kun.ui")

local M = {}

local warn, err = vim.log.levels.WARN, vim.log.levels.ERROR

-- The running session, or nil.
local s

local function changed()
  vim.schedule(function()
    pcall(vim.api.nvim_exec_autocmds, "User", { pattern = "KunStatus", modeline = false })
    vim.cmd("redrawstatus!")
  end)
end

function M.running()
  return s ~= nil
end

-- What the session says about itself, for the status line, health and tests.
function M.info()
  return s
end

local function seconds(result)
  local t = result.timings or {}
  local ms = t.save_to_live_ms or t.total_ms
  return ms and string.format("%.1fs", ms / 1000) or ""
end

local function count(n, what)
  return n .. " " .. what .. (n == 1 and "" or "s")
end

function M.statusline()
  if not s then
    return ""
  end
  local state = s.state or "starting"
  if s.device == "lost" or state == "waiting_device" then
    return "kun: no device"
  end
  if state ~= "watching" and state ~= "preparing" then
    return "kun: " .. state
  end
  if s.errors > 0 then
    return "kun: " .. count(s.errors, "error")
  end
  local r = s.last
  if r and not r.ok then
    return "kun: " .. r.outcome:gsub("_", " ")
  end
  if r then
    return vim.trim("kun: " .. r.outcome:gsub("_", " ") .. " " .. seconds(r))
  end
  return "kun: " .. state
end

local function describe(r)
  local parts = { (r.outcome:gsub("_", " ")) }
  if r.compiler and r.compiler ~= "" then
    table.insert(parts, "(" .. r.compiler .. ")")
  end
  table.insert(parts, seconds(r))
  if r.errors and r.errors > 0 then
    table.insert(parts, count(r.errors, "error"))
  end
  local text = vim.trim(table.concat(parts, " "))
  for _, key in ipairs({ "reason", "note" }) do
    if r[key] and r[key] ~= "" then
      text = text .. ": " .. r[key]
    end
  end
  return text
end

local function result(r)
  local text = describe(r)
  ui.log("result: " .. text)
  for _, skip in ipairs(r.skipped or {}) do
    ui.log("  not " .. skip.compiler .. ": " .. skip.reason)
  end
  text = text:match("[^\n]*") -- the log has all of it
  if r.ok then
    kun.notify(text)
  elseif r.outcome == "compile_error" or r.outcome == "failed" then
    kun.notify(text, err)
  elseif r.outcome ~= "cancelled" then
    kun.notify(text, warn)
  end
end

local handlers = {}

function handlers.hello(m)
  s.project = m.project
  ui.log(string.format("kun %s: %s (%s), %s", m.version, m.project.name, m.project.module, m.project.app_id))
end

function handlers.state(m)
  s.state = m.state
end

function handlers.device(m)
  s.device = m.status
  if m.status == "ready" then
    ui.log("device: " .. (m.model or "") .. " " .. (m.serial or ""))
  elseif m.status == "lost" then
    kun.notify("lost the device " .. (m.serial or "") .. ", waiting for it", warn)
    ui.log("device lost: " .. (m.serial or ""))
  elseif m.status == "choose" or m.status == "none" then
    local names = {}
    for _, d in ipairs(m.devices or {}) do
      table.insert(names, d.serial)
    end
    vim.list_extend(names, m.avds or {})
    local text = m.status == "none" and "no device" or "several devices"
    if #names > 0 then
      text = text .. "; start with :Kun dev --device NAME, one of: " .. table.concat(names, ", ")
    end
    vim.notify("kun: " .. text, warn)
    ui.log(text)
  else
    ui.log("device: " .. m.status .. " " .. (m.serial or ""))
  end
end

function handlers.saved(m)
  local names = vim.tbl_map(function(f)
    return vim.fs.basename(f)
  end, m.files or {})
  ui.log("saved " .. table.concat(names, ", "))
end

function handlers.diagnostics(m)
  s.errors = ui.diagnostics(m.diagnostics or {})
  for _, d in ipairs(m.diagnostics or {}) do
    ui.log(string.format("%s:%d:%d: %s: %s", d.file, d.line, d.col, d.severity, d.message))
  end
end

function handlers.result(m)
  s.last = m
  result(m)
end

function handlers.verified(m)
  local text = "verified: " .. m.outcome:gsub("_", " ") .. (m.reason and (": " .. m.reason) or "")
  ui.log(text)
  if m.outcome == "compile_error" or m.outcome == "failed" then
    kun.notify(text, err)
  elseif m.outcome == "corrected" then
    kun.notify(text)
  end
end

function handlers.mirror(m)
  s.mirror = m.state
  ui.log("mirror: " .. m.state .. " " .. (m.detail or ""))
  if m.state == "failed" then
    kun.notify("device window: " .. (m.detail or "failed"), warn)
  end
end

function handlers.logcat(m)
  s.logcat = m.on
  ui.log("app log " .. (m.on and "on" or "off"))
  if m.on and s.show_log then
    ui.open_log(true)
  end
  s.show_log = nil
end

function handlers.log(m)
  ui.log(m.source .. (m.level == "info" and "" or " " .. m.level) .. ": " .. m.text)
end

function handlers.reply(m)
  if m.error then
    kun.notify(m.error, err)
    ui.log(m.cmd .. ": " .. m.error)
  end
end

function handlers.error(m)
  s.failed = true
  vim.notify("kun: " .. m.text, err)
  ui.log("error: " .. m.text)
end

local function decode(line)
  local ok, m = pcall(vim.json.decode, line, { luanil = { object = true, array = true } })
  if ok and type(m) == "table" then
    return m
  end
end

local function receive(line)
  if line == "" then
    return
  end
  local m = decode(line)
  if not m then
    ui.log(line)
  elseif m.event then
    if handlers[m.event] then
      handlers[m.event](m)
      changed()
    end
  elseif m.error then -- a wrong command line is answered like this (docs/CLI.md)
    handlers.error({ text = m.error })
  end
end

-- Calls fn with every complete line of a job's output; flush passes on a last one that
-- has no newline.
local function lines(fn)
  local partial = ""
  local function feed(_, data)
    partial = partial .. data[1]
    for i = 2, #data do
      local line = partial
      partial = data[i]
      fn(line)
    end
  end
  local function flush()
    if partial ~= "" then
      fn(partial)
      partial = ""
    end
  end
  return feed, flush
end

-- The directory to give to kun: that of the current file if it belongs to a Gradle project
-- (kun then picks its module), else the working directory.
function M.dir()
  local name = vim.api.nvim_buf_get_name(0)
  if name ~= "" and vim.bo.buftype == "" then
    local dir = vim.fs.dirname(vim.fn.fnamemodify(name, ":p"))
    local marker = vim.fs.find({ "settings.gradle.kts", "settings.gradle" }, { upward = true, path = dir })
    if marker[1] and vim.fn.isdirectory(dir) == 1 then
      return dir
    end
  end
  return vim.fn.getcwd()
end

local function job(argv, opts)
  local ok, id = pcall(vim.fn.jobstart, argv, opts)
  if ok and id > 0 then
    return id
  end
  vim.notify("kun: cannot run " .. argv[1] .. " (install kun or set the `cmd` option; see :checkhealth kun)", err)
end

function M.start(args)
  if s then
    vim.notify("kun: the session is already running (:Kun stop ends it)", warn)
    return
  end
  local argv = kun.argv("dev", "--json")
  vim.list_extend(argv, kun.config.args)
  vim.list_extend(argv, args or {})
  table.insert(argv, M.dir())

  local session = { errors = 0, stderr = {} }
  local out, flush_out = lines(function(line)
    if s == session then
      receive(line)
    end
  end)
  local errout, flush_err = lines(function(line)
    if line ~= "" then
      table.insert(session.stderr, line)
      if #session.stderr > 20 then
        table.remove(session.stderr, 1)
      end
      ui.log("stderr: " .. line)
    end
  end)
  s = session
  session.id = job(argv, {
    on_stdout = out,
    on_stderr = errout,
    on_exit = function(_, code)
      flush_out()
      flush_err()
      if s ~= session then
        return
      end
      s = nil
      ui.diagnostics({}) -- nothing keeps them up to date any more
      if code ~= 0 and not session.failed and not session.stopping then
        vim.notify("kun: the session ended with code " .. code .. "\n" .. table.concat(session.stderr, "\n"), err)
      end
      ui.log("session ended")
      changed()
    end,
  })
  if not session.id then
    s = nil
    return
  end
  ui.log("$ " .. table.concat(argv, " "))
  changed()
end

local function send(cmd, fields)
  s.next_id = (s.next_id or 0) + 1
  local m = vim.tbl_extend("force", { cmd = cmd, id = s.next_id }, fields or {})
  pcall(vim.fn.chansend, s.id, vim.json.encode(m) .. "\n")
end

-- Runs `kun CMD --json` for a session that some other terminal or editor owns.
local function remote(cmd)
  local out = {}
  local feed, flush = lines(function(line)
    table.insert(out, line)
  end)
  job(kun.argv(cmd, "--json", M.dir()), {
    on_stdout = feed,
    on_exit = function(_, code)
      flush()
      local m = decode(out[#out] or "")
      if not m then
        kun.notify(cmd .. " failed with code " .. code, err)
        return
      end
      local r = m.result
      if r then
        if r.ok or r.outcome == "app_not_running" or (r.diagnostics and #r.diagnostics > 0) then
          ui.diagnostics(r.diagnostics or {})
        end
        result(r)
      elseif m.error then
        local hint = m.exit == 3 and " (:Kun dev starts one)" or ""
        kun.notify(m.error .. hint, err)
        ui.log(cmd .. ": " .. m.error)
      else
        ui.log(cmd .. ": ok")
      end
    end,
  })
end

-- apply, restart, reinstall
function M.job_command(cmd)
  if s then
    send(cmd)
  else
    remote(cmd)
  end
end

-- mirror, logcat; on = nil toggles
function M.toggle(cmd, on)
  if not s then
    vim.notify("kun: :Kun " .. cmd .. " needs a session started with :Kun dev", warn)
    return
  end
  if cmd == "logcat" then
    s.show_log = on ~= false
  end
  send(cmd, on ~= nil and { on = on } or nil)
end

function M.stop()
  if not s then
    remote("quit")
    return
  end
  local session = s
  session.stopping = true
  send("quit")
  vim.defer_fn(function()
    if s == session then
      vim.fn.jobstop(session.id)
    end
  end, 10000)
end

vim.api.nvim_create_autocmd("VimLeavePre", {
  group = vim.api.nvim_create_augroup("kun.session", {}),
  callback = function()
    if not s then
      return
    end
    -- let kun stop Gradle, scrcpy and the compiler before Neovim is gone
    local id = s.id
    s.stopping = true
    send("quit")
    pcall(vim.fn.chanclose, id, "stdin")
    vim.fn.jobwait({ id }, 8000)
  end,
})

return M
