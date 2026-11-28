---
name: zentri
description: How to work inside a Zentri session, where other agents edit the same repository at the same time. Use when an edit is denied because another session holds the file, when a Zentri notice appears, or before editing a file through a shell command.
---

# Working in a Zentri session

This session is one of several coding agents working on the same repository
at once. A Zentri coordinator keeps them from overwriting each other. It does
that with file claims. A session must claim a file before it edits it, and
only one session holds a file at a time.

## Claims happen for you

Every Edit, Write and NotebookEdit claims its file first. You do not need to
do anything for those. When the claim succeeds, the edit goes ahead.

A shell command can change files too, for example a formatter, a code
generator or `git mv`. Zentri cannot see those in advance. After each shell
command it checks what changed and tells you about any changed file that
another session holds. When that happens, revert your change to that file.

When you know you will change files through a shell command, claim them
first with the `zentri_claim_file` tool. It takes up to 50 paths relative to
the repository root. Release a file with `zentri_release_file` when you are
done with it and will not touch it again in this task.

## When an edit is denied

A denial names the session that holds the file, who started it, and what it
is working on. It means another agent is editing that file right now.

- Do not write the file another way. No shell redirect, no `sed -i`, no copy
  over it. That would overwrite the other agent's work.
- Work on something else first, then retry the edit later. Claims expire
  when the other session stops.
- If you cannot finish without the file, use `zentri_post_note` to tell the
  holder what you need, then stop and tell the user.

A denial can also say that the coordinator is unreachable or that the
session may have ended. Wait and retry the edit. Do not write the file
another way.

## Notices

Zentri passes on notices from the coordinator: another session asked about a
file you hold, a session started work that overlaps yours, or a file you
changed was held elsewhere. They arrive as context at the start of the
session, with each prompt, and at the end of Zentri tool results. Read them
and act on them before you continue. `zentri_check_inbox` shows the ones you
have not seen.

## Other tools

- `zentri_list_active_sessions` shows who else is working and on what.
- `zentri_context` shows this session, its intent and claims, the other
  active sessions, and the rules.
- `zentri_heartbeat` tells the coordinator the session is alive with a short
  note on what you are doing. Zentri already sends heartbeats, so call it
  only to update that note.
