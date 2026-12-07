# Claude Code adapter

`plugin/` is the Claude Code plugin that `zt start` writes to
`<worktree>/.zentri/claude-code/` (ADR-0007 section 8). It is embedded in the
`zentri` binary. The only value filled in is the path of that binary.

| File | What it does |
| --- | --- |
| `.claude-plugin/plugin.json` | Names the plugin `zentri`. |
| `.mcp.json` | Runs `zentri mcp`, the stdio shim to the coordinator's `/mcp`, and forwards the session's `ZENTRI_*` variables. |
| `hooks/hooks.json` | `PreToolUse` on `Edit\|Write\|NotebookEdit` claims the file first and blocks the edit when the hook fails (`onFailure: "block"`). `PostToolUse` on `Bash` reports changed files another session holds. `SessionStart` and `UserPromptSubmit` pass on notices. `Stop` sends the tracked, uncommitted diff as a snapshot at the end of each turn. |
| `skills/zentri/SKILL.md` | Tells the model what claims, denials, and notices mean. |
| `skills/zentri-prd/SKILL.md` | The PRD template skill, `/zentri:zentri-prd`. Copied from `adapters/skills/` when the kit is written. |
| `skills/zentri-adr/SKILL.md` | The ADR template skill, `/zentri:zentri-adr`. Copied from `adapters/skills/` when the kit is written. |
| `skills/zentri-plan/SKILL.md`, `skills/zentri-implement/SKILL.md`, `skills/zentri-review/SKILL.md` | The workflow skills: plan and submit before the first edit, claim and commit each step, review the diff before `zt done --pr`. Copied from `adapters/skills/` when the kit is written. |
| `settings.json` | Allows the plugin's MCP tools, `mcp__plugin_zentri_zentri__*`. |

The five template skills have one source, `adapters/skills/`, shared by every
kit. A repository may replace one or add its own by committing
`zentri/skills/<name>/SKILL.md`; `zt start` puts the result in the local kit
and records its version on the session
([ADR-0023](../../docs/adr/0023-workflow-skills-and-retro.md)). A plugin's
skills live in its `skills/<name>/SKILL.md`, and the sandbox kit writes the
five template files, without overrides, to
`/etc/claude-code/.claude/skills/`, where Claude Code reads enterprise skills
on Linux
(<https://code.claude.com/docs/en/skills>, checked 2026-11-29).

The launcher runs:

```sh
claude --plugin-dir <worktree>/.zentri/claude-code \
  --settings <worktree>/.zentri/claude-code/settings.json "<prompt>"
```

It refuses Claude Code before 2.1.295, which lacks `onFailure`. No kit file
holds the session token. `zentri` reads it from the file that
`ZENTRI_SESSION_TOKEN_FILE` names.
