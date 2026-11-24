// SPDX-License-Identifier: Apache-2.0

// Package domain holds the coordinator's enumerations. Each one mirrors a
// named CHECK constraint in server/migrations, and TestEnumsMatchMigrations
// fails when the two lists drift.
package domain

import "slices"

// Role is a user's role. Roles are ordered: each one can do what the roles
// before it can.
type Role string

// Roles, lowest first.
const (
	RoleViewer    Role = "viewer"
	RoleRequester Role = "requester"
	RoleEngineer  Role = "engineer"
	RoleLead      Role = "lead"
	RoleAdmin     Role = "admin"
)

// Roles lists every role, lowest first. Mirrors users_role_check.
var Roles = []Role{RoleViewer, RoleRequester, RoleEngineer, RoleLead, RoleAdmin}

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return slices.Contains(Roles, r) }

// AtLeast reports whether r ranks at or above floor. Unknown roles rank below
// every known role.
func (r Role) AtLeast(floor Role) bool {
	return slices.Index(Roles, r) >= slices.Index(Roles, floor) && r.Valid()
}

// SessionStatus is a session's lifecycle state. The allowed transitions live
// in package sessions.
type SessionStatus string

// Session states.
const (
	SessionStarting     SessionStatus = "starting"
	SessionRunning      SessionStatus = "running"
	SessionWaitingHuman SessionStatus = "waiting_human"
	SessionIdle         SessionStatus = "idle"
	SessionDone         SessionStatus = "done"
	SessionFailed       SessionStatus = "failed"
	SessionAbandoned    SessionStatus = "abandoned"
)

// SessionStatuses lists every state. Mirrors sessions_status_check.
var SessionStatuses = []SessionStatus{
	SessionStarting, SessionRunning, SessionWaitingHuman, SessionIdle,
	SessionDone, SessionFailed, SessionAbandoned,
}

// Valid reports whether s is a known state.
func (s SessionStatus) Valid() bool { return slices.Contains(SessionStatuses, s) }

// Terminal reports whether s ends the session.
func (s SessionStatus) Terminal() bool {
	return s == SessionDone || s == SessionFailed || s == SessionAbandoned
}

// ClaimMode is how a session holds a path. v1 has only write claims.
type ClaimMode string

// ClaimWrite is an exclusive write claim.
const ClaimWrite ClaimMode = "write"

// ClaimModes mirrors file_claims_mode_check.
var ClaimModes = []ClaimMode{ClaimWrite}

// ReleaseReason records why a claim ended.
type ReleaseReason string

// Release reasons.
const (
	ReleaseExplicit     ReleaseReason = "explicit"
	ReleaseSessionEnd   ReleaseReason = "session_end"
	ReleaseExpired      ReleaseReason = "expired"
	ReleaseWaitingHuman ReleaseReason = "waiting_human"
)

// ReleaseReasons mirrors file_claims_release_reason_check.
var ReleaseReasons = []ReleaseReason{ReleaseExplicit, ReleaseSessionEnd, ReleaseExpired, ReleaseWaitingHuman}

// NoticeKind is the type of a notice delivered to a session.
type NoticeKind string

// NoticeClaimConflict tells a session that another session wanted a path it
// holds, or holds a path it wanted.
const NoticeClaimConflict NoticeKind = "claim_conflict"

// NoticeKinds mirrors notices_kind_check.
var NoticeKinds = []NoticeKind{NoticeClaimConflict}

// TokenKind is the kind of a bearer token (ADR-0003).
type TokenKind string

// Token kinds.
const (
	TokenUser        TokenKind = "user"
	TokenSession     TokenKind = "session"
	TokenAdmin       TokenKind = "admin"
	TokenIntegration TokenKind = "integration"
)

// TokenKinds mirrors tokens_kind_check.
var TokenKinds = []TokenKind{TokenUser, TokenSession, TokenAdmin, TokenIntegration}

// ActorKind is who made a change recorded in the audit log.
type ActorKind string

// Actor kinds. ActorSystem is the coordinator itself, for example the
// abandoned-session sweeper.
const (
	ActorUser        ActorKind = "user"
	ActorSession     ActorKind = "session"
	ActorAdmin       ActorKind = "admin"
	ActorIntegration ActorKind = "integration"
	ActorSystem      ActorKind = "system"
)

// ActorKinds mirrors audit_log_actor_kind_check.
var ActorKinds = []ActorKind{ActorUser, ActorSession, ActorAdmin, ActorIntegration, ActorSystem}
