# 0007. MCP server and agent adapters

- Status: Accepted in part. Slice 1 built sections 1 to 3, 5, 6, 8, and 9, and parts of 4 and 7, as amended in [Slice 1 as built](#slice-1-as-built). Sections 10 to 13 and the rest of 4, 7, and 9 are still Proposed.
- Date: 2026-11-28
- Deciders: owner

## Context

M3 connects agents to the coordinator. An agent must hold a claim before it edits a file. It must hear about conflicts and overlaps while it works. Its session token must not leak into the repo, argv, or shell history. Claude Code, Codex, and OpenCode get kits. Any other MCP client gets a generic one.

**What exists.** M1 and M2 ship REST routes for claims, heartbeats, and notices, session tokens with fixed scopes (ADR-0003), and the `local-dev` launcher. That launcher writes the session token to a `0600` file outside the worktree and passes only the path, in `ZENTRI_SESSION_TOKEN_FILE`. It refuses a token anywhere in the launch spec. It runs `zentri heartbeat` beside the agent. ADR-0001 promises static binaries, and `.goreleaser.yaml` and the server image both build with `CGO_ENABLED=0`.

**What the current docs say.** Every fact below was checked on 2026-11-28. See [Versions targeted](#versions-targeted).

- MCP 2026-07-28 removed protocol sessions, `Mcp-Session-Id`, and the initialize handshake. The spec's "session handling" now means none.
- MCP authorization is optional. When a server supports it over HTTP, it must use OAuth with RFC 9728 metadata. The spec does not cover static API keys.
- All three agents have a hook that runs before a tool call and can block it. They fail differently. Claude Code and Codex let the call through when a hook errors or times out. Claude Code's `"onFailure": "block"` turns that into a block. An OpenCode plugin that throws rejects the call.
- Neither agent hook sees what a shell command will write.
- The official tree-sitter Go bindings need cgo. The only pure-Go tree-sitter that is maintained is `gotreesitter`, which is pre-1.0.

## Decision

Slice 1 changed parts of this decision. [Slice 1 as built](#slice-1-as-built) lists each change, and it describes the code where the two differ.

### 1. One MCP endpoint, as a thin adapter

1. The coordinator serves MCP at `POST /mcp` with go-sdk v1.8.0 `mcp.NewStreamableHTTPHandler`, using `Stateless: true` and `JSONResponse: true`. The SDK accepts 2026-07-28 over HTTP only in stateless mode. The same handler still serves 2025-11-25 and older clients. There is no session ID, no SSE stream, and no request from server to client. `GET` and `DELETE` return 405.
2. `auth.RequireBearerToken` guards the handler. Its verifier is the existing token lookup, and it accepts only session tokens. Any other token gets 401. This is a static bearer, not the OAuth flow. Authorization is optional in the spec, so M3 publishes no RFC 9728 metadata.
3. `http.NewCrossOriginProtection()` wraps the handler, which meets the spec's Origin rule. A cross-site browser request gets 403. Agents send no `Origin`, so they pass (inferred from the `net/http` docs, to be covered by a test).
4. Each tool names one `auth.Action` and calls the same service function as its REST route. The MCP package holds no business logic. A test fails when a tool names an action that is missing from the `authorize()` table.
5. `ServerOptions.Instructions` stays under 512 characters and makes sense on its own, because Codex keeps only the first 512. It says that hooks claim edits, what a denial means, and that notices arrive at the end of tool results.
6. A request body may be at most 1 MiB, the REST limit (`MaxBodyBytes`). A tool result may be at most 32 KiB, digest included. OpenCode cuts tool output at 50 KiB and Claude Code at 25,000 tokens.

### 2. The stdio shim is what every kit uses

`zentri mcp` is an MCP server on stdio and an MCP client of `/mcp`, both built from the Go SDK. At start it lists the coordinator's tools and serves the same list. It forwards each call unchanged. Each side negotiates its own protocol revision, so the agent's MCP client version does not matter. We could not verify which revision each agent speaks. If the coordinator does not answer within 5 s at start, the shim exits non-zero and the agent shows the server as failed. Edits stay blocked in that state (section 6). Direct HTTP is documented in `adapters/generic-mcp` for other clients.

### 3. How the session token reaches the agent

1. The `zentri` binary is the only thing that reads the token. It uses `ZENTRI_SESSION_TOKEN` when that is set, and otherwise the file that `ZENTRI_SESSION_TOKEN_FILE` names. The shim, the hooks, and the pre-commit hook all run that binary.
2. Kit configs carry no secret. They launch `zentri mcp` and `zentri hook ...` and forward the non-secret `ZENTRI_*` variables. Codex forwards to a stdio server only the variables listed in `env_vars`, so the Codex kit lists them.
3. The token never lands in the repo, argv, shell history, or an agent config file. The agent can still read the file, because it runs as the same user. The defense is the token's scope and lifetime (ADR-0003), not secrecy from the agent.
4. A refresh keeps the token value, so a running shim never needs a new one.
5. ADR-0004 passes the token to OpenShell with `--env`. Every command the agent runs inherits that variable. This ADR proposes that M4 upload a token file outside `/workspace` and pass only its path.

### 4. Tools

| Tool | Input | Action | Hints |
| --- | --- | --- | --- |
| `zentri_claim_file` | `paths[]`, at most 50 | `claims.create` | idempotent |
| `zentri_release_file` | `paths[]` | `claims.release` | idempotent, not destructive |
| `zentri_heartbeat` | `activity`, at most 120 characters | `sessions.heartbeat` | idempotent |
| `zentri_check_inbox` | `limit`, at most 20 | `notices.list`, `notices.ack` | |
| `zentri_submit_plan` | `summary` up to 2 KiB, up to 30 `steps[]`, 200 `files[]`, and 100 `symbols[]` | `plans.submit` (new) | |
| `zentri_list_active_sessions` | none | `sessions.list`, Summary grant | read-only |
| `zentri_get_session_diff` | `session_id`, optional `path` and `offset` | `session_diff.read` (new) | read-only |
| `zentri_post_note` | `text` up to 1 KiB, plus `paths[]` or `session_id` | `notes.post` (new) | |
| `zentri_context` | none | `sessions.read`, `claims.list`, `sessions.list` | read-only |

- Every tool sets `openWorldHint: false`. The new actions use existing scopes, so tokens already issued keep working. `plans.submit` and `snapshots.create` (section 9) need `plan:own`. `session_diff.read` needs `diff:read` and the same project, or the viewer role. `notes.post` needs `notes:post`.
- `zentri_get_session_diff` always returns numstat and symbols. It returns the patch in slices of at most 24 KiB, chosen by `path` and `offset`. It reads the session's latest snapshot (section 9).
- `zentri_post_note` goes to `session_id`, or else to the active sessions whose claims, plan files, or snapshot paths cover `paths`. A session may post 10 notes a minute.
- `zentri_context` returns the session, the intent summary, its own claims and plan, up to 10 other active sessions, and the rules, in at most 4 KiB.
- **M3 omits `zentri_ask`, `zentri_search_decisions`, `zentri_propose_decision`, and `zentri_update_prd`. It does not ship stubs.** A stub costs schema tokens in every session. A model that sees a tool calls it and wastes a turn on "not yet". M5 adds the tools, and clients pick them up the next time they list tools.

### 5. Hooks claim before every edit

1. **The pre-edit hook claims the file for the agent.** It does not check for a claim the agent made earlier. That keeps the spec's guarantee of a claim before every edit, with no extra model round trip. `zentri_claim_file` stays for agents without hooks and for claiming a set of files up front.
2. One handler, `zentri hook <agent> <event>`, reads the agent's JSON on stdin and finds the paths. It resolves them against the worktree with `pkg/paths`, calls `POST /v1/sessions/{id}/claims`, and prints the decision in that agent's format. It reads paths from these fields.
   - Claude Code reports `file_path` for `Edit` and `Write`, and `notebook_path` for `NotebookEdit`. It has no `MultiEdit` tool.
   - OpenCode reports `path` for `edit` and `write`.
   - Codex `apply_patch` and OpenCode `patch` send patch text. The handler reads its `*** Add File:`, `*** Update File:`, `*** Delete File:`, and `*** Move to:` lines, with one parser for both tools. A rename claims both paths (ADR-0005).
3. Paths outside the worktree, and paths under `.zentri/`, pass without a claim.
4. A grant prints no permission decision, so the user's own permission rules still apply. A Claude Code `allow` would skip the user's prompt. A denial names the holder and its intent, and tells the agent not to write the file another way.
5. Enforcement differs by agent.

   | Agent | Before an edit | When the hook fails | Coordinator down | After a shell command |
   | --- | --- | --- | --- | --- |
   | Claude Code | `PreToolUse`, matcher `Edit\|Write\|NotebookEdit`, command hook, `"onFailure": "block"` | Blocks | Blocks (section 6) | `PostToolUse` on `Bash` |
   | Codex | `PreToolUse`, matcher `^apply_patch$` (the docs say it also matches the `Edit` and `Write` aliases) | Lets the edit through. The handler always answers itself (section 6). | Blocks | `PostToolUse` on `Bash` |
   | OpenCode | V2 plugin, `ctx.tool.hook("execute.before")`, throws on a denial | Blocks, because a throw rejects the call | Blocks | `execute.after` on the shell tool |
   | Generic MCP | None. The instructions ask the agent to call `zentri_claim_file`. | Not applicable | Not applicable | None |

6. **Shell writes are detected, not prevented.** After each shell call, `zentri hook <agent> post-shell` runs `git status --porcelain` and claims every changed path. When another session holds one of those paths, it writes `unclaimed_edit` to both sessions and tells the agent to revert the file.
7. **This ADR amends ADR-0005, decision 6.** A claim request for paths the session already holds counts as a renewal. Renewals do not count toward the limit of 60 requests a minute. The hook calls on every edit, and an agent can edit one file more than 60 times in a minute.

### 6. When the coordinator is unreachable

1. **Pre-edit hooks fail closed, for every agent that has one.** The handler retries for up to 8 s. Then it denies with "Zentri coordinator unreachable. Wait and retry this edit. Do not write the file another way." Claims are what Zentri sells. An unclaimed write during an outage is exactly the collision Zentri exists to prevent.
2. The handler always prints a decision and exits 0 before its own 10 s deadline. The kit sets the hook timeout to 30 s. This matters for Codex, which lets the edit through when a hook errors or times out. What remains open is a missing or crashing binary.
3. The post-shell hook and the pre-commit hook fail open. They report after the fact, and the next run reports the full state.
4. **This ADR also amends ADR-0005's sweeper.** Staleness counts from the later of the last heartbeat and the coordinator's start time. Today, after an outage of more than 10 minutes, the restart would abandon every session and revoke every token.
5. M3 adds no local claim cache. Slice 1 adds a per-project switch to fail open, `edits_fail_open`, as an owner default (see [Slice 1 as built](#slice-1-as-built)).

### 7. Notices without flooding

1. A migration adds `delivered_at`, `dedup_key`, and `count` to `notices`, and a unique index on the recipient and `dedup_key` over unacked rows. A repeat of the same conflict raises `count` and keeps one row.
2. A Go registry maps each kind to a priority and a one-line renderer. M3 adds `unclaimed_edit`, `overlap_plan`, `overlap_symbol`, `symbol_near_duplicate`, `note`, and the user kind `intent_unblocked`. A test checks the registry against the `CHECK` list, as ADR-0005 does for every enum.
3. **The digest.** Every MCP result, every claim response, and every hook call that reaches the coordinator carries a digest of undelivered notices. It shows the 3 highest-priority items, one line each of at most 160 characters, and then "N more. Call zentri_check_inbox." It marks those 3 items delivered. When nothing is undelivered, the digest is empty and adds no text.
4. In an MCP result, the digest is a second text block after the result. Claude Code and Codex hooks return it as `additionalContext`. Claude Code caps that at 10,000 characters. Codex moves anything over about 2,500 tokens to a file. The digest stays far under both limits. The OpenCode plugin pushes it through `ctx.session.hook("context")`.
5. The Claude Code and Codex kits also ask for the digest on `SessionStart` and `UserPromptSubmit`, so an agent that is only reading still hears about conflicts.
6. `zentri_check_inbox` returns up to 20 full notices and acks them. An unacked notice stays listed there.

### 8. Kits

1. Kits are embedded in the `zentri` binary, so a kit always matches the CLI. The launcher writes them into `<worktree>/.zentri/` at launch. `.zentri/.gitignore` contains `*`, so the directory ignores itself and the repo's `.gitignore` is never touched. No kit file goes in a tracked path such as `.claude/`, `.codex/`, or `AGENTS.md`.
2. Each agent is wired as follows.

   | Agent | Local-dev wiring | M4 sandbox |
   | --- | --- | --- |
   | Claude Code | `claude --plugin-dir .zentri/claude-code --settings .zentri/claude-code/settings.json`. The plugin holds `hooks/hooks.json`, `.mcp.json` (the shim), and `skills/zentri/SKILL.md`. The settings allow `mcp__plugin_zentri_zentri`. The launcher refuses versions before 2.1.295, which lack `onFailure`. | Managed settings in the image, with `allowManagedHooksOnly` |
   | Codex | The launcher writes `$CODEX_HOME/zentri.config.toml` and runs `codex --profile zentri`. The file holds the shim as `[mcp_servers.zentri]` with `env_vars` and `default_tools_approval_mode = "approve"`, and the hooks as inline `[[hooks.PreToolUse]]` and `[[hooks.PostToolUse]]`. The user keeps their login and own config. The file names no session or path, so every session shares it and the launcher rewrites it only when its content changes. Per-session values go on the command line with `--config`. Hook trust is stored per definition hash, so the user trusts the Zentri hooks once per machine (inferred). That hooks load from a profile file is also inferred, and the kit's end-to-end test checks it. If they do not, the launcher writes them to `$CODEX_HOME/hooks.json`, and the handler does nothing when `ZENTRI_SESSION_ID` is unset. | Managed hooks in `/etc/codex/requirements.toml` with `allow_managed_hooks_only` |
   | OpenCode | The launcher sets `OPENCODE_CONFIG_CONTENT` to a config with the shim under `mcp.servers.zentri`, `"codemode": false` so the model sees the tools directly, the plugin `.zentri/opencode/zentri.ts`, and permissions that allow the `zentri_*` tools. The plugin uses the V2 `Plugin.define` form only. | System config in `/etc/opencode` |
   | Generic MCP | Docs with a stdio snippet and a direct HTTP snippet that reads the token from the environment | Same |

3. **The Codex local-dev policy** is `approval_policy = "on-request"` and `sandbox_mode = "workspace-write"`. `writable_roots` adds the worktree's git dir and common dir, passed with `--config` because they differ per session, and `network_access = true`. Without those, commits fail and the hooks cannot reach the coordinator (inferred from the sandbox docs, to be checked in the kit's end-to-end test). Inside OpenShell (M4), Codex runs `danger-full-access` with `approval_policy = "never"`, because OpenShell enforces the limits. The kit never uses `"untrusted"`, which Codex retired.
4. The Codex `AGENTS.md` is an opt-in snippet in `adapters/codex/`. The launcher does not write it. An `AGENTS.override.md` would hide the repo's own `AGENTS.md`. The rules reach Codex through the MCP instructions instead.
5. The Claude Code kit ships one skill, `zentri`. It covers plans, notices, and denials. The PRD and ADR template skills ship in M5 with the tools they call.
6. In the sandbox, `/etc` is read-only to the agent, which runs as non-root, so the agent cannot remove its hooks. In local-dev it can, and `local-dev` is already marked insecure.

### 9. Git pre-commit hook

1. The launcher sets `GIT_CONFIG_COUNT=1`, `GIT_CONFIG_KEY_0=core.hooksPath`, and `GIT_CONFIG_VALUE_0=<worktree>/.zentri/git-hooks` in the agent's environment. This was measured with git 2.50.1. In a linked worktree, it overrides a `core.hooksPath` set in the repo config. Repo config and `.git/hooks` stay untouched. All worktrees of a repo share `.git/hooks`, so a hook there would also run in the user's own checkout.
2. The Zentri hook first runs the hook the repo would have run. The override hides the repo's own `core.hooksPath`, so the launcher reads it before launch and records it in `.zentri/session.json`, with the session's base commit. When it is unset, the hook runs `$(git rev-parse --git-common-dir)/hooks/pre-commit`. Husky and similar setups keep working.
3. Then it claims every staged path. It fails the commit only when another session holds one of them. It posts a snapshot to `POST /v1/sessions/{id}/snapshots` with the `--numstat` and the patch against the base commit, plus the symbols from section 10. The body stays within the REST limit of 1 MiB. Symbols go first, and the patch gets what remains, up to 512 KiB, marked truncated when cut. The snapshot is cumulative, so after a failed post the next one resends everything. Slice 1 warns instead of failing and posts no snapshot (see [Slice 1 as built](#slice-1-as-built)).
4. It has a 5 s deadline and then fails open. `--no-verify` skips it. The GitHub check in M4 is the real gate.

### 10. Symbol index and overlap

1. **Parsing runs in the `zentri` binary inside the session, during pre-commit. The coordinator never parses code.** The coordinator lacks the files, since it gets only a capped patch. Parsing untrusted input in the shared process would put every project at risk. The server image also stays small.
2. **Parsers.** TS, TSX, JS, and Python use gotreesitter v0.58.0, which is pure Go. It is built with `grammar_subset` tags for those four grammars and `gotreesitter_no_copyleft`. Go uses the standard library's `go/parser`. A regex fallback covers SQL, route tables, other languages, and any file the parser rejects or that is larger than 1 MiB. Releases keep `CGO_ENABLED=0`. Golden tests in `pkg/symbols/testdata` pin the output. Record types live in `pkg/symbols` and the parsers in `pkg/symbols/parse`, so the server never links a grammar.
3. Only symbols the session added or changed count. The binary parses each changed file at the base commit and at the staged version, and keeps the difference.
4. The indexer looks for these kinds of public symbol.

   | Kind | Go | TS and JS | Python | Other files |
   | --- | --- | --- | --- | --- |
   | `func` | Exported top-level functions and methods | `export`ed functions, `export default` | Top-level `def` without a leading `_`, or listed in `__all__` | |
   | `type` | Exported types | Exported `interface`, `type`, `class`, `enum` | Top-level `class` without a leading `_` | |
   | `component` | | An exported, capitalized function or const in a `.tsx` or `.jsx` file | | |
   | `route` | `HandleFunc` and `Handle` patterns, by regex | `app.get(...)`-style calls, and Next.js `app/**/route.ts` and `pages/api/**` paths | `@app.get(...)`-style and `@router.post(...)`-style decorators | |
   | `table`, `migration` | | | | `CREATE TABLE` and `ALTER TABLE` in `.sql`, and migration file names |

5. Each symbol record is `{kind, name, normalized, path, lang, signature, doc}`. A signature may be up to 200 characters and a doc up to 300. The normalized name splits camelCase and snake_case into lowercase words joined by `_`. A route normalizes to its method and path, with each parameter written as `{}`. A snapshot holds at most 1,000 records. The server rejects any record that does not fit the schema, with 422.
6. Storage is `session_snapshots` and `session_symbols`. Both are insert-only, because `zentri_app` has no `DELETE`. Overlap queries read the latest snapshot of each active session.
7. The server matches after each snapshot and each plan.
   - The same `(kind, normalized)` in another active session of the project raises `overlap_symbol` for both sessions.
   - A `pg_trgm` similarity of at least 0.6 on `normalized`, within one kind, raises `symbol_near_duplicate`.
   - Doc text is compared with cosine against the project's `partial_cosine`, and raises `symbol_near_duplicate` when it passes. It runs only with a semantic embedder, and the existing background job embeds the docs. It is off with `hash`, which catches only near-identical text.
   - The 0.6 is a guess. No labeled set exists, so these notices stay low priority until one does.

### 11. Plans

`zentri_submit_plan` stores `{summary, steps, files, symbols}` as an insert-only row, and the latest row per session is the current plan. It returns overlaps in its result and writes `overlap_plan` to the other sessions. Three things count as an overlap.

- A planned file that another session claims or plans. A path matches exactly. An entry that ends in `/` matches as a prefix.
- A planned symbol that matches another plan or snapshot, under the rules in section 10.
- A summary whose cosine against another active plan reaches `partial_cosine`, when the embedder answers within its timeout. If it does not, the result says this check was skipped.

A plan does not claim files. Claims come from edits.

### 12. Queued intents

When the intent a queued intent waits on ends, the coordinator writes `intent_unblocked` to the queued intent's owner. `zt ls` shows it. `zt start --queued <intent>` starts it, through the usual session creation. Starting it automatically would need a process on the owner's machine that the coordinator can reach, and M3 has none.

### 13. `zt upload` and the terminal kit

1. `zt upload <file> [--session ID]` copies a file into the session's `.zentri/uploads/` and prints the path to paste into the agent. In local-dev, the copy goes into the worktree. In M4, `openshell sandbox upload` puts it in `/workspace/.zentri/uploads/`. The limit is 50 MiB. Git never tracks an upload, because `.zentri/` ignores itself. The session defaults to `$ZENTRI_SESSION_ID`, then to the only live session.
2. `adapters/terminal/` ships `wezterm.lua`, `tmux.conf`, `zt-paste` (macOS via `osascript`, Linux via `wl-paste` or `xclip`), and `zt-paste.ps1` for Windows. One key binding saves the clipboard image to a temp file, runs `zt upload`, and types the path into the pane. `zt-paste` reads the session ID from the tmux session's environment. The kit is opt-in, and `zt` installs none of it.

### Versions targeted

Checked on 2026-11-28 unless a row says otherwise. Slice 1 re-checked each agent row.

| Component | Version or shape | Source |
| --- | --- | --- |
| MCP specification | 2026-07-28 is current. The previous revision is 2025-11-25. It removes sessions and initialize. It adds `server/discover` and the `_meta` protocol version. Streamable HTTP is one POST endpoint with `MCP-Protocol-Version`, `Mcp-Method`, and `Mcp-Name` headers. An invalid `Origin` gets 403. | [changelog](https://modelcontextprotocol.io/specification/2026-07-28/changelog), [Streamable HTTP](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http), [tools](https://modelcontextprotocol.io/specification/2026-07-28/server/tools) |
| MCP authorization | Optional. When supported over HTTP, OAuth with RFC 9728 metadata. A stdio server takes credentials from the environment. | [authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) |
| `github.com/modelcontextprotocol/go-sdk` | v1.8.0 (2026-09-14), stable with a semver promise. v1.9.0-pre.1 exists and is not targeted. 2026-07-28 over HTTP needs `Stateless: true`. Provides `auth.RequireBearerToken`. Needs `go 1.26.0`, and its dependencies are pure Go. Slice 1 found that v1.8.0 panics when a call's `arguments` are `null` and the input schema sets a `default`, so no Zentri schema sets one. | [releases](https://github.com/modelcontextprotocol/go-sdk/releases), [package docs](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp) |
| Claude Code | 2.1.332 (2026-11-25). `onFailure` needs 2.1.295. Exit 2 blocks. Other failures let the call through. `additionalContext` is capped at 10,000 characters. A plugin's MCP tools are named `mcp__plugin_<plugin>_<server>__<tool>`. Re-checked for slice 1 on 2026-11-28. `claude plugin validate --strict` accepts the kit the launcher writes. | [hooks](https://code.claude.com/docs/en/hooks), [MCP](https://code.claude.com/docs/en/mcp), [plugins reference](https://code.claude.com/docs/en/plugins-reference), [permissions](https://code.claude.com/docs/en/permissions), [settings](https://code.claude.com/docs/en/settings), [skills](https://code.claude.com/docs/en/skills), `claude --help` |
| Codex CLI | 0.172.0 (2026-11-24). Streamable HTTP and stdio servers, with `env_vars` and `default_tools_approval_mode`. Hooks are stable and let the call through on failure. `apply_patch` hooks also match `Edit` and `Write`. `SessionStart`, `UserPromptSubmit`, `PreToolUse`, and `PostToolUse` accept `additionalContext`. Hook trust is recorded per definition hash. Profiles overlay `$CODEX_HOME/<name>.config.toml`, and `--config` overrides any key. `approval_policy = "untrusted"` is retired. Re-checked for slice 1 from source at `rust-v0.172.0`, commit `3d86e43b`. That hooks load from a profile file is still not verified, because no Codex binary ran. | [MCP](https://learn.chatgpt.com/docs/extend/mcp), [config reference](https://learn.chatgpt.com/docs/config-file/config-reference), [hooks](https://learn.chatgpt.com/docs/hooks), [sandboxing](https://learn.chatgpt.com/docs/sandboxing), [AGENTS.md](https://learn.chatgpt.com/docs/agent-configuration/agents-md), [releases](https://github.com/openai/codex/releases) |
| OpenCode | v2.4.2 (2026-11-26). The repo moved to `anomalyco/opencode`. MCP servers sit under `mcp.servers`, and Code Mode is the default. In a V2 plugin, `execute.before` rejects the call when it throws. The V1 line (v1.19.6) is not targeted. Re-checked for slice 1 from source at `v2.4.2`, commit `fc31a485`, published on npm as `@opencode/cli` and `@opencode/plugin`. A plugin is a directory. The docs describe `OPENCODE_CONFIG_CONTENT` only for V1, and the V2 source still reads it. Tools are named `<server>_<tool>`. `--standalone` goes with `--prompt`. | [docs](https://opencode.ai/docs/), [source](https://github.com/anomalyco/opencode) at `packages/core/src/plugin/hooks.ts`, `tool.ts`, `mcp/`, `config.ts` |
| `github.com/odvcencio/gotreesitter` | v0.58.0 (2026-11-20). Pure Go. Ships Go, JS, TS, TSX, and Python grammars. Build tags select a subset. By its own benchmarks, a full parse takes about 3 times as long as C. MIT. | [repo](https://github.com/odvcencio/gotreesitter), `docs/build-tags.md`, `docs/benchmarks.md` |
| `github.com/tree-sitter/go-tree-sitter` | v0.24.0 (2024-10-14). Needs cgo, and so do the grammar bindings. Rejected. | [tags](https://github.com/tree-sitter/go-tree-sitter/tags) |
| GoReleaser with cgo | Cross builds with cgo "won't work out of the box". | [cookbook](https://goreleaser.com/cookbooks/cgo-and-crosscompiling/) |
| git | 2.50.1. A `core.hooksPath` from `GIT_CONFIG_COUNT` overrides the repo config in a linked worktree. | Local test, 2026-11-28 |
| `pg_trgm` | A contrib extension. It is assumed to be in `pgvector/pgvector:pg16`. | Not checked. The first migration's integration test proves it. |

## Slice 1 as built

Slice 1 shipped on 2026-11-28. Where this section and the Decision differ, this section describes the code.

### What slice 1 built

- `POST /mcp` (section 1) serves seven tools. They are `zentri_claim_file`, `zentri_release_file`, `zentri_heartbeat`, `zentri_check_inbox`, `zentri_list_active_sessions`, `zentri_post_note`, and `zentri_context`. Each one goes through the same `authorize()` actions and service functions as its REST route.
- REST gains `POST /v1/sessions/{id}/notes`, `PATCH /v1/projects/{id}` for `edits_fail_open`, `already_edited` on claim requests, and a `digest` on claim, heartbeat, and note responses. Migration `00004_mcp_notices.sql` adds the notice columns from 7.1, the kinds `unclaimed_edit` and `note`, session `activity`, and the project switch.
- The digest (section 7) rides on every MCP result and every claim, heartbeat, and note response. `zentri_check_inbox` acks it.
- `zentri mcp` is the stdio shim (section 2). It reads the token from `ZENTRI_SESSION_TOKEN_FILE`.
- `zentri hook <agent> <event>` (sections 5 and 6) serves Claude Code, Codex, and OpenCode for `pre-edit`, `post-shell`, `session-start`, and `prompt`. `zentri hook git pre-commit` serves git.
- The kits under `adapters/` (section 8) are embedded in the binary. The launcher writes them into `<worktree>/.zentri/`, and the Codex profile into `$CODEX_HOME/zentri.config.toml`.
- The launcher writes all 21 client git hooks (section 9). Each runs the repo's own hook first. Only `pre-commit` adds a Zentri step.
- Both ADR-0005 amendments (5.7 and 6.4) are in place.
- A secret scanner redacts credentials from notes before they are stored (THREAT_MODEL T18).
- `scripts/e2e-m3.sh` runs two sessions through the real shim, the hooks from the written Claude Code kit, and `/mcp`. ben's pre-edit on a file ana holds is denied and names ana. When `claude` is installed, `claude plugin validate --strict` checks the written kit. No test runs an agent with a model, because tests never use the owner's agent credentials.

### Owner defaults applied

1. Edits fail closed when the coordinator is unreachable. A per-project `edits_fail_open` switch lets them through. This replaces 6.5.
2. The bearer is the static session token. There is no OAuth.
3. OpenCode is supported on V2 only.
4. Plans do not claim files.
5. The M5 tools are left out, with no stubs.

### Deviations

| Section | The ADR says | Slice 1 does | Why |
| --- | --- | --- | --- |
| 1.2 | `auth.RequireBearerToken` guards the handler. | The REST `authenticate`, rate limiter, and error writer guard it. | The SDK helper writes plain text, sends no realm and no 429, reads `time.Now` directly, and hides its context key. One auth path serves both REST and MCP. |
| 1.2 | Any token that is not a session token gets 401. | A missing or bad token gets 401 with `WWW-Authenticate`. A valid token that is not a session token gets 403. | The caller is known but not allowed, which is 403 everywhere else in the API. |
| 1.4 | Each tool names one `auth.Action`. | A tool may name several, as the table in section 4 already shows. `zentri_context` also needs `intents.read`. | It returns the intent summary. |
| 4 | `zentri_check_inbox` takes `limit`. | `limit` has no schema default. The handler defaults it to 20. | go-sdk v1.8.0 panics on `null` arguments when the schema sets a default. A test covers it. |
| 4 | `zentri_context` returns the session's plan. | It returns no plan. | Plans are slice 2. |
| 4 | A note goes to the sessions whose claims, plan files, or snapshot paths cover `paths`. | It goes to the sessions whose claims cover them. | Plans and snapshots are slice 2. |
| 4 | `zentri_list_active_sessions` lists the active sessions. | It leaves out the caller. | `zentri_context` already describes the caller. |
| 5.5 | The Codex pre-edit matcher is `^apply_patch$`. | It is `^(apply_patch\|Bash)$`. | A `Bash` call that carries a patch is claimed before it runs. Any other `Bash` call passes, and post-shell checks it. |
| 6.5 | There is no per-project switch. | `edits_fail_open` is set by a lead or above and copied into `.zentri/session.json` at launch. | Owner default. |
| 7.2 | M3 adds six kinds. | Slice 1 adds `unclaimed_edit` and `note`. | The others need plans, symbols, or queued intents. |
| 7.3 | The digest is up to 3 lines and a "more" line. | It starts with a `Zentri notices:` header line, and it also rides on error results. | The header tells the model the lines are notices, not tool output. A denied agent needs the digest most. |
| 7.6 | `zentri_check_inbox` returns up to 20 notices. | It returns them oldest first and sets `more` when it caps them. | An agent can drain a backlog in order. |
| 8.2 | Claude Code settings allow `mcp__plugin_zentri_zentri`. | They allow `mcp__plugin_zentri_zentri__*`. | The wildcard names every tool of the server. |
| 8.2 | The launcher refuses Claude Code before 2.1.295. | It checks `claude --version` at launch, after the intent is registered. A refused session is marked failed and its token file removed. | Starts that never launch an agent do not run `claude`. |
| 8.2 | The OpenCode plugin is `.zentri/opencode/zentri.ts`. | It is the directory `.zentri/opencode/plugin/`, with `index.ts`. OpenCode runs as `opencode --standalone --prompt "<prompt>"`. | OpenCode V2 loads a plugin from a directory. |
| 8.5 | The skill covers plans, notices, and denials. | It covers notices and denials. | Plans are slice 2. |
| 9.3 | A held staged path fails the commit, and the hook posts a snapshot. | A held staged path prints a warning, and the commit goes ahead. No snapshot is posted. | Owner brief. Snapshots are slice 2, and the M4 check is the gate. |

### Deferred to slice 2

- `zentri_submit_plan` and `zentri_get_session_diff`, with the actions `plans.submit`, `snapshots.create`, and `session_diff.read`.
- Plans (section 11) and snapshots, including the pre-commit snapshot upload (9.3).
- The symbol index, `pg_trgm`, and overlap (section 10), with the kinds `overlap_plan`, `overlap_symbol`, `symbol_near_duplicate`, and `intent_unblocked`.
- The secret scan for plans and diffs (T18).

Queued intents (section 12) and `zt upload` with the terminal kit (section 13) are in neither slice yet.

### Not yet verified

- Codex was not run. That hooks load from a profile, that hook trust is asked once per machine, and that `writable_roots` lets commits through all remain inferred.
- OpenCode was not run. A Node driver tests the plugin. Whether OpenCode's Node build resolves `@opencode/plugin` without `node_modules` is unchecked.
- The `tools/list` size (Consequences) is not measured.

## Consequences

- The CLI binary gets larger. gotreesitter's docs give "a few MB" per grammar subset. The first M3 PR measures this.
- gotreesitter is pre-1.0 and releases often. We pin it and rely on golden tests. The regex fallback keeps the index partly working if the parser breaks.
- During an outage, agents stop editing files they do not hold. This is visible and safe. The sweeper fix keeps a long outage from abandoning every session.
- Codex still lets edits through when the hook binary is missing or crashes. The post-shell sweep, the pre-commit claim, and the M4 check catch that afterwards.
- In local-dev, an agent can remove its own hooks. Managed config in the M4 images closes that.
- Interactive Claude Code asks the user to trust each new worktree before hooks run. Codex asks once per machine to trust the Zentri hook.
- The launcher writes one file, `$CODEX_HOME/zentri.config.toml`, into the user's Codex home. It applies only under `--profile zentri`.
- The 0.6 similarity threshold and plan-summary matching are not calibrated. They need a labeled set like the one in ADR-0006.
- Nine tool schemas cost context in every session. The first PR measures the `tools/list` size.
- We must build these:
  - migration 00004 (notice columns and kinds, plans, snapshots, symbols, `pg_trgm`, session activity, grants),
  - four `authorize()` actions,
  - the `zentri mcp`, `zentri hook`, and `zt upload` commands,
  - the kits under `adapters/`,
  - end-to-end tests for each agent that run a conflicting edit and expect a block.

## Alternatives considered

- **Direct Streamable HTTP from each agent, with the token in a header from an environment variable.** Rejected for the kits. Every command the agent runs would inherit the token. The agent's MCP revision would have to match the coordinator's, and we would maintain three header syntaxes. Kept for generic clients.
- **Stateful Streamable HTTP.** Rejected. 2026-07-28 removed sessions, and the SDK serves 2026-07-28 over HTTP only when stateless.
- **OAuth 2.1 for MCP.** Deferred. It needs an authorization server. Session tokens are already scoped to one session and short-lived, and the spec makes authorization optional.
- **M5 tools as stubs.** Rejected. See section 4.
- **A hook that only checks for an earlier claim.** Rejected. It costs a model round trip per edit, and a model that forgets to claim gets blocked for no reason.
- **Instructions alone, where a hook exists.** Rejected. Models skip instructions. Generic MCP clients get only this, and their claims are advisory.
- **Failing open when the coordinator is down.** Rejected as the default. It allows the very collision that claims prevent. A per-project switch can come later if outages prove common.
- **A local claim cache.** Rejected. Exempting renewals from the rate limit removes the main reason for one, and a cache adds state shared by parallel subagents.
- **cgo tree-sitter.** Rejected. It breaks `CGO_ENABLED=0`. Releases would need goreleaser-cross or zig, plus musl for a static Linux binary, and the bindings have had no tag since 2024-10.
- **esbuild metafile, goja, or gpython.** Rejected. esbuild exposes export names only. goja has no TypeScript. gpython targets Python 3.4.
- **tree-sitter compiled to Wasm and run on wazero.** Rejected. No maintained project exists, so we would own the runtime build and every grammar.
- **Parsing on the server.** Rejected. See section 10.
- **Kit files in tracked paths** (`.claude/`, `.codex/`, `AGENTS.md`). Rejected. They would show up in the session's diff, and `AGENTS.override.md` would hide the repo's own file.
- **The pre-commit hook in `.git/hooks`, or `extensions.worktreeConfig`.** Rejected. The first runs in every worktree of the repo. The second changes the repo's config.
- **Auto-starting queued intents from the coordinator.** Not possible in M3. The launcher runs on the owner's machine, and the coordinator cannot reach it.
