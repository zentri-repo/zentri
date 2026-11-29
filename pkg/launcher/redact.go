// SPDX-License-Identifier: Apache-2.0

package launcher

// Redacted replaces a token in text that RedactTokens cleaned.
const Redacted = "[REDACTED]"

// RedactTokens replaces every Zentri token and invite code in s with
// Redacted. It matches what Launch refuses in a Spec. The kind prefix goes
// too, so the result never looks like a token.
func RedactTokens(s string) string {
	return tokenPattern.ReplaceAllString(s, Redacted)
}
