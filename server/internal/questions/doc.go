// SPDX-License-Identifier: Apache-2.0

// Package questions lets a session ask a person a structured question
// (ADR-0009, sections 1 to 3).
//
// A question goes to one recipient by kind: a product question to the person
// who asked for the work, a technical one to the session's owner. Anyone at
// or above the kind's floor may answer. The recipient reads it phrased for
// their level by a deterministic template, or by an optional model for a
// plain reader. A person's answer is reused for a later question in the same
// project whose embedding is close enough, under the same model-only rule
// intents follow. The ask never waits: it returns pending, and the answer
// reaches the session as a notice. A sweep reminds, escalates, and expires
// open questions.
package questions
