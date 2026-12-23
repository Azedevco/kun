-- A stand-in for the kun program, run with `nvim -l`: enough of `dev --json`, the remote
-- commands and `lsp` to test the plugin without a device (docs/PROTOCOL.md).
local args = vim.list_slice(_G.arg, 1)
local record = vim.env.KUN_FAKE_RECORD

local function note(text)
  if record then
    local f = assert(io.open(record, "a"))
    f:write(text, "\n")
    f:close()
  end
end

local function out(text)
  io.stdout:write(text)
  io.stdout:flush()
end

local cmd = args[1]
note("args " .. table.concat(args, " "))
local dir = (args[#args] or ""):gsub("/app/src$", "") -- the plugin gives the folder of the current file

local function diagnostics(at)
  return {
    { file = at .. "/app/src/Main.kt", line = 2, col = 15, severity = "error", message = "Unresolved reference 'x'." },
    { file = at .. "/app/src/Other.kt", line = 1, col = 1, severity = "warning", message = "unused\nsecond line" },
  }
end

if cmd == "version" then
  out("kun 0.0.0-fake\n")
elseif cmd == "doctor" then
  out(vim.json.encode({ checks = {
    { name = "java", status = "ok", detail = "fine", fix = "" },
    { name = "scrcpy", status = "warn", detail = "not found", fix = "install it" },
  } }) .. "\n")
elseif cmd == "lsp" then
  local function send(m)
    local body = vim.json.encode(m)
    out("Content-Length: " .. #body .. "\r\n\r\n" .. body)
  end
  while true do
    local length
    while true do
      local line = io.read("*l")
      if not line then
        os.exit(0)
      end
      length = tonumber(line:match("^Content%-Length: (%d+)")) or length
      if line == "\r" or line == "" then
        break
      end
    end
    local m = vim.json.decode(io.read(length))
    if m.method == "initialize" then
      send({ jsonrpc = "2.0", id = m.id, result = { capabilities = { hoverProvider = true } } })
    elseif m.method == "exit" then
      os.exit(0)
    elseif m.id then
      send({ jsonrpc = "2.0", id = m.id, result = vim.NIL })
    end
  end
elseif cmd == "dev" then
  local function event(name, fields)
    fields.v, fields.event = 1, name
    out(vim.json.encode(fields) .. "\n")
  end
  if vim.tbl_contains(args, "--bad-option") then
    out('{"v":1,"command":"dev","ok":false,"exit":2,"error":"unknown option --bad-option"}\n')
    os.exit(2)
  end
  if vim.tbl_contains(args, "--crash") then
    io.stderr:write("panic: boom\n")
    os.exit(3)
  end
  event("hello", { tool = "kun", version = "fake", pid = 1, project = { root = dir, name = "Demo", module = ":app", app_id = "a.b" } })
  event("device", { status = "ready", serial = "fake-1", model = "Fake" })
  event("state", { state = "installing" })
  -- one message in two pieces
  out('{"v":1,"event":"result","action":"install","outcome":"installed",')
  vim.uv.sleep(50)
  out('"ok":true,"timings":{"total_ms":2300}}\n')
  event("state", { state = "watching" })
  local broken = false
  for line in io.lines() do
    local c = vim.json.decode(line)
    note("command " .. c.cmd .. (c.on ~= nil and (" " .. tostring(c.on)) or ""))
    local result
    if c.cmd == "apply" or c.cmd == "restart" or c.cmd == "reinstall" then
      broken = not broken
      event("state", { state = "compiling" })
      event("saved", { files = { dir .. "/app/src/Main.kt" } })
      if broken then
        event("diagnostics", { diagnostics = diagnostics(dir) })
        result = { action = "apply", outcome = "compile_error", ok = false, errors = 1, timings = { total_ms = 400 } }
      else
        event("diagnostics", { diagnostics = setmetatable({}, { __jsontype = "array" }) })
        result = { action = "apply", outcome = "swapped", ok = true, compiler = "fast", timings = { save_to_live_ms = 800 } }
      end
      event("result", vim.deepcopy(result))
      event("state", { state = "watching" })
    elseif c.cmd == "mirror" then
      event("mirror", { state = c.on == false and "off" or "on" })
    elseif c.cmd == "logcat" then
      event("logcat", { on = c.on ~= false })
      event("log", { level = "info", source = "logcat", text = "I/Demo: hello from the app" })
    end
    event("reply", { id = c.id, cmd = c.cmd, ok = result == nil or result.ok, result = result })
    if c.cmd == "quit" then
      break
    end
  end
  event("bye", {})
  note("end")
elseif cmd == "apply" then
  out(vim.json.encode({ v = 1, event = "reply", id = 1, cmd = cmd, ok = false, result = {
    action = "apply", outcome = "compile_error", ok = false, errors = 1, diagnostics = diagnostics(dir),
  } }) .. "\n")
  os.exit(1)
else
  out('{"v":1,"command":"' .. cmd .. '","ok":false,"exit":3,"error":"no kun session is running for this project"}\n')
  os.exit(3)
end
