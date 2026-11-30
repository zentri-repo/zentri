// SPDX-License-Identifier: Apache-2.0

// Package router picks a cheap or a frontier model for a session from its
// prompt (ADR-0011). Rules decide, an optional model call breaks ties, and
// the CLI applies the result as the agent's own model flag. Nothing here
// sees model traffic or credentials.
package router
