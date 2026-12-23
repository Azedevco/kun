-- What happens at startup with a Kotlin file on the command line; loaded with --cmd, as a
-- configuration would be. KUN_SPEC_CASE: default, off (lsp = false) or other (the user has
-- a Kotlin language server of their own).
local repo, case = vim.env.KUN_SPEC_REPO, vim.env.KUN_SPEC_CASE
local fake = { vim.v.progpath, "-l", repo .. "/test/nvim/fake_kun.lua" }
vim.g.kun = { cmd = fake, lsp = case ~= "off" }

vim.api.nvim_create_autocmd("VimEnter", {
  once = true,
  callback = function()
    if case == "other" then
      local config = { cmd = vim.list_extend(vim.list_extend({}, fake), { "lsp" }), filetypes = { "kotlin" } }
      vim.api.nvim_create_autocmd("FileType", {
        pattern = "kotlin",
        callback = function(ev)
          vim.lsp.start(vim.tbl_extend("force", config, { name = "kotlin_ls" }), { bufnr = ev.buf })
        end,
      })
      vim.cmd("edit")
    end
    vim.defer_fn(function()
      local names = vim.tbl_map(function(c)
        return c.name
      end, vim.lsp.get_clients({ bufnr = 0 }))
      local want = ({ default = "kun", off = "", other = "kotlin_ls" })[case]
      local got = table.concat(names, " ")
      if got ~= want then
        io.stdout:write("FAIL: startup " .. case .. ": clients are '" .. got .. "', want '" .. want .. "'\n")
        vim.cmd("cquit!")
      end
      vim.cmd("qall!")
    end, 1500)
  end,
})
