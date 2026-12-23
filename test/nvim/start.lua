-- Runs spec.lua once Neovim has started, as a user's commands would.
vim.api.nvim_create_autocmd("VimEnter", {
  once = true,
  callback = function()
    vim.schedule(function()
      local ok, e = xpcall(dofile, debug.traceback, vim.env.KUN_SPEC_REPO .. "/test/nvim/spec.lua")
      if not ok then
        io.stdout:write(e, "\n")
        vim.cmd("cquit!")
      end
    end)
  end,
})
