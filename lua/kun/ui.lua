-- Diagnostics, the quickfix list and the log buffer.
local M = {}

M.namespace = vim.api.nvim_create_namespace("kun")

local qf_id -- our quickfix list
local log = {} -- lines
local log_buf

local function config()
  return require("kun").config
end

local function lines_of(buf, file)
  if vim.api.nvim_buf_is_loaded(buf) then
    return vim.api.nvim_buf_get_lines(buf, 0, -1, false)
  end
  local ok, lines = pcall(vim.fn.readfile, file)
  return ok and lines or {}
end

-- The compiler counts characters from 1, Neovim bytes.
local function byte_col(line, col)
  if col <= 1 then
    return 0
  end
  local i = line and vim.fn.byteidx(line, col - 1) or -1
  return i >= 0 and i or col - 1
end

local function our_list()
  return qf_id ~= nil and vim.fn.getqflist({ id = qf_id }).id == qf_id
end

local function quickfix(items, errors)
  if not config().quickfix then
    return
  end
  if errors == 0 then
    if our_list() then
      local current = vim.fn.getqflist({ id = 0 }).id == qf_id
      vim.fn.setqflist({}, "r", { id = qf_id, title = "kun", items = {} })
      if current and config().open_quickfix then
        vim.cmd("cclose")
      end
    end
    return
  end
  if our_list() and vim.fn.getqflist({ id = 0 }).id == qf_id then
    vim.fn.setqflist({}, "r", { id = qf_id, title = "kun", items = items })
  else
    -- a new list: what the user has in the current one stays
    vim.fn.setqflist({}, " ", { nr = "$", title = "kun", items = items })
    qf_id = vim.fn.getqflist({ id = 0 }).id
  end
  if config().open_quickfix then
    local win = vim.api.nvim_get_current_win()
    vim.cmd("botright copen")
    vim.api.nvim_set_current_win(win)
  end
end

-- list is the complete list of the last build and replaces the previous one. Returns the
-- number of errors.
function M.diagnostics(list)
  vim.diagnostic.reset(M.namespace)
  local by_file, items, errors = {}, {}, 0
  for _, d in ipairs(list) do
    local severity = d.severity == "warning" and vim.diagnostic.severity.WARN or vim.diagnostic.severity.ERROR
    if severity == vim.diagnostic.severity.ERROR then
      errors = errors + 1
    end
    local item = { type = d.severity == "warning" and "W" or "E", text = d.message }
    local file = d.file or ""
    if file ~= "" then
      local f = by_file[file]
      if not f then
        local buf = vim.fn.bufadd(file)
        f = { buf = buf, lines = lines_of(buf, file), list = {} }
        by_file[file] = f
      end
      local lnum = math.max((d.line or 1) - 1, 0)
      local col = byte_col(f.lines[lnum + 1], d.col or 0)
      table.insert(f.list, { lnum = lnum, col = col, severity = severity, message = d.message, source = "kun" })
      item.filename, item.lnum, item.col = file, lnum + 1, col + 1
    end
    table.insert(items, item)
  end
  for _, f in pairs(by_file) do
    vim.diagnostic.set(M.namespace, f.buf, f.list)
  end
  quickfix(items, errors)
  return errors
end

local function append(buf, first, new)
  local follow = {}
  local last = vim.api.nvim_buf_line_count(buf)
  for _, win in ipairs(vim.fn.win_findbuf(buf)) do
    if vim.api.nvim_win_get_cursor(win)[1] >= last then
      table.insert(follow, win)
    end
  end
  vim.bo[buf].modifiable = true
  vim.api.nvim_buf_set_lines(buf, first, -1, false, new)
  local extra = vim.api.nvim_buf_line_count(buf) - config().log_lines
  if extra > 0 then
    vim.api.nvim_buf_set_lines(buf, 0, extra, false, {})
  end
  vim.bo[buf].modifiable = false
  for _, win in ipairs(follow) do
    vim.api.nvim_win_set_cursor(win, { vim.api.nvim_buf_line_count(buf), 0 })
  end
end

function M.log(text)
  local new = vim.split(text, "\n", { plain = true })
  local empty = #log == 0
  vim.list_extend(log, new)
  while #log > config().log_lines do
    table.remove(log, 1)
  end
  if log_buf and vim.api.nvim_buf_is_loaded(log_buf) then
    append(log_buf, empty and 0 or -1, new)
  end
end

function M.log_buffer()
  if log_buf and vim.api.nvim_buf_is_loaded(log_buf) then
    return log_buf
  end
  if log_buf and vim.api.nvim_buf_is_valid(log_buf) then
    vim.api.nvim_buf_delete(log_buf, { force = true })
  end
  log_buf = vim.api.nvim_create_buf(false, true)
  vim.api.nvim_buf_set_name(log_buf, "kun://log")
  vim.bo[log_buf].bufhidden = "hide"
  vim.bo[log_buf].filetype = "kunlog"
  append(log_buf, 0, log)
  return log_buf
end

-- Shows the log in a split below, keeping the cursor where it is.
function M.open_log(keep_focus)
  local buf = M.log_buffer()
  local wins = vim.fn.win_findbuf(buf)
  local from = vim.api.nvim_get_current_win()
  local win = wins[1]
  if not win then
    vim.cmd("botright 12split")
    win = vim.api.nvim_get_current_win()
    vim.api.nvim_win_set_buf(win, buf)
    vim.wo[win].wrap = false
    vim.api.nvim_win_set_cursor(win, { vim.api.nvim_buf_line_count(buf), 0 })
  end
  vim.api.nvim_set_current_win(keep_focus and from or win)
end

return M
