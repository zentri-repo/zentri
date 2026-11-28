// SPDX-License-Identifier: Apache-2.0

// Package mcp serves the coordinator's tools over MCP (ADR-0007). It is a
// thin adapter. Each tool names the actions it authorizes and calls the same
// service functions as its REST route, so the business logic stays in the
// services. The caller authenticates the session token before Serve.
package mcp
