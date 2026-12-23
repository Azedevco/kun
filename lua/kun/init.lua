-- The public side of the plugin: configuration, the :Kun command and the status line.
local M = {}

local defaults = {
  cmd = "kun", -- the program, a name or a list such as { "/path/to/kun" }
  args = {}, -- added to `kun dev`, e.g. { "--no-mirror" }
  lsp = true, -- start the language server (`kun lsp`) for Kotlin files
  quickfix = true, -- put compile errors into a quickfix list
  open_quickfix = false, -- and open it (and close it again when they are fixed)
  notify = "errors", -- "all", "errors" or "none"
  log_lines = 5000, -- kept in the log buffer
}

local function merge(opts)
  return vim.tbl_extend("force", defaults, vim.g.kun or {}, opts or {})
end

M.config = merge()

function M.setup(opts)
  M.config = merge(opts)
  M.schedule_lsp()
end

-- After startup, so that buffers opened on the command line get the server too and a
-- setup() in the user's configuration has been read.
function M.schedule_lsp()
  local function apply()
    require("kun.lsp").apply()
  end
  if vim.v.vim_did_enter == 1 then
    vim.schedule(apply)
  else
    vim.api.nvim_create_autocmd("VimEnter", { once = true, callback = apply })
  end
end

-- The command line of kun with these arguments.
function M.argv(...)
  local cmd = M.config.cmd
  local argv = type(cmd) == "table" and vim.list_extend({}, cmd) or { cmd }
  return vim.list_extend(argv, { ... })
end

function M.notify(text, level)
  level = level or vim.log.levels.INFO
  local want = M.config.notify
  if want == "none" or (want == "errors" and level < vim.log.levels.WARN) then
    return
  end
  vim.notify("kun: " .. text, level)
end

local commands = { "dev", "apply", "restart", "reinstall", "mirror", "logcat", "stop", "log" }

function M.command(args)
  local session = require("kun.session")
  local name = args[1] or "dev"
  local rest = vim.list_slice(args, 2)
  if name == "dev" then
    session.start(rest)
  elseif name == "apply" or name == "restart" or name == "reinstall" then
    session.job_command(name)
  elseif name == "mirror" or name == "logcat" then
    local on = ({ on = true, off = false })[rest[1] or ""]
    if rest[1] and on == nil then
      vim.notify("kun: use :Kun " .. name .. " [on|off]", vim.log.levels.ERROR)
      return
    end
    session.toggle(name, on)
  elseif name == "stop" then
    session.stop()
  elseif name == "log" then
    require("kun.ui").open_log()
  else
    vim.notify("kun: unknown command " .. name .. " (" .. table.concat(commands, ", ") .. ")", vim.log.levels.ERROR)
  end
end

function M.complete(lead, line)
  local words = vim.split(line, "%s+", { trimempty = true })
  if lead ~= "" then
    table.remove(words)
  end
  local from = {}
  if #words == 1 then
    from = commands
  elseif words[2] == "mirror" or words[2] == "logcat" then
    from = { "on", "off" }
  elseif words[2] == "dev" then
    from = { "--device", "--module", "--no-mirror", "--no-watch", "--compiler", "--scrcpy-args", "--verbose" }
  end
  return vim.tbl_filter(function(c)
    return vim.startswith(c, lead)
  end, from)
end

-- Text for the status line; "" while no session runs.
function M.statusline()
  local session = package.loaded["kun.session"]
  return session and session.statusline() or ""
end

return M
