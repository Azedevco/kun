-- Run by run.sh. Environment: KUN_SPEC_REPO, KUN_SPEC_PROJECT, KUN_FAKE_RECORD.
local repo, project = vim.env.KUN_SPEC_REPO, vim.env.KUN_SPEC_PROJECT
local failures, checks = 0, 0

local function check(ok, what)
  checks = checks + 1
  if not ok then
    failures = failures + 1
    io.stdout:write("FAIL: " .. what .. "\n")
  end
end

local function wait(what, cond)
  local ok = vim.wait(8000, cond, 20)
  check(ok, what)
  return ok
end

local notes = {}
vim.notify = function(text)
  table.insert(notes, text)
end
local function noted(part)
  return vim.iter(notes):any(function(n)
    return n:find(part, 1, true) ~= nil
  end)
end

local fake = { vim.v.progpath, "-l", repo .. "/test/nvim/fake_kun.lua" }
local kun = require("kun")
kun.setup({ cmd = fake })

local function clients(name)
  return vim.lsp.get_clients({ bufnr = 0, name = name })
end

-- language server
-- (the file was given on the command line, the plugin's default `cmd` was not installed yet)
local main = vim.api.nvim_get_current_buf()
check(vim.bo.filetype == "kotlin", "filetype is kotlin")
wait("`kun lsp` attaches", function()
  return #clients("kun") == 1
end)
check(clients("kun")[1] and clients("kun")[1].config.root_dir == project, "root is the settings.gradle.kts folder")

-- the session
check(kun.statusline() == "", "no status without a session")
vim.fn.setqflist({}, " ", { title = "mine", items = { { text = "keep me" } } })
local mine = vim.fn.getqflist({ id = 0 }).id
vim.cmd("Kun dev --no-mirror")
wait("session reaches watching", function()
  return kun.statusline() == "kun: installed 2.3s"
end)
local session = require("kun.session")
check(session.info().project.name == "Demo", "hello is kept")

local ns = require("kun.ui").namespace
local function diags(buf)
  return vim.diagnostic.get(buf, { namespace = ns })
end

vim.cmd("Kun apply")
wait("compile error arrives", function()
  return kun.statusline() == "kun: 1 error"
end)
local d = diags(main)[1]
check(d ~= nil and d.lnum == 1 and d.message == "Unresolved reference 'x'.", "diagnostic on line 2")
-- line 2 is `val é = 1; val y = x`: character 15 is byte 15, after the two byte é
local line = vim.api.nvim_buf_get_lines(main, 1, 2, false)[1]
check(d ~= nil and d.col == vim.fn.byteidx(line, 14) and d.col == 15, "column counts bytes: " .. tostring(d and d.col))
local qf = vim.fn.getqflist({ title = 0, items = 0, id = 0 })
check(qf.title == "kun" and #qf.items == 2 and qf.items[1].type == "E" and qf.items[1].col == 16, "quickfix list")
check(noted("compile error"), "the error is notified")
local other = vim.fn.bufnr(project .. "/app/src/Other.kt")
check(other > 0, "a buffer for the file that is not open")
vim.fn.bufload(other)
wait("warning in a file opened later", function()
  return #diags(other) == 1
end)

vim.cmd("Kun apply")
wait("success", function()
  return kun.statusline() == "kun: swapped 0.8s"
end)
check(#diags(main) == 0 and #diags(other) == 0, "diagnostics are cleared")
check(#vim.fn.getqflist({ id = qf.id, items = 0 }).items == 0, "our quickfix list is emptied")
check(vim.fn.getqflist({ id = mine, title = 0 }).title == "mine", "the user's list is kept")
check(#vim.fn.getqflist({ id = mine, items = 0 }).items == 1, "the user's items are kept")

vim.cmd("Kun mirror off")
vim.cmd("Kun logcat on")
wait("the log buffer opens with the app log", function()
  local buf = vim.fn.bufnr("kun://log")
  return buf > 0 and #vim.fn.win_findbuf(buf) == 1
    and table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, false), "\n"):find("hello from the app", 1, true) ~= nil
end)
check(vim.api.nvim_get_current_buf() == main, "the cursor stays in the source")
local log = table.concat(vim.api.nvim_buf_get_lines(vim.fn.bufnr("kun://log"), 0, -1, false), "\n")
check(log:find("saved Main.kt", 1, true) and log:find("result: swapped (fast) 0.8s", 1, true), "log has saves and results")
vim.cmd("only")

vim.cmd("Kun stop")
wait("the session ends", function()
  return not session.running()
end)
check(kun.statusline() == "", "status is empty again")

-- commands for a session that somebody else runs
notes = {}
vim.cmd("Kun apply")
wait("remote apply reports the error", function()
  return #diags(main) == 1 and noted("compile error")
end)
require("kun.ui").diagnostics({})
vim.cmd("Kun restart")
wait("no session is said", function()
  return noted("no kun session")
end)
vim.cmd("Kun mirror")
check(noted("needs a session started with :Kun dev"), "mirror needs our own session")

-- failures of the program itself
notes = {}
vim.cmd("Kun dev --bad-option")
wait("usage error", function()
  return noted("unknown option --bad-option") and not session.running()
end)
notes = {}
vim.cmd("Kun dev --crash")
wait("crash", function()
  return noted("code 3") and noted("panic: boom")
end)
kun.config.cmd = "/nonexistent/kun"
notes = {}
vim.cmd("Kun dev")
check(noted("cannot run") and not session.running(), "missing program")
kun.config.cmd = fake

-- health
vim.cmd("checkhealth kun")
local health = table.concat(vim.api.nvim_buf_get_lines(0, 0, -1, false), "\n")
check(health:find("kun 0.0.0-fake", 1, true) and health:find("install it", 1, true), "checkhealth shows version and doctor")
check(not health:find("ERROR", 1, true), "checkhealth has no errors:\n" .. health)
vim.cmd("bwipeout!")

-- another Kotlin language server: ours steps aside, and stays away
vim.api.nvim_set_current_buf(main)
check(#clients("kun") == 1, "ours is still there")
local foreign = { name = "kotlin_language_server", cmd = vim.list_extend(vim.list_extend({}, fake), { "lsp" }), root_dir = project }
vim.lsp.start(foreign, { bufnr = main })
wait("ours detaches", function()
  return #clients("kun") == 0 and #clients("kotlin_language_server") == 1
end)
wait("ours is stopped", function()
  return #vim.lsp.get_clients({ name = "kun" }) == 0
end)
vim.cmd.edit(project .. "/app/src/Other.kt")
vim.cmd("edit")
vim.wait(700)
check(#clients("kun") == 0, "not started next to the other one")

-- switching the option off and on
for _, c in ipairs(vim.lsp.get_clients()) do
  if vim.fn.has("nvim-0.11") == 1 then
    c:stop()
  else
    c.stop()
  end
end
wait("all servers stopped", function()
  return #vim.lsp.get_clients() == 0
end)
vim.cmd("edit")
wait("back without the other one", function()
  return #clients("kun") == 1
end)
kun.setup({ cmd = fake, lsp = false })
wait("lsp = false stops it", function()
  return #vim.lsp.get_clients({ name = "kun" }) == 0
end)
vim.cmd("edit")
vim.wait(700)
check(#clients("kun") == 0, "lsp = false keeps it off")

check(table.concat(kun.complete("m", "Kun m"), " ") == "mirror", "completion of commands")
check(table.concat(kun.complete("", "Kun logcat "), " ") == "on off", "completion of arguments")

-- left running: leaving Neovim has to end it (run.sh looks at the record)
vim.cmd("Kun dev --last")
wait("last session", function()
  return kun.statusline():find("installed") ~= nil
end)

io.stdout:write(string.format("%d checks, %d failed\n", checks, failures))
vim.cmd(failures == 0 and "qall!" or "cquit!")
