// SPDX-License-Identifier: Apache-2.0

package client

import (
	"encoding/json"
	"time"

	"zentri.dev/zentri/pkg/symbols"
)

// The types below mirror the schemas in server/internal/api/openapi.yaml.
// They hold only the fields the CLI reads or prints. IDs stay strings: the
// CLI never computes with them.

// Intent statuses (IntentStatus).
const (
	IntentActive    = "active"
	IntentQueued    = "queued"
	IntentDone      = "done"
	IntentAbandoned = "abandoned"
	IntentMerged    = "merged"
	IntentWatching  = "watching"
	IntentEscalated = "escalated"
)

// Resolutions lists every Resolution the coordinator accepts.
var Resolutions = []string{"merge", "queue", "run_anyway", "fork", "join_as_watcher", "escalate"}

// Session statuses the CLI sets.
const (
	SessionRunning = "running"
	SessionDone    = "done"
	SessionFailed  = "failed"
)

// Notice kinds (NoticeKind).
const (
	NoticeIntentWatcher   = "intent_watcher"
	NoticeIntentEscalated = "intent_escalated"
	NoticeIntentUnblocked = "intent_unblocked"
	// The overlap kinds name both a session notice and an Overlap.
	NoticeOverlapPlan         = "overlap_plan"
	NoticeOverlapSymbol       = "overlap_symbol"
	NoticeSymbolNearDuplicate = "symbol_near_duplicate"
)

// TokenInfo describes a token. The CLI keeps no display prefix: it is the
// start of the secret and has no use here.
type TokenInfo struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// User is a member of the org.
type User struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Role   string `json:"role"`
}

// Redeemed is the answer to an invite redemption.
type Redeemed struct {
	Token     string    `json:"token"`
	TokenInfo TokenInfo `json:"token_info"`
	User      User      `json:"user"`
}

// ProbeStatus is what /healthz and /readyz answer (Status).
type ProbeStatus struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// Me describes the caller's token.
type Me struct {
	TokenID   string   `json:"token_id"`
	Kind      string   `json:"kind"`
	OrgID     string   `json:"org_id"`
	UserID    string   `json:"user_id,omitempty"`
	Handle    string   `json:"handle,omitempty"`
	Role      string   `json:"role,omitempty"`
	SessionID string   `json:"session_id,omitempty"`
	ProjectID string   `json:"project_id,omitempty"`
	Scopes    []string `json:"scopes"`
}

// ServerInfo is what the coordinator reports about itself.
type ServerInfo struct {
	Version  string `json:"version"`
	Embedder string `json:"embedder"`
}

// Project is a repository the org coordinates work on.
type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// EditsFailOpen lets an agent edit while the coordinator cannot be
	// reached. By default such an edit is denied.
	EditsFailOpen bool `json:"edits_fail_open"`
}

// MaxClaimPaths is the most paths one claim request may carry.
const MaxClaimPaths = 500

// ClaimInput is the body of a claim request. AlreadyEdited says the files
// are already written, as after a shell command or at commit time. A path
// another session holds then raises an unclaimed_edit notice for both.
type ClaimInput struct {
	Paths         []string `json:"paths"`
	AlreadyEdited bool     `json:"already_edited,omitempty"`
}

// Claim is a granted path.
type Claim struct {
	Path      string    `json:"path"`
	SessionID string    `json:"session_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Holder is the session that holds a denied path.
type Holder struct {
	SessionID     string    `json:"session_id"`
	UserID        string    `json:"user_id"`
	UserHandle    string    `json:"user_handle"`
	IntentID      string    `json:"intent_id,omitempty"`
	IntentSummary string    `json:"intent_summary,omitempty"`
	AcquiredAt    time.Time `json:"acquired_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// Denial is a path another session holds.
type Denial struct {
	Path   string `json:"path"`
	Holder Holder `json:"holder"`
}

// ClaimResult is the answer to a claim request. Digest holds the session's
// new notices and is empty when there are none.
type ClaimResult struct {
	Granted []Claim  `json:"granted"`
	Denied  []Denial `json:"denied"`
	Digest  string   `json:"digest,omitempty"`
}

// Session is an agent session.
type Session struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"project_id"`
	UserID          string     `json:"user_id"`
	UserHandle      string     `json:"user_handle"`
	IntentID        *string    `json:"intent_id"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	LastHeartbeatAt time.Time  `json:"last_heartbeat_at"`
	EndedAt         *time.Time `json:"ended_at"`
}

