-- The language server: `kun lsp`. It steps aside when another Kotlin language server
-- serves the files.
local M = {}

local NAME = "kun"
local modern = vim.fn.has("nvim-0.11") == 1
local group
local warned = false

local function clients(filter)
  filter = filter or {}
  filter._uninitialized = true -- also those that are still starting
  return vim.lsp.get_clients(filter)
end

-- A Kotlin language server that is not ours, by its name or its command.
function M.is_other(client)
  if client.name == NAME then
    return false
  end
  if client.name:lower():find("kotlin", 1, true) then
    return true
  end
  local cmd = client.config and client.config.cmd
  if type(cmd) ~= "table" or not cmd[1] then
    return false
  end
  local exe = vim.fs.basename(cmd[1]):lower()
  return exe:find("kotlin", 1, true) ~= nil or ((exe == "kun" or exe == "kun.exe") and cmd[2] == "lsp")
end

function M.other(bufnr)
  return vim.iter(clients(bufnr and { bufnr = bufnr } or nil)):find(M.is_other)
end

local function root(bufnr)
  for _, markers in ipairs({
    { "settings.gradle.kts", "settings.gradle" },
    { "build.gradle.kts", "build.gradle" },
    { ".git" },
  }) do
    local dir = vim.fs.root(bufnr, markers)
    if dir then
      return dir
    end
  end
end

local function stop(client)
  if modern then
    client:stop()
  else
    vim.lsp.stop_client(client.id)
  end
end

-- While another server runs, ours is stopped altogether: the other one is the user's choice
-- and two of them would answer twice.
local function yield()
  if not M.other() then
    return
  end
  for _, client in ipairs(clients({ name = NAME })) do
    for bufnr in pairs(client.attached_buffers) do
      pcall(vim.lsp.buf_detach_client, bufnr, client.id)
    end
    stop(client)
  end
end

local function start_010(bufnr, cmd)
  if vim.bo[bufnr].buftype ~= "" or vim.bo[bufnr].filetype ~= "kotlin" or M.other() then
    return
  end
  vim.lsp.start({ name = NAME, cmd = cmd, root_dir = root(bufnr) }, { bufnr = bufnr })
end

local function disable()
  if not group then
    return
  end
  vim.api.nvim_del_augroup_by_id(group)
  group = nil
  if modern then
    vim.lsp.enable(NAME, false)
  end
  for _, client in ipairs(clients({ name = NAME })) do
    stop(client)
  end
end

-- Turns the server on or off as the configuration says; may be called again.
function M.apply()
  local kun = require("kun")
  if not kun.config.lsp then
    disable()
    return
  end
  local cmd = kun.argv("lsp")
  if vim.fn.executable(cmd[1]) == 0 then
    if not warned then
      warned = true
      vim.api.nvim_create_autocmd("FileType", {
        pattern = "kotlin",
        once = true,
        callback = function()
          vim.notify("kun: " .. cmd[1] .. " is not installed, no language server (:checkhealth kun)", vim.log.levels.WARN)
        end,
      })
    end
    return
  end
  group = vim.api.nvim_create_augroup("kun.lsp", {})
  vim.api.nvim_create_autocmd("LspAttach", {
    group = group,
    callback = function()
      vim.schedule(yield)
    end,
  })
  if modern then
    vim.lsp.config(NAME, {
      cmd = cmd,
      filetypes = { "kotlin" },
      root_dir = function(bufnr, on_dir)
        if not M.other() then
          on_dir(root(bufnr))
        end
      end,
    })
    vim.lsp.enable(NAME)
  else
    vim.api.nvim_create_autocmd("FileType", {
      group = group,
      pattern = "kotlin",
      callback = function(ev)
        start_010(ev.buf, cmd)
      end,
    })
    for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
      if vim.api.nvim_buf_is_loaded(bufnr) then
        start_010(bufnr, cmd)
      end
    end
  end
  yield()
end

return M
