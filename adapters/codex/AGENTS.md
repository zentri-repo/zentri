## Zentri

This repository may be edited by several coding agents at once. In a Zentri
session, a coordinator gives each file to one session at a time.

- Zentri claims a file before each patch. A denial names the session that
  holds the file. Do not write that file another way, such as a shell
  redirect, `sed -i`, or a copy over it. Work on something else and retry
  later, or send the holder a note with `zentri_post_note`.
- Before changing files through a shell command, claim them with
  `zentri_claim_file`. After each shell command Zentri reports changed files
  that another session holds. Revert your change to those files.
- Zentri notices arrive as context. Read them and act on them before you
  continue. `zentri_check_inbox` shows the ones you have not seen.
