# Claude Code adapter

`plugin/` is the Claude Code plugin that `zt start` writes to
`<worktree>/.zentri/claude-code/` (ADR-0007 section 8). It is embedded in the
`zentri` binary. The only value filled in is the path of that binary.

| File | What it does |
| --- | --- |
| `.claude-plugin/plugin.json` | Names the plugin `zentri`. |
| `.mcp.json` | Runs `zentri mcp`, the stdio shim to the coordinator's `/mcp`, and forwards the session's `ZENTRI_*` variables. |
| `hooks/hooks.json` | `PreToolUse` on `Edit\|Write\|NotebookEdit` claims the file first and blocks the edit when the hook fails (`onFailure: "block"`). `PostToolUse` on `Bash` reports changed files another session holds. `SessionStart` and `UserPromptSubmit` pass on notices. |
| `skills/zentri/SKILL.md` | Tells the model what claims, denials, and notices mean. |
| `settings.json` | Allows the plugin's MCP tools, `mcp__plugin_zentri_zentri__*`. |

The launcher runs:

```sh
claude --plugin-dir <worktree>/.zentri/claude-code \
  --settings <worktree>/.zentri/claude-code/settings.json "<prompt>"
```

It refuses Claude Code before 2.1.295, which lacks `onFailure`. No kit file
holds the session token. `zentri` reads it from the file that
`ZENTRI_SESSION_TOKEN_FILE` names.
