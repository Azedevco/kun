-- kun.nvim: see doc/kun.txt. Works without a call to setup().
if vim.g.loaded_kun then
  return
end
vim.g.loaded_kun = true

if vim.fn.has("nvim-0.10") == 0 then
  vim.notify("kun needs Neovim 0.10 or newer", vim.log.levels.ERROR)
  return
end

vim.api.nvim_create_user_command("Kun", function(a)
  require("kun").command(a.fargs)
end, {
  nargs = "*",
  complete = function(lead, line)
    return require("kun").complete(lead, line)
  end,
  desc = "kun: run the app with instant reload",
})

-- Later, so that a setup() that follows can still turn the language server off.
require("kun").schedule_lsp()
