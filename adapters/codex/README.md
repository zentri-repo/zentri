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

## Template and workflow skills

The PRD and ADR template skills are `adapters/skills/zentri-prd/SKILL.md`
and `adapters/skills/zentri-adr/SKILL.md`. The workflow skills
(ADR-0023) are `adapters/skills/zentri-plan/SKILL.md`,
`adapters/skills/zentri-implement/SKILL.md` and
`adapters/skills/zentri-review/SKILL.md`. In a sandbox, the kit writes them
to `/etc/codex/skills/`, which Codex reads as admin skills because it sits
next to `/etc/codex/config.toml`.

On your machine, `zt start` installs no skills for Codex. Codex 0.172.0 has
no skills folder that belongs to a profile. It reads `.codex/skills` and
`.agents/skills` in the repository, `$CODEX_HOME/skills` (deprecated),
`~/.agents/skills`, and `/etc/codex/skills`
(`codex-rs/ext/skills/src/host_roots.rs` at `rust-v0.172.0`). Zentri never
writes into the repository (ADR-0007 section 8.1), and each of the others
reaches every Codex session, not only Zentri's. To use the skills anyway,
copy them once into your user skills folder:

```sh
mkdir -p ~/.agents/skills
cp -R adapters/skills/zentri-* ~/.agents/skills/
```

Without a checkout, `zentri kit render --target sandbox --agent codex --out
<dir>` writes the same folders under `<dir>/etc/codex/skills/`. Copy
those instead. Codex then lists the skills in every session, also in ones
Zentri did not start, where the Zentri tools do not exist.

Repo-local overrides in `zentri/skills/` do not reach a local Codex
session, and it records no skill version.
