// SPDX-License-Identifier: Apache-2.0

// Package license verifies Zentri license files offline and computes their
// status at a given time (ADR-0013). It is pure Go with no coordinator
// dependency, so ee/ packages may import it. Status.Allows is the only gate
// ee/ gets.
//
// A license file is one JSON envelope:
//
//	{"v":1,"kid":"<16 hex>","claims":"<base64url>","sig":"<base64url>"}
//
// sig is an Ed25519 signature over "zentri-license-v1." followed by the
// claims string exactly as the file holds it, so no JSON is ever
// re-serialized before verifying.
package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// MaxFileBytes bounds a license file. Real files are well under 1 KiB.
const MaxFileBytes = 16 << 10

// signedPrefix keeps the signing key from signing anything else by accident.
const signedPrefix = "zentri-license-v1."

// Window is both how long before expiry a license is expiring and how long
// after expiry its grace lasts.
const Window = 30 * 24 * time.Hour

// maxSafeInt is JavaScript's Number.MAX_SAFE_INTEGER. The Worker refuses
// larger numbers, so the verifier does too.
const maxSafeInt = 1<<53 - 1

// Errors Verify returns. Each one means the file does not unlock anything.
var (
	ErrTooLarge           = errors.New("the license file is over 16 KiB")
	ErrMalformed          = errors.New("the license file is malformed")
	ErrUnsupportedVersion = errors.New("the license file's format version is not supported")
	ErrUnknownKey         = errors.New("the license is signed by a key this build does not trust")
	ErrBadSignature       = errors.New("the license signature does not verify")
)

// Tier is a license's commercial tier.
type Tier string

// Tiers.
const (
	TierTeam     Tier = "team"
	TierBusiness Tier = "business"
)

// Feature names an ee/ feature a license may unlock (ADR-0002).
type Feature string

// Features this build knows.
const (
	FeatureSSO              Feature = "sso"
	FeatureSCIM             Feature = "scim"
	FeatureAuditExport      Feature = "audit_export"
	FeatureMultiOrg         Feature = "multi_org"
	FeatureApprovalPolicies Feature = "approval_policies"
	FeatureSlackAdvanced    Feature = "slack_advanced"
	FeatureAnalytics        Feature = "analytics"
)

// known lists the features this build knows, in ADR-0002 order.
var known = []Feature{
	FeatureSSO, FeatureSCIM, FeatureAuditExport, FeatureMultiOrg,
	FeatureApprovalPolicies, FeatureSlackAdvanced, FeatureAnalytics,
}

// Phase is where a license stands at a given time.
type Phase string

// Phases, in the order a license passes through them.
const (
	PhaseNone     Phase = "none"     // no license
	PhaseActive   Phase = "active"   // more than Window before expiry
	PhaseExpiring Phase = "expiring" // Window or less before expiry
	PhaseGrace    Phase = "grace"    // expired, up to Window ago
	PhaseLapsed   Phase = "lapsed"   // expired more than Window ago
)

// License is a verified license. Only Verify makes one, so every License
// carries a good signature and well-formed claims.
type License struct {
	id, org, orgName string
	tier             Tier
	seats            int64
	issuedAt         time.Time
	expiresAt        time.Time
	features         []Feature
	keyID            string
}

// ID is the license ID, the lid claim.
func (l License) ID() string { return l.id }

// OrgID is the accounts site's org ID, the org claim.
func (l License) OrgID() string { return l.org }

// OrgName is the org's name, which may be empty.
func (l License) OrgName() string { return l.orgName }

// Tier is the license's tier.
func (l License) Tier() Tier { return l.tier }

// Seats is the number of human users the license covers. It is shown, not
// enforced.
func (l License) Seats() int64 { return l.seats }

// IssuedAt is when the license was signed.
func (l License) IssuedAt() time.Time { return l.issuedAt }

// ExpiresAt is when the license expires. Its grace runs Window longer.
func (l License) ExpiresAt() time.Time { return l.expiresAt }

// GraceEndsAt is when the license lapses.
func (l License) GraceEndsAt() time.Time { return l.expiresAt.Add(Window) }

// Features lists the features the license names that this build knows, in
// ADR-0002 order. A name this build does not know is left out.
func (l License) Features() []Feature { return slices.Clone(l.features) }

// KeyID is the ID of the key that signed the license.
func (l License) KeyID() string { return l.keyID }

// envelope is the file's outer JSON. Fields other than v are decoded only
// once v is known.
type envelope struct {
	Kid    *string `json:"kid"`
	Claims *string `json:"claims"`
	Sig    *string `json:"sig"`
}

// wireClaims are the signed claims. Pointers tell a missing claim from a
// zero one. Unknown claims are ignored (ADR-0013 section 9).
type wireClaims struct {
	LID      *string   `json:"lid"`
	Org      *string   `json:"org"`
	OrgName  *string   `json:"org_name"`
	Tier     *string   `json:"tier"`
	Seats    *int64    `json:"seats"`
	IAT      *int64    `json:"iat"`
	EXP      *int64    `json:"exp"`
	Features *[]string `json:"features"`
}

