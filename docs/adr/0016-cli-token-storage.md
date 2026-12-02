# 0016. CLI token storage: the OS keychain, with the 0600 file as the fallback

- Status: Accepted. M8 slice B builds it. Only the macOS Keychain was checked by hand.
- Date: 2026-12-01
- Deciders: owner (the M8 plan in docs/plan/ROADMAP.md)

## Context

ADR-0003 says the CLI keeps the user token in the OS keychain when one is available, and otherwise in a `0600` file. M2 built only the file, to avoid a cgo or per-OS dependency (ADR-0006, Consequences). ADR-0003's 2026-11-30 amendment records that gap.

A `zt_u_` user token lasts 90 days and carries the user's role. In a `0600` file it is safe from other users on the machine, but not from:

- a backup of the home directory, such as Time Machine, a cloud-synced folder or a copied laptop image;
- any process the same user runs that reads files under the home directory.

A keychain encrypts its entries at rest, and on macOS and on most Linux desktops it is locked until the user logs in.

The CLI ships for linux, darwin and windows on amd64 and arm64 (no windows/arm64), and every binary is built with `CGO_ENABLED=0` (`scripts/check-cgo.sh`). Many machines that run `zt` have no keychain: SSH sessions, containers, CI, and headless Linux servers. On Linux the Secret Service is reached over the D-Bus session bus, and with no bus the D-Bus library runs `dbus-launch`, which leaves a daemon behind.

Versions checked on 2026-12-01:

| Library | Version | What was checked | Where |
| --- | --- | --- | --- |
| `github.com/zalando/go-keyring` | v0.2.8, released 2026-03-23 (MIT) | Pure Go on all three systems. `Set`, `Get`, `Delete`, `ErrNotFound`. macOS runs `/usr/bin/security` by absolute path and passes the secret on stdin through `security -i`, never in argv, stored as `go-keyring-base64:` and the base64 of the secret. Linux uses the Secret Service with the attributes `service` and `username` and stores the secret as given. Windows writes the generic credential `SERVICE:USERNAME`. | the module source, its README and release page, `GOOS=linux,darwin,windows,freebsd CGO_ENABLED=0 go vet ./cli/...`, `make release-dry-run` |
| `github.com/danieljoos/wincred` | v1.2.3 (MIT) | go-keyring's Windows backend, through `golang.org/x/sys/windows`, no cgo | the module source |
| `github.com/godbus/dbus/v5` | v5.2.2 (BSD-2-Clause) | go-keyring's Linux backend. Finds the session bus from `DBUS_SESSION_BUS_ADDRESS`, then `/run/user/UID/bus`, and otherwise autolaunches one | the module source |
| `github.com/99designs/keyring` | v1.2.2, released 2022-12-19 (MIT) | Its macOS backend, `keychain.go`, builds only with `darwin && cgo`, through `99designs/go-keychain` | the module source |
| GitHub CLI (`gh`) | v2.106.0 | Keeps its token with go-keyring v0.2.8, wrapped in `internal/keyring` with a 60 second timeout on each call | the module source |

## Decision

1. **The keychain sits behind an interface.** `cli/internal/keyring` defines `Keyring` (`Get`, `Set`, `Delete`) with two errors: `ErrNotFound` when the keychain answers and holds no entry, and `ErrUnavailable` when no keychain answers. `keyring.System` wraps go-keyring v0.2.8. `keyring.Memory` is the fake every unit test uses. Errors from the keychain pass through `launcher.RedactTokens`, so an error never carries a token.
2. **A keychain that does not answer counts as none.** Each call has a 3 second limit, because a keychain can wait on a prompt nobody answers. `gh` waits 60 seconds. zt waits less because under `auto` it retries on each command (rule 7), so a keychain that never answers costs each command 3 seconds, not a minute. On Linux zt calls the keychain only when a D-Bus session bus already runs, found the way godbus finds one. It never starts a bus. Over SSH, in a container or in CI there is usually none, and the token goes to the file.
3. **`ZENTRI_TOKEN_STORE` picks the store.**
   - `auto` (the default, and the empty value) uses the keychain when it answers and the `0600` config file otherwise.
   - `file` keeps the token in the config file and never touches the keychain.
   - `keychain` fails rather than use the file. `zt login` checks this before it spends the invite.

   Any other value is an error that leaves the value out, in case it is a token pasted into the wrong variable.
