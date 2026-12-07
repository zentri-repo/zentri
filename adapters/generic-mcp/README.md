# Generic MCP adapter

Any MCP client can use the Zentri coordinator. Start the session with
`zt start --agent <your agent>`. Zentri has no kit for an agent it does not
know, so it writes only `.zentri/session.json` and the git hooks, and starts
the agent with these variables set:

| Variable | Value |
| --- | --- |
| `ZENTRI_SERVER` | The coordinator's URL. |
| `ZENTRI_SESSION_ID` | This session. |
| `ZENTRI_SESSION_TOKEN_FILE` | A file, readable only by you, that holds the session token. |
| `ZENTRI_WORKTREE` | The session's worktree. |

Without hooks, nothing claims a file before the agent edits it. The agent
must call `zentri_claim_file` itself, so claims are advisory. The git
pre-commit hook still warns when a commit holds a file another session
holds. It also sends the coordinator a snapshot of the session's changes and
prints any overlaps with other sessions on stderr.

## Plans and overlaps

Tell the agent to call `zentri_submit_plan` after it reads the task and
before its first edit. The plan holds a summary, the steps, the files it
will change (a directory ends in `/`), and the public symbols it will add or
change. The agent submits it again when the plan changes. A plan claims
nothing. The result lists overlaps with other sessions. For each one the
agent reads that session's work with `zentri_get_session_diff` and sends it
a note with `zentri_post_note`.

Four notice kinds are about overlapping work:

| Kind | Meaning |
| --- | --- |
| `overlap_plan` | Another session submitted a plan that overlaps this one. |
| `overlap_symbol` | Another session adds or changes a public symbol with the same kind and name. |
| `symbol_near_duplicate` | The same, for a symbol with a similar name. |
| `intent_unblocked` | Queued work can start. It is for the user, who runs `zt start --queued <intent-id>`. |

Without hooks, notices arrive only at the end of Zentri tool results. The
agent reads the rest with `zentri_check_inbox`.

## PRDs and decisions

Two skills teach the agent the PRD and decision tools (ADR-0009):
`adapters/skills/zentri-prd/SKILL.md` writes a PRD with
`zentri_update_prd` and asks open questions with `zentri_ask`, and
`adapters/skills/zentri-adr/SKILL.md` searches and proposes decisions with
`zentri_search_decisions` and `zentri_propose_decision`. The plan skill
also searches the project's knowledge base with `zentri_search_context`
(ADR-0024): accepted decisions, answered questions, PRDs and documents
people added with `zt context add`. Three workflow
skills walk a task end to end (ADR-0023): `adapters/skills/zentri-plan`
before the first edit, `adapters/skills/zentri-implement` while it builds,
and `adapters/skills/zentri-review` before the pull request. Zentri
installs them only for the agents it has a kit for. If your agent reads
`SKILL.md` folders, copy the five `adapters/skills/zentri-*` folders into
its skills folder. Otherwise paste the files, without the `---` header,
into its instructions.

## Stdio (preferred)

Run `zentri mcp`, a stdio server that forwards to the coordinator. It reads
the token from the file, so the token never reaches the agent's environment.

```json
{
  "mcpServers": {
    "zentri": {
      "command": "zentri",
      "args": ["mcp"],
      "env": {
        "ZENTRI_SERVER": "${ZENTRI_SERVER}",
        "ZENTRI_SESSION_ID": "${ZENTRI_SESSION_ID}",
        "ZENTRI_SESSION_TOKEN_FILE": "${ZENTRI_SESSION_TOKEN_FILE}",
        "ZENTRI_WORKTREE": "${ZENTRI_WORKTREE}"
      }
    }
  }
}
```

Drop `env` if your client passes its own environment to the server. Use
your client's syntax for environment references, such as `${env:NAME}`.

## Streamable HTTP

The coordinator serves MCP at `<ZENTRI_SERVER>/mcp` and takes the session
token as a bearer token. Put the token in an environment variable in the
shell that starts the client, and have the client read it from there. Never
write the token into a config file.

```sh
export ZENTRI_SESSION_TOKEN="$(cat "$ZENTRI_SESSION_TOKEN_FILE")"
```

```json
{
  "mcpServers": {
    "zentri": {
      "type": "http",
      "url": "${ZENTRI_SERVER}/mcp",
      "headers": {"Authorization": "Bearer ${ZENTRI_SESSION_TOKEN}"}
    }
  }
}
```

Every command the agent runs inherits `ZENTRI_SESSION_TOKEN`. That is why
the kits use stdio. The token is scoped to this session and expires with it.