// Intent is a registered task.
type Intent struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"project_id"`
	UserID          string     `json:"user_id"`
	UserHandle      string     `json:"user_handle"`
	Status          string     `json:"status"`
	Class           string     `json:"class"`
	Resolution      *string    `json:"resolution"`
	MatchedIntentID *string    `json:"matched_intent_id"`
	ForkOf          *string    `json:"fork_of"`
	TicketRef       *string    `json:"ticket_ref"`
	TouchedAreas    []string   `json:"touched_areas"`
	NormalizedText  string     `json:"normalized_text"`
	Summary         *string    `json:"summary"`
	EmbeddingModel  *string    `json:"embedding_model"`
	Extractor       string     `json:"extractor"`
	DegradedSteps   []string   `json:"degraded_steps"`
	SessionID       *string    `json:"session_id"`
	CreatedAt       time.Time  `json:"created_at"`
	EndedAt         *time.Time `json:"ended_at"`
	RawPromptStored bool       `json:"raw_prompt_stored"`
}

// Extraction is what the coordinator read out of a prompt.
type Extraction struct {
	NormalizedText string   `json:"normalized_text"`
	Summary        *string  `json:"summary"`
	TouchedAreas   []string `json:"touched_areas"`
	TicketRef      *string  `json:"ticket_ref"`
	Extractor      string   `json:"extractor"`
}

// Candidate is existing work a task matched.
type Candidate struct {
	IntentID    string    `json:"intent_id"`
	Status      string    `json:"status"`
	UserHandle  string    `json:"user_handle"`
	Own         bool      `json:"own"`
	SessionID   *string   `json:"session_id"`
	TicketRef   *string   `json:"ticket_ref"`
	Summary     string    `json:"summary"`
	Class       string    `json:"class"`
	Score       float64   `json:"score"`
	Cosine      *float64  `json:"cosine"`
	SameTicket  bool      `json:"same_ticket"`
	AreaOverlap []string  `json:"area_overlap"`
	Reasons     []string  `json:"reasons"`
	CreatedAt   time.Time `json:"created_at"`
}

// IntentCheck is a classification and what the caller may do about it.
type IntentCheck struct {
	Classification string      `json:"classification"`
	Candidates     []Candidate `json:"candidates"`
	Choices        []string    `json:"choices"`
	DefaultChoice  *string     `json:"default_choice"`
	Degraded       bool        `json:"degraded"`
	DegradedSteps  []string    `json:"degraded_steps"`
	Extraction     Extraction  `json:"extraction"`
	EmbeddingModel string      `json:"embedding_model"`
	DedupWindowHit bool        `json:"dedup_window_hit"`
}

// RegisterInput is the body of a registration.
type RegisterInput struct {
	Prompt        string  `json:"prompt"`
	ForkOf        *string `json:"fork_of,omitempty"`
	Resolution    string  `json:"resolution,omitempty"`
	AcceptDefault bool    `json:"accept_default,omitempty"`
}

// CodeIntentNotQueued is the error code of starting an intent that is not
// queued.
const CodeIntentNotQueued = "intent_not_queued"

// Reasons a registration did not happen.
const (
	ReasonResolutionRequired   = "resolution_required"
	ReasonResolutionNotAllowed = "resolution_not_allowed"
)

// IntentRegistered is the answer to a registration, stored (201) or not
// (409). Token is the session token of an active intent and is secret.
type IntentRegistered struct {
	Registered bool        `json:"registered"`
	Reason     string      `json:"reason,omitempty"`
	Check      IntentCheck `json:"check"`
	Intent     *Intent     `json:"intent"`
	Session    *Session    `json:"session"`
	Token      string      `json:"token,omitempty"`
	TokenInfo  *TokenInfo  `json:"token_info,omitempty"`
}

// UserNotice is a notice for the caller: someone watches their work, an
// escalation needs a lead, or queued work can start.
type UserNotice struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
	AckedAt   *time.Time      `json:"acked_at,omitempty"`
}

// IntentUnblocked is the payload of an intent_unblocked notice: the
// caller's queued intent IntentID waited on WaitedOn, which ended.
type IntentUnblocked struct {
	IntentID       string `json:"intent_id"`
	Summary        string `json:"summary"`
	WaitedOn       string `json:"waited_on"`
	WaitedOnStatus string `json:"waited_on_status"`
}

// WaitedOn is the intent a started intent was queued behind.
type WaitedOn struct {
	IntentID string `json:"intent_id"`
	Status   string `json:"status"`
}

// IntentStarted is the answer to starting a queued intent: an active
// registration, plus the intent it waited on when it had one.
type IntentStarted struct {
	IntentRegistered
	WaitedOn *WaitedOn `json:"waited_on,omitempty"`
}

// Snapshot limits.
const (
	MaxSnapshotNumstat = 5000
	MaxSnapshotPatch   = 512 << 10 // bytes of Patch
)

// NumstatEntry is one changed file in a snapshot. A binary file has Added
// and Deleted 0.
type NumstatEntry struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
}

// SnapshotInput is the body of a snapshot: the session's whole change
// against its base commit, with the public symbols it adds or changes.
type SnapshotInput struct {
	BaseCommit     string           `json:"base_commit"`
	Numstat        []NumstatEntry   `json:"numstat"`
	Symbols        []symbols.Symbol `json:"symbols"`
	Patch          string           `json:"patch"`
	PatchTruncated bool             `json:"patch_truncated"`
}

// Where the other side of an Overlap comes from.
const (
	SourceSnapshot = "snapshot"
	SourcePlan     = "plan" // another session's current plan; the path is empty
)

// SymbolRef names a symbol in an overlap. Source is set on the other side
// only.
type SymbolRef struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Source string `json:"source,omitempty"`
}

// Overlap is a symbol of this snapshot that another session also has:
// Kind NoticeOverlapSymbol for the same name, NoticeSymbolNearDuplicate for
// a similar one.
type Overlap struct {
	Kind       string    `json:"kind"`
	SessionID  string    `json:"session_id"`
	UserHandle string    `json:"user_handle"`
	Symbol     SymbolRef `json:"symbol"`
	Other      SymbolRef `json:"other"`
	Similarity float64   `json:"similarity"`
}

// SnapshotResult is the answer to a snapshot.
type SnapshotResult struct {
	SnapshotID string    `json:"snapshot_id"`
	CreatedAt  time.Time `json:"created_at"`
	Redacted   bool      `json:"redacted"`
	Overlaps   []Overlap `json:"overlaps"`
	Digest     string    `json:"digest,omitempty"`
}
