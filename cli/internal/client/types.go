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
	// Questions and decisions (ADR-0009).
	NoticeQuestionAsked     = "question_asked"
	NoticeQuestionEscalated = "question_escalated"
	NoticeQuestionAnswered  = "question_answered"
	NoticeQuestionExpired   = "question_expired"
	NoticeDecisionPending   = "decision_pending"
	NoticeDecisionDecided   = "decision_decided"
)

// TokenInfo describes a token. The CLI keeps no display prefix: it is the
// start of the secret and has no use here.
type TokenInfo struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// User is a member of the org. A nil SkillLevel means the role decides how
// questions are phrased for them.
type User struct {
	ID         string  `json:"id"`
	Handle     string  `json:"handle"`
	Role       string  `json:"role"`
	SkillLevel *string `json:"skill_level,omitempty"`
}

// SkillLevels are the levels PUT /v1/users/{user_id}/skill-level takes.
var SkillLevels = []string{"plain", "technical"}

// Invite is a one-time code its user exchanges for a user token.
type Invite struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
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
	// CaseInsensitivePaths makes README.md and readme.md one path in claims.
	CaseInsensitivePaths bool `json:"case_insensitive_paths"`
	// EditsFailOpen lets an agent edit while the coordinator cannot be
	// reached. By default such an edit is denied.
	EditsFailOpen bool `json:"edits_fail_open"`
	// ContextBudgetBytes is how many bytes of knowledge-base results each
	// of the project's sessions may receive (ADR-0024, F2).
	ContextBudgetBytes int64 `json:"context_budget_bytes"`
}

// ProjectInput is a new project.
type ProjectInput struct {
	Name                 string `json:"name"`
	CaseInsensitivePaths bool   `json:"case_insensitive_paths"`
	EditsFailOpen        bool   `json:"edits_fail_open"`
}

// ProjectUpdate changes a project's settings. A nil field keeps its value.
type ProjectUpdate struct {
	EditsFailOpen      *bool  `json:"edits_fail_open,omitempty"`
	ContextBudgetBytes *int64 `json:"context_budget_bytes,omitempty"`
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
	// Route asks the model router for a model (ADR-0011).
	Route *RouteRequest `json:"route,omitempty"`
	// SkillsVersion is the skill version of the kit the session will run
	// (ADR-0023), or empty when the agent's kit has no skills.
	SkillsVersion string `json:"skills_version,omitempty"`
}

// Credentials an agent may run on, as the model router hears them. Only an
// API key session gets a routed model.
const (
	AuthAPIKey       = "api_key"
	AuthSubscription = "subscription"
)

// RouteRequest names the agent and what it authenticates with. The
// coordinator reads no credential, only this declaration.
type RouteRequest struct {
	Agent string `json:"agent"`
	Auth  string `json:"auth"`
}

// Route is the model router's decision. Model is set only when the route
// applies one. Skipped says why it applied none.
type Route struct {
	Agent      string `json:"agent"`
	Auth       string `json:"auth"`
	Tier       string `json:"tier,omitempty"`
	Model      string `json:"model,omitempty"`
	Rule       string `json:"rule,omitempty"`
	Classifier string `json:"classifier,omitempty"`
	Skipped    string `json:"skipped,omitempty"`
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
	Route      *Route      `json:"route,omitempty"`
}

// Notice is a notice for one session. Text is the coordinator's one-line
// rendering, built from other sessions' input, so it is untrusted.
type Notice struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	Count     int       `json:"count"`
	CreatedAt time.Time `json:"created_at"`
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
	// DocSimilarity is set on a near duplicate whose doc comments matched.
	DocSimilarity *float64 `json:"doc_similarity,omitempty"`
}

// SnapshotResult is the answer to a snapshot.
type SnapshotResult struct {
	SnapshotID string    `json:"snapshot_id"`
	CreatedAt  time.Time `json:"created_at"`
	Redacted   bool      `json:"redacted"`
	Overlaps   []Overlap `json:"overlaps"`
	Digest     string    `json:"digest,omitempty"`
}

// The question, decision, and stats types hold every field of their schema:
// `--json` prints them back whole.

// UserRef names a user.
type UserRef struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
}

// Question statuses.
const (
	QuestionOpen     = "open"
	QuestionAnswered = "answered"
	QuestionExpired  = "expired"
)

// QuestionStatuses lists every question status.
var QuestionStatuses = []string{QuestionOpen, QuestionAnswered, QuestionExpired}

// AnswerReuse is the Source of an answer copied from an earlier answer a
// person gave.
const AnswerReuse = "reuse"

// Error codes of answering and reviewing.
const (
	CodeQuestionClosed      = "question_closed"
	CodeDecisionNotProposed = "decision_not_proposed"
	CodeForbidden           = "forbidden"
)

// ReusedFrom is the person's answer a reused answer copies.
type ReusedFrom struct {
	AnswerID   string  `json:"answer_id"`
	QuestionID string  `json:"question_id"`
	Similarity float64 `json:"similarity"`
}

