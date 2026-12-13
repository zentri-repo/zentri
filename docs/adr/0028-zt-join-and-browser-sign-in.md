# 0028. Joining a project: `zt join`, approval in the browser, and GitHub sign-in

- Status: Accepted (first build done: rules 1 to 9 and 14 to 16; GitHub sign-in, the superadmin role and removing people are not built)
- Date: 2026-12-13
- Deciders: owner (asked for the design on 2026-12-13, and chose GitHub for sign-in, free in the core; after the first mockup, chose that only superadmins can see all users)

## Context

Today an admin runs `zt users invite`, sends a code that lives 15 minutes, and the developer types the server, the project and the code into `zt login`. The owner wants one command, a browser page to authorize, and a welcome.

The forces are these.

1. **A repository is untrusted.** If a committed file names the server, a hostile repository can name a hostile one.
2. **A code can be phished.** RFC 8628 (device authorization) lists brute force of the user code (5.1), remote phishing (5.4) and session spying (5.5). An attacker can start a join and send the victim the link.
3. **The coordinator has no browser surface.** It has no cookies, no pages and no content security policy.
4. **Nobody can be removed.** No route disables a user. An admin can only revoke tokens one by one.
5. **Roles cover the whole organization.** There is no per-project membership.
6. **Admin is the top role, and leads and admins can list every user.** The owner wants that list for superadmins only.

Facts checked on 2026-12-13:

- GitHub's web flow code lasts 10 minutes. GitHub strongly recommends `state` and PKCE with `S256`, and says GitHub Apps are generally preferred over OAuth apps.
- `GET /user/memberships/orgs/{org}` works with a GitHub App user token that has the organization permission "Members: read". It returns `state` (`active` or `pending`), and 404 for someone outside the organization.

## Decision

### The command

1. A repository may commit `zentri/project.json` with two fields, `server` and `project`. `zt join` reads it. `zt join --server URL --project NAME` works without it.
2. `zt join` always prints the server and the project and asks. The default answer is no. It says when this computer has no login for that server. With no terminal it refuses.
3. `zt join` never sends an existing token to a server named by a file. The server must use `https`, except on loopback. The CLI keeps one login (ADR-0016), so when it would replace a login to another server, the question says so.
4. After approval, `zt` stores the token as ADR-0016 says and prints a welcome: the role, the agents at work, the items waiting for a person, the last merge, and three commands to try. Text from the server is printed with control characters removed.

### Authorizing

5. There is one flow for a laptop and for SSH, shaped like RFC 8628. `zt` asks the coordinator for a join request and gets a 256-bit device code and an 8-character user code from 20 consonants. It opens `/connect` when it can, and always prints the link and the code.
6. The page asks the person to sign in, then shows the user code, the computer's name and system, the address the request came from, the project and the role. It says to authorize only after running `zt join` oneself. The computer's name is chosen by the caller, so the page shows it as plain text and caps it at 64 characters.
7. A join request lives 10 minutes and works once. Only hashes of both codes are stored. Wrong user codes are limited per address and per browser session. `zt` polls every 5 seconds and slows down when told.
8. When `zt` opens the browser itself, the link carries the user code, as RFC 8628 section 3.3.1 allows. The printed link does not, so a person on another device types the code. The page always shows the code and asks whether it matches the terminal. Opening a link never authorizes anything.

### Signing in

9. **First build: invite code.** The page accepts the invite codes that exist today. This is enough for the first trial.
10. **Second build: GitHub.** The team registers its own GitHub App with one permission, "Members: read", and installs it on its organization. The coordinator uses the web flow with `state` and PKCE. It accepts only an `active` member of a configured organization. It keeps GitHub's numeric user ID and login, then discards the GitHub token.
11. A new person gets the role the admin configured, `engineer` unless changed. `admin` and `superadmin` can never be that default.
12. An existing user links GitHub from a signed-in page. The coordinator never matches people by handle or email.
13. Tokens from a GitHub sign-in last 30 days. Signing in again renews them and checks membership again. No admin is needed.

### Browser sessions

14. A browser session is a new token kind in the `tokens` table, stored as a hash. The cookie is `__Host-zentri`, `HttpOnly`, `Secure`, `SameSite=Lax`. On loopback over `http` it has another name and no `Secure`. It ends after 7 idle days or 30 days.
15. Every form post checks `Origin` and a per-session form token. Pages send a content security policy with no inline script and no framing.
16. The cookie is accepted only by the routes the pages use. Every check still goes through the one `authorize()` function.

