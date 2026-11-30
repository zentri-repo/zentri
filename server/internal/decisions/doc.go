// SPDX-License-Identifier: Apache-2.0

// Package decisions stores the decision records (ADRs) sessions propose and
// the reviews people give them (ADR-0009, sections 4 and 5).
//
// The server never lowers a decision's stated risk, and raises a low one to
// high when it names a risky area. A low decision is accepted at once. A
// high one stays proposed until one review by a lead or admin who does not
// own the proposing session. Who may review is the decisions.review rule in
// auth, and the decision_reviews table refuses a review by the proposer as
// well. Every proposal and review is audited in its own transaction.
package decisions