// Answer is the one answer a question takes. Option counts from 1 and is 0
// for free text. Text holds the free text or the chosen option's text.
type Answer struct {
	ID         string      `json:"id"`
	Source     string      `json:"source"`
	AnsweredBy *UserRef    `json:"answered_by,omitempty"`
	Option     int         `json:"option,omitempty"`
	Text       string      `json:"text"`
	Redacted   bool        `json:"redacted"`
	ReusedFrom *ReusedFrom `json:"reused_from,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
}

// Question is a question an agent asked a person. Text is the agent's words
// and the record. PhrasedText is what the recipient reads first.
type Question struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	SessionID   string     `json:"session_id"`
	IntentID    *string    `json:"intent_id"`
	Kind        string     `json:"kind"`
	Status      string     `json:"status"`
	Blocking    bool       `json:"blocking"`
	Text        string     `json:"text"`
	Context     string     `json:"context,omitempty"`
	Options     []string   `json:"options"`
	PhrasedText string     `json:"phrased_text"`
	PhrasedFor  string     `json:"phrased_for"`
	PhrasedBy   string     `json:"phrased_by"`
	Redacted    bool       `json:"redacted"`
	AskedBy     UserRef    `json:"asked_by"`
	Recipient   UserRef    `json:"recipient"`
	AnswerFloor string     `json:"answer_floor"`
	CreatedAt   time.Time  `json:"created_at"`
	RemindAt    time.Time  `json:"remind_at"`
	EscalateAt  time.Time  `json:"escalate_at"`
	ExpireAt    time.Time  `json:"expire_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	Answer      *Answer    `json:"answer,omitempty"`
}

// QuestionQuery filters a project's questions. Empty Statuses means the
// server's default, open. Zero Limit means its default.
type QuestionQuery struct {
	Statuses   []string
	Answerable bool // only questions the caller's role may answer
	Mine       bool // only questions sent to the caller
	Limit      int
}

// MaxQuestionList is the most questions one list returns.
const MaxQuestionList = 200