### Superadmin

17. A new role, `superadmin`, sits above `admin`. Only a superadmin lists users, creates or invites them, changes a role, removes or restores a person, or lists and revokes another person's tokens. An admin keeps every other right, such as runners and integration tokens. An admin cannot make a Slack link code for a superadmin, or unlink one, since a code lets its holder act as that person in Slack. Anyone may still set their own skill level and manage their own tokens.
18. **The migration makes every existing admin a superadmin**, so no one loses access and no server is left without one. A superadmin then lowers the others. A new server's first user is a superadmin. Rules and queries that look for exactly `admin` change to "admin or above", so reminders that go to admins still arrive.
19. A name still appears on the work itself. Anyone who can read a project sees who owns a task or holds a file, because two people cannot avoid a collision with someone unnamed.

### Removing a person

20. A superadmin removes a person from the console or with `zt users remove HANDLE`. One transaction disables the user, revokes their user, browser and session tokens, deletes their push subscriptions and writes an audit row. History stays.
21. A removed person cannot come back through GitHub until a superadmin restores them. The last superadmin cannot be removed or lowered.

### What this amends

- **ADR-0003** said the device flow comes with SSO in `ee/`. The join flow and GitHub sign-in are core. OIDC, SAML and SCIM stay in `ee/`.
- **ADR-0003** gains the `superadmin` role. `users.list` moves from lead to superadmin, and the other rights in rule 17 move from admin.
- **ADR-0002** gains "browser sign-in with GitHub" in the core list.

## Consequences

- A developer joins with one command and one click. Nobody sends codes once GitHub sign-in is set up.
- Everyone in the GitHub organization can join. A team that wants fewer people uses invite codes until a GitHub team filter exists.
- **Leaving the GitHub organization does not sign a person out at once.** It takes effect at the next sign-in, at most 30 days later. A superadmin who needs it now removes the person.
- A lead or admin who runs `zt users` to list people is refused after the upgrade, unless the migration made them a superadmin. The release notes must say so.
- The coordinator becomes a website, so a cross-site scripting bug now matters. The policy in rule 15 and server-rendered pages keep that surface small.
- GitHub never calls the coordinator, so a server on a private network works. The coordinator must reach `github.com` and `api.github.com`.

The build adds these rows to the threat model, each with a named test:

| Threat | Control |
| --- | --- |
| A repository names a hostile server | Server shown, default no, no existing token sent |
| A join link sent to a victim | Code, device and address shown with a warning, one click needed, 10 minutes, single use. A person who ignores the warning can still be fooled, so each join is audited and a superadmin can remove the person |
| User code guessed | 20^8 codes, limits per address and per session |
| Sign-in response forged or replayed | `state`, PKCE, single use |
| A person outside the organization signs in | `active` membership checked with GitHub on each sign-in |
| A GitHub account claims another user's handle | Linked by numeric ID, from a signed-in page only |
| Another site posts a form | `SameSite`, `Origin` and a form token |
| An admin makes themselves a superadmin, or acts as one | Only a superadmin changes a role or invites, and an admin cannot make a Slack link code for a superadmin |
| A removed person keeps access | All tokens revoked in the same transaction |

## Alternatives considered

- **A callback to a local port, as many CLIs do.** It avoids the code on a laptop, but fails over SSH, so there would be two flows to secure.
- **Always type the code.** It adds a step on a laptop and stops little, since an attacker who sends a link can send the code too. The page's warning, the device and the address matter more.
- **Company email with a one-time code.** The coordinator would need to send email, and owning a mailbox proves less than organization membership.
- **A GitHub OAuth app.** Its `read:org` scope is broader than one permission, and GitHub prefers Apps.
- **Reuse the merge check's GitHub App.** One registration fewer, but it would join repository access to sign-in.
- **A sign-in service run by Zentri.** Less setup for the team, but every self-hosted server would depend on us.
- **Limit `admin` instead of adding a role.** Fewer names to learn, but admins of running servers would lose rights in an upgrade, and nobody could run the project without seeing everyone.
- **Per-project membership now.** Useful for larger teams. It changes every `authorize()` rule and is separate work.
