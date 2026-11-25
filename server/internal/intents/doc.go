// SPDX-License-Identifier: Apache-2.0

// Package intents compares a new task with a project's existing work before
// an agent runs, and registers it atomically (ADR-0006).
//
// The pipeline has four steps. Extract turns the prompt into normalized text,
// touched areas, and a ticket reference. Embed turns the normalized text into
// a 768-dimension vector. Match finds candidate intents by vector, ticket, and
// area. Classify labels the result new, active_duplicate, already_done, or
// partial_overlap. The heuristic extractor and the hash embedder need no
// network, so the pipeline always answers, in degraded mode if a configured
// model fails.
package intents
