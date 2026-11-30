// SPDX-License-Identifier: Apache-2.0

// Package slack holds the coordinator side of the Slack bot (ADR-0010).
//
// A link ties one Slack user to one Zentri user. A single-use link code
// proves the Zentri side, and the bot's signed Slack request proves the Slack
// side. Resolve turns a linked Slack user back into a Zentri user, so the API
// can build a delegated principal for it.
//
// The delivery outbox carries user notices to Slack. notices.InsertUser, the
// one writer of a user notice, calls EnqueueUser to write a row in the
// notice's own transaction for a recipient with a link. The bot leases
// due rows and acknowledges each one with its lease ID. A lease that runs out
// makes the row due again, so delivery is at least once. Each row names the
// Slack user it was written for, so an unlink, or a link that replaces
// another, ends the user's pending rows.
//
// The coordinator holds no Slack credential and calls nothing outside.
package slack
