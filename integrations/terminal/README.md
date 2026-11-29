# Terminal kit

One key pastes a clipboard image into a running agent session. It saves the
image to a private temp file, runs `zt upload` to copy it into the session's
`.zentri/uploads/`, and types the uploaded path into the pane, where the
agent can read it (ADR-0007 section 13). Git never tracks an upload.

The kit is opt-in. `zt` installs none of it. Copy or link the files you want.

| File | What it does |
| --- | --- |
| `zt-paste` | The macOS and Linux script (POSIX `sh`). Prints the uploaded path. |
| `zt-paste.ps1` | The Windows script, for Windows PowerShell 5.1 and PowerShell 7. |
| `tmux.conf` | Binds `prefix C-v` in tmux 3.2 or later. |
| `wezterm.lua` | Binds `CTRL+SHIFT+ALT+V` in WezTerm, inside or outside tmux. |
| `test.sh` | Smoke test with stub tools. Touches no clipboard, tmux server, or network. |

## Which session

`zt-paste` uploads to the session in the tmux environment of the pane it
pastes into. `zt start` sets `ZENTRI_SESSION_ID` there. When that finds
nothing, it uses `$ZENTRI_SESSION_ID`, and without that `zt upload` picks the
only live session or fails. Set `ZT` to the path of `zt` when it is not on `PATH`.

## Clipboard tools

| OS | Needs |
| --- | --- |
| macOS | `osascript`, which ships with macOS. PNG and TIFF images both work. |
| Linux, Wayland | `wl-paste` from `wl-clipboard`. |
| Linux, X11 | `xclip`. |
| Windows | Nothing extra. |

On Linux, `zt-paste` uses `wl-paste` when `WAYLAND_DISPLAY` is set and
`wl-paste` is installed, and `xclip` otherwise. The clipboard must offer
`image/png`. Run `zt-paste` on the machine that holds both the clipboard and
the session. Over SSH it cannot see your local clipboard.

## tmux

Put `zt-paste` on the tmux server's `PATH`, then source the snippet from
`~/.tmux.conf`:

```sh
ln -s "$PWD/integrations/terminal/zt-paste" ~/.local/bin/zt-paste
echo "source-file $PWD/integrations/terminal/tmux.conf" >> ~/.tmux.conf
tmux source-file ~/.tmux.conf
```

Or name the script directly, before the `source-file` line:

```tmux
set-option -g @zt_paste /path/to/zentri/integrations/terminal/zt-paste
```

`prefix C-v` is free in tmux's default key table. Because it sits behind the
prefix, the agent still receives a bare `C-v`. The binding runs `zt-paste` in
the background for the current pane and types the path with `send-keys -l`,
so nothing in it is read as a key name.

## WezTerm

In `~/.wezterm.lua` (or `~/.config/wezterm/wezterm.lua`):

```lua
local wezterm = require('wezterm')
local config = wezterm.config_builder()
local zt_paste = dofile('/path/to/zentri/integrations/terminal/wezterm.lua')
zt_paste.apply_to_config(config, { zt = '/path/to/zentri/bin/zt' })
return config
```

`CTRL+SHIFT+ALT+V` is not a WezTerm default, and it leaves `CTRL+SHIFT+V` and
`SUPER+V`, the normal paste, alone. Pass `key` and `mods` to choose another.
The module runs `zt-paste` from its own directory. On macOS, WezTerm started
from the Dock has a short `PATH`, so pass `zt`, or `path`, when `zt` lives
outside `/opt/homebrew/bin` and `/usr/local/bin`.

When the pane runs a tmux client, the module finds that client by its tty and
uploads to its session. It sends the path to the pane as plain text, and tmux
passes it on to its active pane.

On Windows the module runs `zt-paste.ps1` with `powershell.exe -File`. Pass
`powershell = 'pwsh.exe'` to use PowerShell 7, and set `ZT` as a user
environment variable if `zt` is not on `PATH`.

## When it fails

Nothing is typed into the pane. `zt-paste` exits 1 and prints one line on
stderr, which tmux shows in the status line for five seconds and WezTerm
shows as a notification:

| Line | Cause |
| --- | --- |
| `zt-paste: no image on the clipboard` | The clipboard holds text or nothing. |
| `zt-paste: zt not found; put zt on PATH or set ZT to its path` | `zt` is missing. |
| `zt-paste: osascript not found` | macOS without `osascript`. |
| `zt-paste: no clipboard tool: install wl-clipboard (Wayland) or xclip (X11)` | Linux without either tool. |
| `zt-paste: no display: DISPLAY is unset (tmux keeps the environment it started with)` | The tmux server started without X11. |
| `zt-paste: zt upload failed: <reason>` | `zt upload` refused, for example with no live session or more than one. |
| `zt-paste: zt upload printed no absolute path` | `zt upload` printed something other than a path. |

The temp file is created in a `0700` directory with mode `0600`, under
`%TEMP%` on Windows, and is removed whether the upload works or not.
`zt-paste` never runs clipboard data through the shell.

## Test

```sh
sh integrations/terminal/test.sh
```
