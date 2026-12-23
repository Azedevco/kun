-- :checkhealth kun
local M = {}

local function run(argv)
  local ok, job = pcall(vim.system, argv, { text = true })
  if not ok then
    return nil
  end
  return job:wait(40000)
end

function M.check()
  local health = vim.health
  local kun = require("kun")
  health.start("kun")

  if vim.fn.has("nvim-0.10") == 1 then
    health.ok("Neovim " .. tostring(vim.version()))
  else
    health.error("Neovim 0.10 or newer is needed")
  end

  local argv = kun.argv()
  if vim.fn.executable(argv[1]) == 0 then
    health.error(argv[1] .. " is not an executable", { "install kun (install.sh), or set the `cmd` option" })
    return
  end
  local version = run(kun.argv("version"))
  if not version or version.code ~= 0 then
    health.error("`" .. table.concat(kun.argv("version"), " ") .. "` failed", version and { version.stderr } or nil)
    return
  end
  health.ok((vim.split(vim.trim(version.stdout), "\n")[1] or "kun") .. " at " .. vim.fn.exepath(argv[1]))

  health.start("kun doctor")
  local session = require("kun.session")
  local doctor = run(kun.argv("doctor", "--json", session.dir()))
  local ok, answer = pcall(vim.json.decode, doctor and doctor.stdout or "")
  if not ok or type(answer) ~= "table" or not answer.checks then
    health.warn("`kun doctor --json` gave no checks")
  else
    for _, c in ipairs(answer.checks) do
      local text = c.name .. ": " .. c.detail
      local advice = c.fix and c.fix ~= "" and { c.fix } or nil
      if c.status == "ok" then
        health.ok(text)
      elseif c.status == "warn" then
        health.warn(text, advice)
      else
        health.error(text, advice)
      end
    end
  end

  health.start("kun language server and session")
  if kun.config.lsp then
    local other = require("kun.lsp").other()
    if other then
      health.info("lsp: " .. other.name .. " serves Kotlin, so `kun lsp` stays off")
    else
      health.ok("lsp: `kun lsp` starts with Kotlin files")
    end
  else
    health.info("lsp: turned off by the `lsp` option")
  end
  if session.running() then
    health.info("session: " .. session.statusline())
  else
    health.info("session: none started from this Neovim")
  end
end

return M
