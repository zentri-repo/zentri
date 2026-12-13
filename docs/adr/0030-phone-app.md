# 0030. Phone app: an installable web app for questions, approvals and requests

- Status: Accepted (not built)
- Date: 2026-12-13
- Deciders: owner (asked on 2026-12-13 for a mobile app so people can take part from a phone; after the first mockup, asked for the feel of the Claude app on iOS and for personal views from the console)

## Context

Agents stop and wait for people. A person away from a desk can answer from Slack today, if the team uses Slack. The owner wants a phone app.

The forces are these.

1. **Each team runs its own server.** A store app would have to connect to any server a person types.
2. **A phone gets lost, and a lock screen is public.**
3. **The people on phones are not only admins.** Requesters, engineers and leads answer and approve with their own role.
4. **Notifications pass through Apple or Google.**

Facts checked on 2026-12-13:

- According to WebKit's announcement from 2023, since iOS 16.4 a web app added to the Home Screen can receive web push. It needs `display` set to `standalone` or `fullscreen`, and a tap before it may ask. No Apple developer account is needed. The server must reach `*.push.apple.com`.
- RFC 8291 encrypts the payload, so the push service cannot read it. The service still sees the time, the length and the subscription (section 7).
- WebAuthn Level 3 is a W3C Recommendation (2026-08-25). It works only in a secure context. With `userVerification` set to `required`, the server must check the UV flag.

## Decision

1. The phone app is a web app that the coordinator serves at `/app` and that people add to the Home Screen. There is no store app. It shares sign-in with ADR-0028 and page rules with ADR-0029.
2. It does five things: shows what waits for this person, answers a question, approves or rejects a decision, requests a task, and shows **My work**: this person's own tasks, token use and activity, the same numbers as My work in the console (ADR-0029).
3. It feels like a chat app. Home greets the person, lists what waits, and keeps a box at the bottom to ask for work. A menu slides in from the left with the main pages and recent tasks. A question reads as a conversation, with suggested answers as buttons and the same box for a written one. It uses Zentri's own name, colours and type, and copies no other app's brand.
4. Every role may use it. The inbox and each action go through the existing `authorize()` rules (ADR-0009), with the person's current role. **The phone shows no one else's numbers, not even to a superadmin.** Comparing people stays in the console on a computer. A task or question still names the person it belongs to.
5. A request runs the same duplicate check as `zt` and Slack. A new request waits in the queue. The phone never starts an agent.
6. **A high-risk approval needs a passkey**, with user verification required, over a challenge bound to that decision and that choice. A person adds a passkey within 10 minutes of signing in. Rejecting needs none.
7. Notifications are off until the person turns them on. They cover items waiting for this person and the merge of a task they requested. A notification says what kind of item it is and in which project. It never carries the question, the task, a file name or a person's name.
8. The coordinator sends push only to a fixed list of push service hosts, since the browser supplies the address. It deletes a subscription that the service reports as gone, and on sign-out or removal.
9. The app stores no task data on the phone. Offline, it says that it cannot reach the server.
10. The phone must reach the server over HTTPS: a public address, or a private network such as Tailscale with a valid certificate. The documentation shows both.

## Consequences

- One codebase serves the console and the phone, and a team gets updates with its server.
- People must add the app to the Home Screen by hand on an iPhone. The setup page shows how.
- A server on a private network works only while the phone is on that network. Notifications still arrive, and opening one then fails with a clear message.
- The coordinator makes its first outbound calls to Apple and Google, for teams that turn notifications on.
- A person without a passkey on the phone approves high-risk decisions from the terminal, as today.

The build adds these rows to the threat model, each with a named test:

| Threat | Control |
| --- | --- |
| An unlocked or stolen phone approves a risky decision | Passkey with user verification, remote sign-out by removal or token revoke |
| A lost phone shows the whole team's activity | The phone pages return only the signed-in person's numbers |
| A lock screen shows private work | Kind and project only |
| A hostile push address makes the server call an internal host | Fixed host list, no redirects |
| A passkey response replayed for another decision | Challenge bound to the decision and the choice, single use |
| A stolen browser session adds its own passkey | Recent sign-in needed, the person is notified |

## Alternatives considered

- **Native iOS and Android apps.** Better notifications and store discovery. They need two store accounts, reviews, and a push relay run by Zentri, since a self-hosted server cannot hold the app's push keys. Worth another look after real use.
- **A wrapper around the web app.** It has the same relay problem for little gain.
- **The whole console on the phone.** Tables and team charts read badly on a small screen, and a lost phone would show everyone.
- **Slack only.** It exists and stays. Not every team uses Slack, and approvals there have no second check.
- **Email notifications.** The coordinator sends no email, and a reply by email proves little.
- **Approve without a passkey.** Faster, but a phone left on a table could approve a schema change.