// AnswerInput is an answer: an Option counted from 1, or free Text.
type AnswerInput struct {
	Option int    `json:"option,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Decision statuses.
const (
	DecisionProposed   = "proposed"
	DecisionAccepted   = "accepted"
	DecisionRejected   = "rejected"
	DecisionSuperseded = "superseded"
)

// DecisionStatuses lists every decision status.
var DecisionStatuses = []string{DecisionProposed, DecisionAccepted, DecisionRejected, DecisionSuperseded}

// Review verdicts.
const (
	VerdictApproved = "approved"
	VerdictRejected = "rejected"
)

// Review is the one review a decision takes.
type Review struct {
	ID        string    `json:"id"`
	Reviewer  UserRef   `json:"reviewer"`
	Verdict   string    `json:"verdict"`
	Comment   string    `json:"comment,omitempty"`
	Redacted  bool      `json:"redacted"`
	CreatedAt time.Time `json:"created_at"`
}

// Decision is a decision record an agent proposed. RiskReason says why the
// server raised RiskStated to Risk, and is empty when it kept it.
type Decision struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"project_id"`
	SessionID    string     `json:"session_id"`
	IntentID     *string    `json:"intent_id"`
	ProposedBy   UserRef    `json:"proposed_by"`
	Title        string     `json:"title"`
	Context      string     `json:"context"`
	Decision     string     `json:"decision"`
	Consequences string     `json:"consequences"`
	Alternatives string     `json:"alternatives,omitempty"`
	Risk         string     `json:"risk"`
	RiskStated   string     `json:"risk_stated"`
	RiskReason   string     `json:"risk_reason,omitempty"`
	Status       string     `json:"status"`
	Supersedes   *string    `json:"supersedes"`
	Redacted     bool       `json:"redacted"`
	CreatedAt    time.Time  `json:"created_at"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	Review       *Review    `json:"review,omitempty"`
	Score        *float64   `json:"score,omitempty"`
}

// DecisionQuery filters a project's decisions. Q ranks them by similarity.
// Empty Statuses means the server's default, accepted and proposed. Zero
// Limit means its default.
type DecisionQuery struct {
	Q        string
	Statuses []string
	Limit    int
}

// MaxDecisionList is the most decisions one list returns.
const MaxDecisionList = 50

// ReviewInput is a verdict and an optional comment.
type ReviewInput struct {
	Verdict string `json:"verdict"`
	Comment string `json:"comment,omitempty"`
}

// MaxReviewComment is the longest review comment, in bytes.
const MaxReviewComment = 1024

// TimeToAnswer is the time people took to answer, over the answers in the
// window. The seconds are absent when Count is 0.
type TimeToAnswer struct {
	Count         int      `json:"count"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

// QuestionCounts counts questions by status.
type QuestionCounts struct {
	Open     int `json:"open"`
	Answered int `json:"answered"`
	Expired  int `json:"expired"`
}

// DecisionCounts counts decisions by outcome. AutoAccepted counts low-risk
// decisions accepted when proposed.
type DecisionCounts struct {
	Pending      int `json:"pending"`
	Approved     int `json:"approved"`
	Rejected     int `json:"rejected"`
	AutoAccepted int `json:"auto_accepted"`
}

// ProjectStats is a project's value metrics over the window [Since, Until).
type ProjectStats struct {
	ProjectID           string         `json:"project_id"`
	Days                int            `json:"days"`
	Since               time.Time      `json:"since"`
	Until               time.Time      `json:"until"`
	DuplicatesPrevented int            `json:"duplicates_prevented"`
	ConflictsAvoided    int            `json:"conflicts_avoided"`
	AnswersReused       int            `json:"answers_reused"`
	TimeToAnswer        TimeToAnswer   `json:"time_to_answer"`
	Questions           QuestionCounts `json:"questions"`
	Decisions           DecisionCounts `json:"decisions"`
	Routing             RoutingCounts  `json:"routing"`
	// RetrosOpened counts the retro runs queued in the window (ADR-0023).
	RetrosOpened int `json:"retros_opened"`
	// Skills are the window's sessions by skill version (ADR-0023).
	Skills []SkillCounts `json:"skills"`
	// Factory is the runner metrics (ADR-0025). A coordinator older than
	// M9 G sends none.
	Factory *FactoryStats `json:"factory,omitempty"`
}

// Dist is a duration distribution in seconds. The percentiles are absent
// when Count is zero.
type Dist struct {
	Count      int      `json:"count"`
	P50Seconds *float64 `json:"p50_seconds,omitempty"`
	P90Seconds *float64 `json:"p90_seconds,omitempty"`
}

// FactoryStats is the runner metrics. A nil section has no data source yet:
// the GitHub App has reported no event of that kind for the project.
type FactoryStats struct {
	Runs struct {
		Total         int `json:"total"`
		Requests      int `json:"requests"`
		MaxPerRequest int `json:"max_per_request"`
		Outcomes      struct {
			Done       int `json:"done"`
			NeedsHuman int `json:"needs_human"`
			Failed     int `json:"failed"`
			Lost       int `json:"lost"`
			Running    int `json:"running"`
			Unknown    int `json:"unknown"`
		} `json:"outcomes"`
		ProviderKinds struct {
			User    int `json:"user"`
			Service int `json:"service"`
		} `json:"provider_kinds"`
	} `json:"runs"`
	PullRequests struct {
		Pending int `json:"pending"`
		Opened  int `json:"opened"`
		Dead    int `json:"dead"`
	} `json:"pull_requests"`
	LeadTime struct {
		RequestToPR    Dist  `json:"request_to_pr"`
		PRToMerge      *Dist `json:"pr_to_merge"`
		RequestToMerge *Dist `json:"request_to_merge"`
	} `json:"lead_time"`
	Merges *struct {
		Auto           int `json:"auto"`
		Human          int `json:"human"`
		Other          int `json:"other"`
		ClosedUnmerged int `json:"closed_unmerged"`
	} `json:"merges"`
	HumanReview *struct {
		MergedWithApproval    int  `json:"merged_with_approval"`
		MergedWithoutApproval int  `json:"merged_without_approval"`
		Reviews               int  `json:"reviews"`
		ReadyToApproval       Dist `json:"ready_to_approval"`
	} `json:"human_review"`
}

// SkillCounts are the window's sessions that ran one skill version, the
// questions they got answered by reuse, and the claims they were refused.
type SkillCounts struct {
	Version         string `json:"version"`
	Sessions        int    `json:"sessions"`
	RepeatQuestions int    `json:"repeat_questions"`
	RefusedClaims   int    `json:"refused_claims"`
}

// RoutingCounts are the model router's routes in the window. Cheap and
// Frontier applied a model, Skipped applied none.
type RoutingCounts struct {
	Cheap    int `json:"cheap"`
	Frontier int `json:"frontier"`
	Skipped  int `json:"skipped"`
}

// RouterModels are an agent's two models.
type RouterModels struct {
	Cheap    string `json:"cheap"`
	Frontier string `json:"frontier"`
}

// RouterConfig is a project's model router settings, as a lead sets them.
type RouterConfig struct {
	Enabled       bool                    `json:"enabled"`
	Models        map[string]RouterModels `json:"models"`
	FrontierTerms []string                `json:"frontier_terms"`
	CheapTerms    []string                `json:"cheap_terms"`
	LLM           bool                    `json:"llm"`
}

// RouterView is the router settings with the built-in terms and whether
// the coordinator has an LLM for the tiebreak.
type RouterView struct {
	RouterConfig
	Defaults struct {
		FrontierTerms []string `json:"frontier_terms"`
		CheapTerms    []string `json:"cheap_terms"`
	} `json:"defaults"`
	LLMAvailable bool       `json:"llm_available"`
	UpdatedAt    *time.Time `json:"updated_at"`
}
