// SPDX-License-Identifier: Apache-2.0

// Package notify delivers the messages a change produces (ADR-0009 §7).
//
// A service collects messages in a Batch while it changes state. Commit
// writes them as in-app notices inside the change's own transaction, so a
// notice exists exactly when its change does. After the transaction commits,
// Notifier.Send hands each message to every registered Channel. A channel
// failure is logged and never fails the request.
//
// Slack is not a Channel. Commit writes a Slack outbox row for each user
// message whose recipient has a Slack link, in the same transaction as the
// notice, and the bot leases and acknowledges those rows (ADR-0010 section
// 6). The server registers no Channel. Channel delivery is best effort, at
// most once, and serves in-process uses and tests.
package notify
