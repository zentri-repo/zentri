# 0007. MCP server and agent adapters

- Status: Accepted. Slices 1 and 2 built it for M3, as amended in [Slice 1 as built](#slice-1-as-built) and [Slice 2 as built](#slice-2-as-built). M8 slice D built the doc-text signal of 10.7 differently, as [ADR-0017](0017-doc-text-near-duplicate-symbols.md) records. [ADR-0008](0008-sandbox-launcher-and-merge-check.md) built the M4 parts (3.5, the sandbox column of 8.2, and the OpenShell upload in 13.1).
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

Slices 1 and 2 changed parts of this decision. [Slice 1 as built](#slice-1-as-built) and [Slice 2 as built](#slice-2-as-built) list each change, and they describe the code where they differ from it.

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
3. Then it claims every staged path. It fails the commit only when another session holds one of them. It posts a snapshot to `POST /v1/sessions/{id}/snapshots` with the `--numstat` and the patch against the base commit, plus the symbols from section 10. The body stays within the REST limit of 1 MiB. Symbols go first, and the patch gets what remains, up to 512 KiB, marked truncated when cut. The snapshot is cumulative, so after a failed post the next one resends everything. Slice 1 warns instead of failing and posts no snapshot. Slice 2 posts the snapshot and still only warns (see [Slice 1 as built](#slice-1-as-built) and [Slice 2 as built](#slice-2-as-built)).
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
   - A `pg_trgm` similarity of at least 0.63 on `normalized`, within one kind, raises `symbol_near_duplicate`.
   - Doc text is compared with cosine against the project's `partial_cosine`, and raises `symbol_near_duplicate` when it passes. It runs only with a semantic embedder, and the existing background job embeds the docs. It is off with `hash`, which catches only near-identical text. Slice 2 does not build this.
   - The 0.63 was picked on 240 labeled name pairs and scored on 200 more, frozen before any tuning. On those 200 it reached precision 0.710 and recall 0.660. Name trigrams are a weak signal, so `symbol_near_duplicate` is the lowest-priority session notice. [Calibration](#calibration) has the method and the misses.

### 11. Plans

`zentri_submit_plan` stores `{summary, steps, files, symbols}` as an insert-only row, and the latest row per session is the current plan. It returns overlaps in its result and writes `overlap_plan` to the other sessions. Three things count as an overlap.

- A planned file that another session claims or plans. A path matches exactly. An entry that ends in `/` matches as a prefix.
- A planned symbol that matches another plan or snapshot, under the rules in section 10.
- A summary whose cosine against another active plan reaches `partial_cosine`, when the embedder answers within its timeout. If it does not, the result says this check was skipped.

A plan does not claim files. Claims come from edits.

### 12. Queued intents

When the intent a queued intent waits on ends, the coordinator writes `intent_unblocked` to the queued intent's owner. `zt ls` shows it. `zt start --queued <intent>` starts it, through the usual session creation. Starting it automatically would need a process on the owner's machine that the coordinator can reach, and M3 has none. Slice 2 built this with a start route of its own (see [Slice 2 as built](#slice-2-as-built)).

### 13. `zt upload` and the terminal kit

1. `zt upload <file> [--session ID]` copies a file into the session's `.zentri/uploads/` and prints the path to paste into the agent. In local-dev, the copy goes into the worktree. In M4, `openshell sandbox upload` puts it in `/workspace/.zentri/uploads/`. The limit is 50 MiB. Git never tracks an upload, because `.zentri/` ignores itself. The session defaults to `$ZENTRI_SESSION_ID`, then to the only live session.
2. `adapters/terminal/` ships `wezterm.lua`, `tmux.conf`, `zt-paste` (macOS via `osascript`, Linux via `wl-paste` or `xclip`), and `zt-paste.ps1` for Windows. One key binding saves the clipboard image to a temp file, runs `zt upload`, and types the path into the pane. `zt-paste` reads the session ID from the tmux session's environment. The kit is opt-in, and `zt` installs none of it. Slice 2 put it in `integrations/terminal/` (see [Slice 2 as built](#slice-2-as-built)).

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
| `pg_trgm` | 1.6, a contrib extension in `pgvector/pgvector:pg16` (PostgreSQL 16.16, pgvector 0.8.7). | Checked on 2026-11-28 by querying `pg_extension` in that image. Migration `00005` and its integration tests use it. |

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

Queued intents (section 12) and `zt upload` with the terminal kit (section 13) were planned for neither slice. Slice 2 built all of the above and both of these ([Slice 2 as built](#slice-2-as-built)).

### Not yet verified

- Codex was not run. That hooks load from a profile, that hook trust is asked once per machine, and that `writable_roots` lets commits through all remain inferred.
- OpenCode was not run. A Node driver tests the plugin. Whether OpenCode's Node build resolves `@opencode/plugin` without `node_modules` is unchecked.
- The `tools/list` size (Consequences) was not measured. Slice 2 measured it ([Measurements](#measurements)).

## Slice 2 as built

Slice 2 was built on 2026-11-28 and closes M3. Where this section differs from the Decision or from Slice 1 as built, this section describes the code.

### What slice 2 built

- `zentri_submit_plan` and `zentri_get_session_diff` (section 4), so `POST /mcp` serves all nine tools. REST gains `POST /v1/sessions/{session_id}/plans`, `POST /v1/sessions/{session_id}/snapshots`, `GET /v1/sessions/{session_id}/diff`, and `POST /v1/intents/{intent_id}/start`, with the actions `plans.submit`, `snapshots.create`, `session_diff.read`, and `intents.start`.
- Migration `00005_plans_snapshots.sql` adds the insert-only tables `plans`, `session_snapshots`, and `session_symbols` (10.6), `pg_trgm` with a `gin_trgm_ops` index on `session_symbols.normalized`, and the kinds `overlap_symbol`, `overlap_plan`, `symbol_near_duplicate`, and `intent_unblocked`. `zentri_app` gets only `SELECT` and `INSERT` on the three tables. `deploy/postgres/init/001-extensions.sql` installs `pg_trgm` too.
- The pre-commit hook (9.3) posts a cumulative snapshot: the numstat, the public symbols the session added or changed, and the patch against the base commit. The body fits in 1 MiB and the patch in 512 KiB. The hook still only warns about a held path, and it still fails open after 5 s.
- `pkg/symbols` holds the symbol record and its checks, which the CLI and the coordinator share. `pkg/symbols/parse` reads TS, TSX, JS, and Python with gotreesitter v0.58.0, Go with `go/parser`, and SQL with regexes (10.2 to 10.5). Tests, migrations, and Next.js route handlers are read by their paths, and other files give no symbols. `TestFileGolden` over `pkg/symbols/testdata` and `FuzzFile` cover it. `make build` runs `scripts/check-cgo.sh`, which fails when a binary was built with cgo, when the build tags in `.golangci.yml` or `.goreleaser.yaml` drift from the Makefile's `GO_TAGS`, or when `zentri-server` links the parser.
- The coordinator treats every symbol as untrusted input. It checks each field against the schema and computes `normalized` itself (THREAT_MODEL T32).
- Overlap (10.7 and section 11) lives in `server/internal/overlap` as pure functions, which `server/internal/plans` feeds from the database.
  - A snapshot's symbols are matched against the other active sessions' latest snapshots and current plans. The same `(kind, normalized)` raises `overlap_symbol` for both sessions. A `pg_trgm` similarity of at least 0.63 within one kind raises `symbol_near_duplicate` for both.
  - A plan's files are matched against other sessions' live claims and plan files, its symbols the same way as a snapshot's, and its summary embedding against other plans' at `partial_cosine`. The result lists the overlaps, and each other session gets one `overlap_plan`.
- The secret scanner (T18) now also redacts a plan's summary and steps, and a snapshot's patch, signatures, and docs, before they are stored. It records `plan.redacted` and `snapshot.redacted` audit entries.
- Queued intents (section 12). When an intent ends, each owner of a queued intent waiting on it gets one `intent_unblocked`. `zt ls` lists those intents with the command that starts them, and `zt start --queued <intent>` starts one.
- `zt upload <file> [--session ID]` (13.1) copies a file of at most 50 MiB into `<worktree>/.zentri/uploads/`. It writes through an `os.Root` on the worktree, and it refuses a symlink as the source or anywhere on the way to the destination (THREAT_MODEL T31).
- The terminal kit (13.2) is in `integrations/terminal/`. `make lint` runs shellcheck on `zt-paste`, and `make test` runs `integrations/terminal/test.sh`, a smoke test with stub `zt`, `tmux`, and clipboard tools.
- `edits_fail_open` moved from `.zentri/session.json` into the launcher's `0600` state file next to the session token (NEEDS row 17).
- Changes to slice 1 code:
  - `zentri_context` returns the session's current plan.
  - A note reaches the sessions whose claims, plan files, or snapshot paths cover its `paths` (`TestNotesReachPlansAndSnapshots`).
  - The Claude Code skill tells the agent to submit a plan before its first edit and to read an overlapping session's diff.
- `scripts/e2e-m3.sh` now also has two sessions submit overlapping plans and commit overlapping symbols. Both sessions hear about it, and one reads the other's diff. ana uploads a file, and a queued intent is unblocked and started with `zt start --queued`.

### Calibration

`examples/symbols/pairs.jsonl` holds 240 labeled name pairs (120 `near_duplicate`, 120 `distinct`) for tuning. `examples/symbols/heldout/pairs.jsonl` holds 200 more (100 and 100), from other fictional products, by a writer who saw neither the tuning pairs nor the scoring code. The held-out set was committed before the calibration code existed, and nothing read it during tuning. `scripts/calibrate-symbols.sh` runs `zentri-server overlap calibrate` against a throwaway `pgvector/pgvector:pg16`, so each score is the `pg_trgm` `similarity()` that the coordinator matches with. It sweeps thresholds from 0.30 to 0.95 in steps of 0.01 on the tuning set only and picks the best F0.5, which weighs precision twice as much as recall, because a false notice costs every session that gets it. A tie goes to the higher threshold. Intervals are 95% Wilson intervals.

| Set | Threshold | TP | FP | FN | TN | Precision [95% CI] | Recall [95% CI] | F0.5 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Tuning, 240 pairs | 0.63 (picked) | 78 | 34 | 42 | 86 | 0.696 [0.606, 0.774] | 0.650 [0.561, 0.729] | 0.687 |
| Tuning, 240 pairs | 0.60 (the old guess) | 89 | 45 | 31 | 75 | 0.664 [0.581, 0.739] | 0.742 [0.657, 0.812] | 0.678 |
| Held-out, 200 pairs | 0.63 | 66 | 27 | 34 | 73 | 0.710 [0.611, 0.792] | 0.660 [0.563, 0.745] | 0.699 |
| Held-out, 200 pairs | 0.60 | 72 | 33 | 28 | 67 | 0.686 [0.592, 0.767] | 0.720 [0.625, 0.799] | 0.692 |

- 0.63 beats 0.60 by less than the noise. Every interval overlaps, and on the held-out set 0.60 has the better recall for 0.024 less precision. 0.63 ships because it was the rule's pick. An owner who prefers recall can take 0.60.
- Name trigrams see spelling, not meaning. These misses are inherent to the method, not to the threshold:
  - Synonyms are missed: `Customer` and `Client` score 0.067, `Instructor` and `Coach` 0, and `ComputeTax` and `CalculateTax` 0.300.
  - Abbreviations are missed: `LoadConfig` and `LoadCfg` score 0.400, and `InvoiceDTO` and `InvoiceDataTransferObject` 0.281.
  - Antonym prefixes are flagged: `lock_class_roster` and `unlock_class_roster` score 0.727, and `serializeInvoice` and `deserializeInvoice` 0.727.
  - Versions are flagged: `ForecastModelV1` and `ForecastModelV2` score 0.800, and `/api/v1/tracking/:id` and `/api/v2/tracking/:id` 0.818.
  - A name and its child are flagged: `parse_carrier_invoice` and `parse_carrier_invoice_line` score 0.815.
  - A one-letter difference is flagged: `ParseID` and `ParseIP` score 0.636.
  - Word order is invisible, because trigrams ignore it: `loanFromLender` and `lenderFromLoan` score 1.0.
- The pairs between 0.60 and 0.63 are mostly typos and affixes that count as duplicates, such as `schedulePayout` and `schedulePayuot` at 0.600, and `PaymentSchedule` and `PaymnetSchedule` at 0.619.
- One pair, `ParseID` and `ParseIP`, is in both sets. It is labeled `distinct` in each and is a false positive at both thresholds, so it did not flatter the held-out score.

### Measurements

Measured on 2026-11-28 on an Apple M4 with Go 1.26.4.

| What | Result |
| --- | --- |
| `bin/zentri`, darwin/arm64, stripped, `-trimpath` | 20,744,546 bytes (19.8 MiB) with the four-grammar subset. About 4.5 MiB of it is gotreesitter. Built without the subset tags, it is 22,335,634 bytes. |
| `bin/zentri-server`, same build | 25,136,850 bytes. It links no grammar. |
| Parse a 983 KiB TS file | 232 ms (191 to 271 ms) |
| Parse a 983 KiB Go file | 21.5 ms |
| A file past 1 MiB, regex fallback | 79 ms |
| A typical TS, Python, and Go file | 0.23, 0.19, and 0.03 ms |
| The slowest crafted file | 1.07 to 1.35 s, then the regex fallback |
| `tools/list` through the shim, 9 tools | 4,754 bytes of tool JSON, about 1,200 tokens at 4 bytes a token (an estimate, not a tokenizer count) |

### Deviations

| Section | The ADR says | Slice 2 does | Why |
| --- | --- | --- | --- |
| 4 | `zentri_get_session_diff` returns numstat, symbols, and the patch in slices. | It returns text, not JSON. `path` filters only the patch. A bad `offset` or `path` gets 422. | An agent reads a diff as text. The numstat and symbols are small, and the patch is what needs slicing. |
| 4, 11 | A session submits plans and snapshots. | Only the session's own token posts them, 30 a minute each. An ended session gets 409 `session_ended`. Another org's session is not found. A plan needs a `summary`, and a snapshot with a repeated numstat path gets 422. | Bounds what one session can write (T16), and keeps a peer from writing as another. |
| 9.3 | Symbols go first, and the patch gets what remains. | The numstat goes first, then symbols, then the patch. The hook reads blobs with one `git cat-file --batch` and diffs with `--no-textconv` and `a/` and `b/` prefixes. | Overlap and notes match on the numstat paths, so they must never be cut. A repo's textconv or prefix settings would change the patch. |
| 9.3 | One 5 s deadline. | Claims get until 2.5 s. Symbol parsing stops at 3.5 s, and the post must finish by 4.5 s. | A slow parse still leaves time to send what it found. |
| 9.3 | Each commit posts a snapshot. | A commit in a repository nested inside the worktree posts none. | It is not the session's change. |
| 10.2 | A file the parser rejects, or one past 1 MiB, falls back to regexes. | So does one whose parse has not finished after 1.25 s: a 1 s parser timeout plus a quarter. The parser's iteration limit is not used. | gotreesitter checks its timeout only between parse steps, and one step can run for seconds on a crafted JSX file. The iteration limit made ordinary files 3 to 4 times slower. |
| 10.5 | A symbol record is `{kind, name, normalized, path, lang, signature, doc}`. | A plan names a symbol as `{kind, name, normalized}`, with no path. Results and notices name symbols as `{kind, name, path}`. | A plan names code that may not exist yet. |
| 10.7 | Doc text is compared with cosine. | Not built. | Kept out of slice 2's scope. It needs a semantic embedder and a job that embeds every snapshot's docs, and `hash`, the offline default, could not use it. |
| 10.7 | The threshold is 0.6. | It is 0.63. | [Calibration](#calibration). |
| 11 | Overlaps come back in the result, and others get `overlap_plan`. | A result lists at most 100 overlaps, most direct first. Each request reads at most 500 near-duplicate candidates and 1,000 claims. The `overlap_plan` payload also carries the plan's ID and summary and the recipient's paths and symbols it overlaps. A newer plan from the same session replaces the unacked notice. | Bounds the work and the notices one request causes (T16). |
| 12 | `zt ls` shows `intent_unblocked`. | `zt ls` lists the queued work you can start, with the command. `zt ls --json` is unchanged, and `zt status --json` shows the notice. | `zt ls --json` lists intents, and `zt status --json` is where notices already appear. |
| 12 | `intent_unblocked` goes to the owner when the awaited intent ends. | It is a user notice, written once, in the transaction that ends the intent: when its session ends or when `POST /v1/intents/{intent_id}/status` sets `done` or `abandoned`. An intent registered as `merged` is born ended and sends none. | One write path per end keeps it from repeating. |
| 12 | `zt start --queued` starts the intent through the usual session creation. | A new route, `POST /v1/intents/{intent_id}/start`, starts a session for the queued intent without matching it again, and its response has no `check`. `zt start --queued` reads the intent first, uses the command's task argument as the prompt or else the intent's summary, and warns when the awaited work has not ended. A lead who starts another user's queued intent owns the session. | The usual path registers a new intent, and the queued intent already exists. |
| 13.2 | The kit is in `adapters/terminal/`. | It is in `integrations/terminal/`. With no session ID in tmux, `zt-paste` runs `zt upload` without `--session`, so `zt` picks the only live session. The keys are tmux prefix then `C-v`, and `CTRL+SHIFT+ALT+V` in WezTerm. | Everything in `adapters/` is embedded in the CLI and written into each worktree. The terminal kit is opt-in and never written. |
| Slice 1, 6.5 | `edits_fail_open` is copied into `.zentri/session.json`. | It is in the launcher's `0600` state file, `<state>/sessions/<session_id>.state`, next to the token. While the coordinator is unreachable, pre-edit denies the edit when that file is missing, open to the group or others, or names another session. `zt done` and a failed launch remove it. | The agent can write its worktree. In local-dev it runs as the same user and can still write the state file, so this is defense in depth until M4 (THREAT_MODEL T30). |

Slice 2 also closes these slice 1 deviations: `zentri_context` returns the plan (4), notes reach plan files and snapshot paths (4), all six kinds from 7.2 exist, and the skill covers plans (8.5). The 9.3 row still holds for held paths.

### Known limits

- Whether a file parses can depend on time. A file near the 1.25 s limit can fall back to regexes at the base commit and not at the staged version, or the other way round, and report a signature change that did not happen.
- `vendor/` and `node_modules/` are parsed like any other path.
- A TypeScript overload keeps its first signature.
- A changed symbol is one whose signature changed. An edit to its body alone does not count.
- A parse the hook gave up on keeps using CPU until the hook process exits, which is at most 5 s after the commit starts.
- A plain `go build` outside `make` builds the CLI with every gotreesitter grammar, because the tags live in `GO_TAGS`. Releases use `.goreleaser.yaml`, which `scripts/check-cgo.sh` keeps in step.
- gotreesitter flattens a JSX attribute list in quadratic time. That is why the deadline exists, and it is worth an upstream issue.

### Not yet verified

- No real tmux, WezTerm, PowerShell, or clipboard ran the terminal kit. `test.sh` runs `zt-paste` against stub `zt`, `tmux`, `uname`, `osascript`, `wl-paste`, and `xclip`.
- Codex and OpenCode were still not run, so the slice 1 items under [Not yet verified](#not-yet-verified) stand.
- `goreleaser check` did not run on the changed `.goreleaser.yaml`, because GoReleaser v2.20.3 needs Go 1.27.4 or later and this machine has 1.26.4. `scripts/check-cgo.sh` checks its tags and `CGO_ENABLED`.

## Consequences

- The CLI binary gets larger. Stripped for darwin/arm64 it is 19.8 MiB, of which gotreesitter's four grammars are about 4.5 MiB ([Measurements](#measurements)).
- gotreesitter is pre-1.0 and releases often. We pin it and rely on golden tests. The regex fallback keeps the index partly working if the parser breaks.
- During an outage, agents stop editing files they do not hold. This is visible and safe. The sweeper fix keeps a long outage from abandoning every session.
- Codex still lets edits through when the hook binary is missing or crashes. The post-shell sweep, the pre-commit claim, and the M4 check catch that afterwards.
- In local-dev, an agent can remove its own hooks. Managed config in the M4 images closes that.
- Interactive Claude Code asks the user to trust each new worktree before hooks run. Codex asks once per machine to trust the Zentri hook.
- The launcher writes one file, `$CODEX_HOME/zentri.config.toml`, into the user's Codex home. It applies only under `--profile zentri`.
- The 0.63 name threshold is calibrated, but name trigrams are a weak signal. Precision and recall are both near 0.7 on the held-out set, and synonyms are never caught ([Calibration](#calibration)). Plan-summary matching reuses ADR-0006's `partial_cosine` and is not calibrated for plans.
- Nine tool schemas cost context in every session: 4,754 bytes of tool JSON, about 1,200 tokens by estimate.
- M3 built these:
  - migrations `00004` (notice columns and kinds, session activity, the fail-open switch) and `00005` (plans, snapshots, symbols, `pg_trgm`, the other kinds, grants),
  - five `authorize()` actions: `notes.post`, `plans.submit`, `snapshots.create`, `session_diff.read`, and `intents.start`,
  - the `zentri mcp`, `zentri hook`, and `zt upload` commands,
  - the kits under `adapters/` and `integrations/terminal/`,
  - an end-to-end test that runs a conflicting edit through the Claude Code kit and expects a block. Codex and OpenCode were not installed, so their kits have no such run.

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

## Amended 2026-11-30

Checked against the code at `1892786` before launch. One planned path changed: in a sandbox, `zt upload` puts the file in `/sandbox/<repo>/.zentri/uploads/`, not `/workspace/.zentri/uploads/`, because the launcher clones the repository into `/sandbox/<repo>` ([ADR-0008](0008-sandbox-launcher-and-merge-check.md)). The MCP tools this ADR marked for M5 all exist now (`server/internal/mcp/tools.go`).

## Amended 2026-12-02 (M8 slice D)

The doc-text bullet of 10.7 is built, with three changes. [ADR-0017](0017-doc-text-near-duplicate-symbols.md) records the design and its calibration.

- **It runs with every embedder.** With `hash`, the default, and with any model that has no measured doc threshold, a lexical scorer compares the docs' shared words inside the coordinator. Only a measured semantic model reads doc text.
- **Each scorer has its own threshold, not `partial_cosine`.** The lexical scorer uses 0.47, `ollama/embeddinggemma:300m` 0.73, and `ollama/nomic-embed-text:v1.5` 0.89. Each was picked on 140 labeled doc pairs and scored on 120 frozen ones.
- **The snapshot request embeds the docs, not the background job.** Migration 00015 stores one vector per project, model, and doc text, so a text is embedded once.

The name threshold of 0.63 is unchanged. The 10.7 row under slice 2's Deviations describes slice 2 and stays as written.
