// SPDX-License-Identifier: Apache-2.0

// Package domain holds the coordinator's enumerations. Each one mirrors a
// named CHECK constraint in server/migrations, and TestEnumsMatchMigrations
// fails when the two lists drift.
package domain

import (
	"slices"

	"zentri.dev/zentri/pkg/symbols"
)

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

// NoticeKind is the type of a notice delivered to a session or a user.
type NoticeKind string

// Notice kinds.
const (
	// NoticeClaimConflict tells a session that another session wanted a path
	// it holds, or holds a path it wanted.
	NoticeClaimConflict NoticeKind = "claim_conflict"
	// NoticeIntentEscalated tells a lead that a user escalated a duplicate.
	NoticeIntentEscalated NoticeKind = "intent_escalated"
	// NoticeIntentWatcher tells an intent's owner that someone joined it as a
	// watcher instead of starting the same work.
	NoticeIntentWatcher NoticeKind = "intent_watcher"
	// NoticeUnclaimedEdit tells two sessions that one of them edited a path
	// the other holds, before it asked for the claim (ADR-0007).
	NoticeUnclaimedEdit NoticeKind = "unclaimed_edit"
	// NoticeNote carries a short message one session posted to another.
	NoticeNote NoticeKind = "note"
	// NoticeOverlapSymbol tells two sessions that both change a public
	// symbol of the same kind and normalized name.
	NoticeOverlapSymbol NoticeKind = "overlap_symbol"
	// NoticeOverlapPlan tells a session that another session's new plan
	// overlaps its claims, plan, or diff.
	NoticeOverlapPlan NoticeKind = "overlap_plan"
	// NoticeSymbolNearDuplicate tells two sessions that they add public
	// symbols with nearly the same name.
	NoticeSymbolNearDuplicate NoticeKind = "symbol_near_duplicate"
	// NoticeIntentUnblocked tells a user that the intent their queued intent
	// waited on has ended.
	NoticeIntentUnblocked NoticeKind = "intent_unblocked"
)

// NoticeKinds mirrors notices_kind_check.
var NoticeKinds = []NoticeKind{
	NoticeClaimConflict, NoticeIntentEscalated, NoticeIntentWatcher, NoticeUnclaimedEdit, NoticeNote,
	NoticeOverlapSymbol, NoticeOverlapPlan, NoticeSymbolNearDuplicate, NoticeIntentUnblocked,
}

// SymbolKinds mirrors session_symbols_kind_check. Package symbols owns the
// list, because the CLI's parsers produce the records.
var SymbolKinds = symbols.Kinds

// IntentStatus is an intent's lifecycle state (ADR-0006).
type IntentStatus string

// Intent states. Merged, watching, and escalated intents never run an agent.
const (
	IntentActive    IntentStatus = "active"
	IntentQueued    IntentStatus = "queued"
	IntentDone      IntentStatus = "done"
	IntentAbandoned IntentStatus = "abandoned"
	IntentMerged    IntentStatus = "merged"
	IntentWatching  IntentStatus = "watching"
	IntentEscalated IntentStatus = "escalated"
)

// IntentStatuses mirrors intents_status_check.
var IntentStatuses = []IntentStatus{
	IntentActive, IntentQueued, IntentDone, IntentAbandoned,
	IntentMerged, IntentWatching, IntentEscalated,
}

// Valid reports whether s is a known state.
func (s IntentStatus) Valid() bool { return slices.Contains(IntentStatuses, s) }

// Terminal reports whether s ends the intent.
func (s IntentStatus) Terminal() bool {
	return s == IntentDone || s == IntentAbandoned || s == IntentMerged
}

// Matchable reports whether new intents are compared against one in state s.
func (s IntentStatus) Matchable() bool {
	return s == IntentActive || s == IntentQueued || s == IntentDone
}

// IntentClass is the result of comparing a new intent with existing work.
type IntentClass string

// Classes, from least to most blocking.
const (
	ClassNew             IntentClass = "new"
	ClassPartialOverlap  IntentClass = "partial_overlap"
	ClassAlreadyDone     IntentClass = "already_done"
	ClassActiveDuplicate IntentClass = "active_duplicate"
)

// IntentClasses mirrors intents_class_check, least blocking first.
var IntentClasses = []IntentClass{ClassNew, ClassPartialOverlap, ClassAlreadyDone, ClassActiveDuplicate}

// Valid reports whether c is a known class.
func (c IntentClass) Valid() bool { return slices.Contains(IntentClasses, c) }

// Rank orders classes: a higher rank wins when candidates disagree.
func (c IntentClass) Rank() int { return slices.Index(IntentClasses, c) }

// Resolution is what the caller chose to do about a match.
type Resolution string

// Resolutions. ResolutionNone registers a new intent and is valid only when
// the class is new.
const (
	ResolutionNone          Resolution = ""
	ResolutionMerge         Resolution = "merge"
	ResolutionQueue         Resolution = "queue"
	ResolutionRunAnyway     Resolution = "run_anyway"
	ResolutionFork          Resolution = "fork"
	ResolutionJoinAsWatcher Resolution = "join_as_watcher"
	ResolutionEscalate      Resolution = "escalate"
)

// Resolutions mirrors intents_resolution_check. It leaves out ResolutionNone,
// which is stored as NULL.
var Resolutions = []Resolution{
	ResolutionMerge, ResolutionQueue, ResolutionRunAnyway, ResolutionFork,
	ResolutionJoinAsWatcher, ResolutionEscalate,
}

// Valid reports whether r is a known resolution or ResolutionNone.
func (r Resolution) Valid() bool { return r == ResolutionNone || slices.Contains(Resolutions, r) }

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
