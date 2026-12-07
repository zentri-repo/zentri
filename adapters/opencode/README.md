# OpenCode adapter

For OpenCode V2 only (ADR-0007 section 8). `plugin/index.ts` is the plugin
that `zt start` writes to `<worktree>/.zentri/opencode/plugin/`. It is
embedded in the `zentri` binary. The only value filled in is the path of that
binary.

The launcher sets `OPENCODE_CONFIG_CONTENT` to:

```json
{
  "mcp": {"servers": {"zentri": {
    "type": "local",
    "command": ["<zentri>", "mcp"],
    "environment": {"ZENTRI_SERVER": "...", "ZENTRI_SESSION_ID": "...",
                    "ZENTRI_SESSION_TOKEN_FILE": "...", "ZENTRI_WORKTREE": "..."},
    "codemode": false
  }}},
  "plugins": ["<worktree>/.zentri/opencode/plugin"],
  "skills": ["<worktree>/.zentri/opencode/skills"],
  "permissions": [{"action": "zentri_*", "resource": "*", "effect": "allow"}]
}
```

and runs `opencode --standalone --prompt "<prompt>"`.

`<worktree>/.zentri/opencode/skills/` holds the template skills,
`zentri-prd`, `zentri-adr`, `zentri-plan`, `zentri-implement` and
`zentri-review`, each a `<name>/SKILL.md` copied from `adapters/skills/`,
with the repository's own `zentri/skills/<name>/SKILL.md` replacing or
adding to them ([ADR-0023](../../docs/adr/0023-workflow-skills-and-retro.md)).
OpenCode loads each folder that a config's `skills` list
names (`packages/core/src/config/plugin/skill.ts` at `v2.4.2`). The sandbox
kit writes the template skills, without overrides, to
`/etc/opencode/zentri/skills/` and names that
folder in `/etc/opencode/opencode.json`.

The plugin uses the `Plugin.define` form from `@opencode/plugin`. The
released OpenCode binary resolves that import to its own copy, so the plugin
directory needs no `node_modules`.

- `execute.before` on `edit`, `write`, and `patch` runs
  `zentri hook opencode pre-edit` and rejects the call when Zentri denies it,
  fails, or does not answer.
- `execute.after` on `shell` runs `post-shell` and never throws.
- The session `context` hook runs `session-start` once, then `prompt` at most
  every 15 s, and adds notices to the system prompt.

No kit file holds the session token. `zentri` reads it from the file that
`ZENTRI_SESSION_TOKEN_FILE` names.
