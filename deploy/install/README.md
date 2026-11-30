# Install scripts

The installers that get.zentri.dev serves. ADR-0014 records the choices.

| File | Run it with |
|---|---|
| `install.sh` | `curl -fsSL https://get.zentri.dev \| sh` (Linux, macOS) |
| `install.ps1` | `irm https://get.zentri.dev/install.ps1 \| iex` (Windows PowerShell 5.1, PowerShell 7) |

Each one downloads `checksums.txt` and `checksums.txt.sig` from the GitHub
release. It checks the SSH signature (`ssh-keygen -Y verify`, OpenSSH 8.1 or
later) against the release key embedded in the script. Then it downloads
`zentri_<os>_<arch>.tar.gz`, or the `.zip` on Windows, checks its SHA-256
against the signed list, and installs `zentri` and `zt`. A failed check stops
the script before it writes to the install directory.

Both scripts embed the same placeholder key line until the owner runs the key
ceremony in [docs/plan/DEPLOY.md](../../docs/plan/DEPLOY.md). Until then every
install stops at the signature check. The release workflow refuses to publish
when the signing key does not match the key in both scripts.

Environment, for both scripts:

| Variable | Default |
|---|---|
| `ZENTRI_VERSION` | the latest release; otherwise a tag like `v0.1.0` |
| `ZENTRI_INSTALL_DIR` | `~/.local/bin`; `%LOCALAPPDATA%\Programs\zentri` on Windows |
| `ZENTRI_DOWNLOAD_URL` | `https://github.com/zentri-repo/zentri/releases`; HTTPS only, except `http://127.0.0.1:` and `http://localhost:` for tests |

## Tests

`make test-install` (part of `make test`) runs `test.sh`. The script makes a
release key and a stranger's key with `ssh-keygen` for each run, builds signed
fake releases, and serves them from 127.0.0.1 with `python3 -m http.server`.
It checks installs for each target and the reruns. It also checks that a
tampered archive, tampered checksums, a stranger's signature, a missing
signature, a missing entry, a missing `ssh-keygen`, the placeholder key, an
unknown OS or arch, a bad version and a plain-HTTP URL each fail with nothing
installed. When `pwsh` is on PATH it runs `install.ps1` through the same
cases. When it is not, the script says so. CI runs both on Linux.

`scripts/build-get-site.sh` copies both scripts and the Cloudflare Pages
`_headers` and `_redirects` from `deploy/cloudflare/get` into
`deploy/cloudflare/get/dist` for the get.zentri.dev deploy. `/` serves
`install.sh` as `text/plain`. It refuses while the scripts hold the
placeholder key.

`make release-dry-run` runs `install.sh` once more, against the real
GoReleaser snapshot in `dist/`, signed with a throwaway key.
