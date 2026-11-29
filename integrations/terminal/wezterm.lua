-- SPDX-License-Identifier: Apache-2.0
--
-- zt-paste for WezTerm. In your wezterm.lua:
--
--   local zt_paste = dofile('/path/to/zentri/integrations/terminal/wezterm.lua')
--   zt_paste.apply_to_config(config)
--
-- CTRL+SHIFT+ALT+V saves the clipboard image, runs `zt upload`, and types the
-- uploaded path into the pane. When the pane runs a tmux client, zt-paste
-- uploads to that client's tmux session and tmux passes the path on to its
-- active pane. On failure a notification shows zt-paste's error.
--
-- Options, all optional:
--   key, mods   the binding (default 'V', 'CTRL|SHIFT|ALT')
--   zt_paste    path to zt-paste, or zt-paste.ps1 on Windows (default: next to this file)
--   zt          path to zt, passed to zt-paste as ZT (Unix only; on Windows set ZT yourself)
--   tmux        tmux binary (default 'tmux')
--   path        PATH for zt-paste (default: WezTerm's PATH plus /opt/homebrew/bin and /usr/local/bin)
--   powershell  PowerShell binary on Windows (default 'powershell.exe')

local wezterm = require('wezterm')

local M = {}

local windows = wezterm.target_triple:find('windows') ~= nil
local here = debug.getinfo(1, 'S').source:match('^@(.*[/\\])') or ''

-- tmux_pane returns the active tmux pane of the tmux client running in pane,
-- matched by tty, or nil.
local function tmux_pane(pane, env, tmux)
  local tty = pane:get_tty_name()
  if not tty then
    return nil
  end
  local argv = { table.unpack(env) }
  for _, a in ipairs({ tmux, 'list-clients', '-F', '#{client_tty} #{pane_id}' }) do
    table.insert(argv, a)
  end
  local ok, out = wezterm.run_child_process(argv)
  if not ok then
    return nil
  end
  for line in out:gmatch('[^\n]+') do
    local client_tty, id = line:match('^(%S+) (%%%d+)$')
    if client_tty == tty then
      return id
    end
  end
  return nil
end

local function command(pane, opts)
  if windows then
    return {
      opts.powershell or 'powershell.exe',
      '-NoProfile',
      '-NonInteractive',
      '-ExecutionPolicy',
      'Bypass',
      '-File',
      opts.zt_paste or (here .. 'zt-paste.ps1'),
    }
  end
  local env = { '/usr/bin/env', 'PATH=' .. (opts.path or ((os.getenv('PATH') or '/usr/bin:/bin') .. ':/opt/homebrew/bin:/usr/local/bin')) }
  if opts.zt then
    table.insert(env, 'ZT=' .. opts.zt)
  end
  local argv = { table.unpack(env) }
  local id = tmux_pane(pane, env, opts.tmux or 'tmux')
  if id then
    table.insert(argv, 'TMUX_PANE=' .. id)
  end
  table.insert(argv, opts.zt_paste or (here .. 'zt-paste'))
  return argv
end

-- paste runs zt-paste and sends the path it prints to pane as plain text.
function M.paste(window, pane, opts)
  local ok, stdout, stderr = wezterm.run_child_process(command(pane, opts or {}))
  local path = (stdout or ''):gsub('[\r\n]+$', '')
  if ok and path ~= '' then
    pane:send_text(path)
    return
  end
  local msg = (stderr or ''):match('([^\r\n]+)[\r\n]*$') or 'zt-paste failed'
  wezterm.log_error(msg)
  window:toast_notification('zt-paste', (msg:gsub('^zt%-paste: ', '')), nil, 5000)
end

-- apply_to_config adds the key binding to config.keys.
function M.apply_to_config(config, opts)
  opts = opts or {}
  config.keys = config.keys or {}
  table.insert(config.keys, {
    key = opts.key or 'V',
    mods = opts.mods or 'CTRL|SHIFT|ALT',
    action = wezterm.action_callback(function(window, pane)
      M.paste(window, pane, opts)
    end),
  })
end

return M
