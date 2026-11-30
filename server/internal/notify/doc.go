// SPDX-License-Identifier: Apache-2.0

// Package notify delivers the messages a change produces (ADR-0009 §7).
//
// A service collects messages in a Batch while it changes state. Commit
// writes them as in-app notices inside the change's own transaction, so a
// notice exists exactly when its change does. After the transaction commits,
// Notifier.Send hands each message to every registered Channel, such as a
// Slack bot. A channel failure is logged and never fails the request.
//
// Slice A registers no external channel. The in-app notices are the
// durable record. Channel delivery is best effort, at most once.
package notify
