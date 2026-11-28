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
holds.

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