4. **One entry per coordinator and user.** The service is `zentri` and the account is `HANDLE@SERVER`, such as `ana@https://zentri.example.com`. A login as someone else, or to another server, deletes the entry of the login it replaces.
5. **The config file says where the token is.** It keeps `server`, `handle`, `project` and `agent` as before, and gains `token_store`, which is `keychain` or `file`. With `keychain` it holds no `token` field. The file stays `0600` in a `0700` directory, and zt still refuses one that others can read.
6. **A write is checked by reading it back.** zt writes the token to the keychain, reads it back, and compares. Only then does it write the config with `token_store: keychain` and no token. Any failure under `auto` leaves the token in the file.
7. **A file token moves on first use.** Under `auto` or `keychain`, any command that loads a token it finds in the file tries to move it to the keychain, as in rule 6. When the keychain fails under `auto`, the command goes on with the file token, and the next command tries again. Under `keychain` the command fails.
8. **zt says where the token is and never shows it.** `zt login` prints `Saved your token to the OS keychain (service zentri, account HANDLE@SERVER).` or `Saved your token to PATH (mode 0600).`. When the keychain did not take it, a note on stderr says why. `zt status` prints a `Token in ...` line, and `--json` has `token_store` and, when the keychain failed, `keychain_error`. `zt doctor`'s `config` check names the store, and warns when the token is in the file because the keychain failed.
9. **`zt logout` removes the token from both stores.** It deletes the keychain entry and the token in the config file, and keeps the other settings. With the keychain holding the only copy, a failed delete keeps the config, so a later `zt logout` can still find the entry. Logging out twice is no error. Logout does not revoke the token on the coordinator.
10. **Tests never touch the real keychain.** Unit tests use `keyring.Memory`. The one real-keychain test, `TestRealKeychainRoundTrip`, runs only when `ZENTRI_TEST_REAL_KEYCHAIN=1`, which CI does not set. The e2e scripts set `ZENTRI_TOKEN_STORE=file`, so a run on a laptop writes no keychain entry. `scripts/e2e-m2.sh` checks that `zt status` names the file.

## Consequences

- A copy of the home directory no longer holds the token on a machine with a keychain, and a process that can only read files cannot read it. A process that runs commands as the user still can. On macOS go-keyring creates the entry through `/usr/bin/security`, so the entry's access list trusts that tool, and any process of the user's that runs `security find-generic-password -w` reads it with no prompt. That is also why logging in, using the token, and logging out showed no prompt on the test Mac.
- A keychain prompt that needs a person, such as an unlock dialog, rarely gets answered within 3 seconds. Under `auto` the token then stays in the file, and the next command tries again. Over SSH to a Mac whose login keychain is locked, `security` is expected to fail at once with "User interaction is not allowed", which sends the token to the file. That case was not tried.
- The macOS entry holds `go-keyring-base64:` and the base64 of the token, not the token. Admins who read their token for `curl`, as the production guide shows, decode it. On Linux `secret-tool lookup service zentri username HANDLE@SERVER` gives the token as it is.
- A machine with no keychain behaves as before. `zt login` prints a note on stderr saying why the keychain did not take the token. On such a machine, `ZENTRI_TOKEN_STORE=file` turns the note off.
- Under `auto`, with a keychain that keeps failing, every command retries the move. On a Linux desktop whose keychain is locked, that can mean an unlock prompt on each command until the user unlocks it or sets `ZENTRI_TOKEN_STORE=file`.
- `zt doctor` and `zt status` load the token, so they also move a file token to the keychain.
- Going back to an older `zt` after the move finds no token in the file and says you are not logged in. Log in again, or set `ZENTRI_TOKEN_STORE=file` before the newer `zt` first runs.
- Session tokens stay `0600` files. The agent's `zentri mcp` shim and hooks read them, and they live at most 24 hours.
- `zt logout` leaves the token valid on the coordinator until it expires or an admin revokes it with `POST /v1/tokens/{id}/revoke`. A follow-up can revoke it there first.
- ADR-0006's consequence "No keychain yet" is superseded by this ADR. That file was left unedited because other work was changing it at the same time.
- Only the macOS Keychain was checked by hand. The Windows and Linux backends are cross-compiled and vetted with `CGO_ENABLED=0`, and their behaviour is go-keyring's.
- NOTICE lists go-keyring, wincred and godbus, and go-keyring's copy of shellescape.

## Alternatives considered

- **`github.com/99designs/keyring`.** It offers more backends (KWallet, pass, an encrypted file), but its macOS backend needs cgo, and every release build is `CGO_ENABLED=0`.
- **Calling `security`, `secret-tool` and the Windows API directly.** That is the same work go-keyring does, without its tests, and `secret-tool` is often not installed.
- **The file only, as before.** It is what ADR-0003 already called the fallback, and it leaves the token in every backup.
- **An encrypted file.** The key must live somewhere zt can read without a prompt, which means beside the file, so it protects nothing a keychain would not.
- **Keychain only, with no fallback.** `zt` would not work over SSH, in containers, or in CI, which is where many people run it. `ZENTRI_TOKEN_STORE=keychain` gives that behaviour to those who want it.
- **Try the move once, then mark the file.** That skips repeated prompts, but a keychain that was locked once would leave the token in the file for good. Retrying keeps the more private store as the goal.
- **A `zt token` command that prints the token for admin `curl` calls.** It would put the token on stdout, where shells and terminals log it. The docs show how to read it from each store.
