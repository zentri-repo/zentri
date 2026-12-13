// SPDX-License-Identifier: Apache-2.0

package telemetry

import "regexp"

// secretPattern matches Zentri bearer tokens (zt_u_, zt_s_, zt_a_, zt_i_,
// zt_r_, zt_b_), invite codes (ztinv_) and device codes (ztjoin_), per
// ADR-0003, ADR-0028 and threat T8.
var secretPattern = regexp.MustCompile(`(zt_[usairb]_|ztinv_|ztjoin_)[0-9A-Za-z]+`)

// Redacted replaces the secret part of a token.
const Redacted = "[REDACTED]"

// Redact replaces every token or invite code in s. The kind prefix stays, so
// a reader can still tell which kind of credential leaked.
func Redact(s string) string {
	return secretPattern.ReplaceAllString(s, "${1}"+Redacted)
}

// ContainsSecret reports whether s holds a token or invite code.
func ContainsSecret(s string) bool { return secretPattern.MatchString(s) }
