// SPDX-License-Identifier: Apache-2.0

// Package license is the coordinator's license service (ADR-0013 section
// 11). It keeps the installed license in a one-row table, verifies it with
// pkg/license, and holds the current license in memory for ee/ to gate on.
//
// No core code path reads license state. Only the two admin routes and the
// warning loop do, so Zentri without a license behaves as it always has.
package license
