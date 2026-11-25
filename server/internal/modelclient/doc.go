// SPDX-License-Identifier: Apache-2.0

// Package modelclient holds the outbound model adapters of the intent
// pipeline (ADR-0006): embedders for Ollama and OpenAI-compatible servers,
// and an OpenAI-compatible chat client that extracts an intent from a task
// prompt.
//
// Every response is parsed against a strict shape here, at the boundary.
// Redirects are refused, response bodies are capped, and API keys never
// appear in errors. The package does no logging.
package modelclient
