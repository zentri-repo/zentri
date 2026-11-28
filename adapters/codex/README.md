# Codex adapter

`zentri.config.toml` is the Codex profile that `zt start` writes to
`$CODEX_HOME/zentri.config.toml` (default `~/.codex`) and selects with
`--profile zentri` (ADR-0007 section 8). It is embedded in the `zentri`
binary. The only value filled in is the path of that binary, so every session
shares the file, and `zt start` rewrites it only when its content changes.
Your login and your own `config.toml` stay as they are.

The profile holds:

- the stdio shim as `[mcp_servers.zentri]`, with `env_vars` for the session
  variables and `default_tools_approval_mode = "approve"`;
- `approval_policy = "on-request"`, `sandbox_mode = "workspace-write"`, and
  `network_access = true`, so the hooks can reach the coordinator;
- hooks: `PreToolUse` on `apply_patch` and `Bash` claims files before a patch,
  `PostToolUse` on `Bash` reports changed files another session holds, and
  `SessionStart` and `UserPromptSubmit` pass on notices.

The launcher runs:

```sh
codex --profile zentri \
  -c 'sandbox_workspace_write.writable_roots=["<git dir>","<common dir>"]' "<prompt>"
```

The writable roots let Codex commit from the worktree. Codex asks you to
trust new hooks. Trust the Zentri hooks once in `/hooks`. Zentri never passes
`--dangerously-bypass-hook-trust`.

`AGENTS.md` is an opt-in snippet for a repository's own `AGENTS.md`. The
launcher never writes it. The MCP server's instructions already carry the
rules.