// Verify parses file and checks its signature against keys. It reads the
// claims only after the signature verifies. Every error wraps one of the
// Err values.
func Verify(file []byte, keys Keys) (License, error) {
	if len(file) > MaxFileBytes {
		return License{}, ErrTooLarge
	}
	var outer map[string]json.RawMessage
	if json.Unmarshal(file, &outer) != nil {
		return License{}, fmt.Errorf("%w: not a JSON object", ErrMalformed)
	}
	var v int
	if raw, ok := outer["v"]; !ok || json.Unmarshal(raw, &v) != nil {
		return License{}, fmt.Errorf("%w: no integer v", ErrMalformed)
	}
	if v != 1 {
		return License{}, ErrUnsupportedVersion
	}
	var env envelope
	if json.Unmarshal(file, &env) != nil || env.Kid == nil || env.Claims == nil || env.Sig == nil {
		return License{}, fmt.Errorf("%w: kid, claims, and sig must be strings", ErrMalformed)
	}
	pub, ok := keys[*env.Kid]
	if !ok {
		return License{}, ErrUnknownKey
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(*env.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return License{}, fmt.Errorf("%w: sig is not a base64url Ed25519 signature", ErrMalformed)
	}
	if !ed25519.Verify(pub, []byte(signedPrefix+*env.Claims), sig) {
		return License{}, ErrBadSignature
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(*env.Claims)
	if err != nil {
		return License{}, fmt.Errorf("%w: claims are not base64url", ErrMalformed)
	}
	l, err := parseClaims(raw)
	if err != nil {
		return License{}, err
	}
	l.keyID = *env.Kid
	return l, nil
}

// parseClaims checks the claims the way the Worker's parseClaims does, but
// keeps only the features this build knows.
func parseClaims(raw []byte) (License, error) {
	var c wireClaims
	if json.Unmarshal(raw, &c) != nil {
		return License{}, fmt.Errorf("%w: claims are not a JSON object of the expected types", ErrMalformed)
	}
	bad := func(what string) (License, error) {
		return License{}, fmt.Errorf("%w: claims: %s", ErrMalformed, what)
	}
	switch {
	case c.LID == nil || *c.LID == "":
		return bad("lid must be a non-empty string")
	case c.Org == nil || *c.Org == "":
		return bad("org must be a non-empty string")
	case c.OrgName == nil:
		return bad("org_name must be a string")
	case c.Tier == nil || (Tier(*c.Tier) != TierTeam && Tier(*c.Tier) != TierBusiness):
		return bad("tier must be team or business")
	case !positive(c.Seats):
		return bad("seats must be a positive integer")
	case !positive(c.IAT):
		return bad("iat must be a positive integer")
	case !positive(c.EXP):
		return bad("exp must be a positive integer")
	case *c.EXP <= *c.IAT:
		return bad("exp must be after iat")
	case c.Features == nil:
		return bad("features must be an array of strings")
	}
	l := License{
		id: *c.LID, org: *c.Org, orgName: *c.OrgName, tier: Tier(*c.Tier), seats: *c.Seats,
		issuedAt: time.Unix(*c.IAT, 0).UTC(), expiresAt: time.Unix(*c.EXP, 0).UTC(),
	}
	for _, f := range known {
		if slices.Contains(*c.Features, string(f)) {
			l.features = append(l.features, f)
		}
	}
	return l, nil
}

func positive(n *int64) bool { return n != nil && *n > 0 && *n <= maxSafeInt }

// Status is a license's standing at one time. The zero Status has no
// license, so it allows nothing.
type Status struct {
	license *License
	phase   Phase
}

// StatusAt computes l's status at now. A nil l is PhaseNone.
func StatusAt(l *License, now time.Time) Status {
	if l == nil {
		return Status{}
	}
	exp := l.expiresAt
	var p Phase
	switch {
	case now.Before(exp.Add(-Window)):
		p = PhaseActive
	case now.Before(exp):
		p = PhaseExpiring
	case now.Before(exp.Add(Window)):
		p = PhaseGrace
	default:
		p = PhaseLapsed
	}
	return Status{license: l, phase: p}
}

// Phase is the status's phase.
func (s Status) Phase() Phase {
	if s.license == nil {
		return PhaseNone
	}
	return s.phase
}

// License returns the license, if there is one.
func (s Status) License() (License, bool) {
	if s.license == nil {
		return License{}, false
	}
	return *s.license, true
}

// Enabled reports whether ee/ features are on: the phase is active,
// expiring, or grace.
func (s Status) Enabled() bool {
	switch s.Phase() {
	case PhaseActive, PhaseExpiring, PhaseGrace:
		return true
	}
	return false
}

// Allows reports whether ee/ may run feature f. It is the only gate ee/ gets.
func (s Status) Allows(f Feature) bool {
	return s.Enabled() && slices.Contains(s.license.features, f)
}
