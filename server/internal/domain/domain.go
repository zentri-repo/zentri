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
	// NoticeClaimReleased tells a session that a path it was refused, or
	// edited while another session held it, is free again.
	NoticeClaimReleased NoticeKind = "claim_released"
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
	// NoticeQuestionAsked tells a user a session asked them a question, or
	// reminds them once that it is still open.
	NoticeQuestionAsked NoticeKind = "question_asked"
	// NoticeQuestionEscalated tells a lead (or an admin) that a question went
	// unanswered past its escalation deadline.
	NoticeQuestionEscalated NoticeKind = "question_escalated"
	// NoticeQuestionAnswered tells the asking session its question has an
	// answer.
	NoticeQuestionAnswered NoticeKind = "question_answered"
	// NoticeQuestionExpired tells the asking session nobody answered in time.
	NoticeQuestionExpired NoticeKind = "question_expired"
	// NoticeDecisionPending tells a lead (or an admin) a high-risk decision
	// waits for review, or reminds them once.
	NoticeDecisionPending NoticeKind = "decision_pending"
	// NoticeDecisionDecided tells the proposing session and its owner that a
	// reviewer approved or rejected a decision.
	NoticeDecisionDecided NoticeKind = "decision_decided"
	// NoticeDispatchExpired tells an intent's owner that no runner leased
	// the dispatched intent in time, so it is queued again (ADR-0019).
	NoticeDispatchExpired NoticeKind = "dispatch_expired"
	// NoticeRunLost tells an intent's owner that its runner went silent or
	// ran out of time, so the intent is queued again.
	NoticeRunLost NoticeKind = "run_lost"
	// NoticeRunFinished tells an intent's owner that a runner finished the
	// run and pushed its branch.
	NoticeRunFinished NoticeKind = "run_finished"
	// NoticeRunPROpened tells an intent's owner that the GitHub App opened
	// the pull request of a runner's run (ADR-0019, D3).
	NoticeRunPROpened NoticeKind = "run_pr_opened"
	// NoticeIntentQueued tells a lead that a linked Slack user's request is
	// queued in a project a runner serves, so they may dispatch it
	// (ADR-0019).
	NoticeIntentQueued NoticeKind = "intent_queued"
)

// NoticeKinds mirrors notices_kind_check.
var NoticeKinds = []NoticeKind{
	NoticeClaimConflict, NoticeIntentEscalated, NoticeIntentWatcher, NoticeUnclaimedEdit, NoticeNote,
	NoticeOverlapSymbol, NoticeOverlapPlan, NoticeSymbolNearDuplicate, NoticeIntentUnblocked,
	NoticeQuestionAsked, NoticeQuestionEscalated, NoticeQuestionAnswered, NoticeQuestionExpired,
	NoticeDecisionPending, NoticeDecisionDecided, NoticeClaimReleased, NoticeDispatchExpired, NoticeRunLost, NoticeRunFinished,
	NoticeRunPROpened, NoticeIntentQueued,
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
	// TokenRunner is a factory runner's token (ADR-0019).
	TokenRunner TokenKind = "runner"
	// TokenBrowser is a browser session. It travels only in a cookie, and
	// only the pages accept it (ADR-0028).
	TokenBrowser TokenKind = "browser"
)

// TokenKinds mirrors tokens_kind_check.
var TokenKinds = []TokenKind{TokenUser, TokenSession, TokenAdmin, TokenIntegration, TokenRunner, TokenBrowser}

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
	ActorRunner      ActorKind = "runner"
)

// ActorKinds mirrors audit_log_actor_kind_check.
var ActorKinds = []ActorKind{ActorUser, ActorSession, ActorAdmin, ActorIntegration, ActorSystem, ActorRunner}

// DispatchState is where a queued intent stands with the runners
// (ADR-0019). Each step is a guarded UPDATE.
type DispatchState string

// Dispatch states.
const (
	DispatchNone     DispatchState = "none"
	DispatchApproved DispatchState = "approved"
	DispatchLeased   DispatchState = "leased"
	DispatchStarted  DispatchState = "started"
)

// DispatchStates mirrors intents_dispatch_check.
var DispatchStates = []DispatchState{DispatchNone, DispatchApproved, DispatchLeased, DispatchStarted}

// RunPRStatus is where a runner's pull request stands (ADR-0019, D3).
// pending moves to opened by the GitHub App's ack, or to dead by a failed
// ack or its last attempt.
type RunPRStatus string

// Run pull request states.
const (
	RunPRPending RunPRStatus = "pending"
	RunPROpened  RunPRStatus = "opened"
	RunPRDead    RunPRStatus = "dead"
)

// RunPRStatuses mirrors run_pull_requests_status_check.
var RunPRStatuses = []RunPRStatus{RunPRPending, RunPROpened, RunPRDead}

// RunOutcome is how a runner's run ended.
type RunOutcome string

// Run outcomes. done ends the intent done, failed ends it abandoned, and
// needs_human puts it back in the queue for a person.
const (
	RunDone       RunOutcome = "done"
	RunFailed     RunOutcome = "failed"
	RunNeedsHuman RunOutcome = "needs_human"
)

// RunPROutcomes mirrors run_pull_requests_outcome_check: the outcomes
// whose pushed branch gets a pull request.
var RunPROutcomes = []RunOutcome{RunDone, RunNeedsHuman}

// RunOutcomes mirrors sessions_run_outcome_check.
var RunOutcomes = []RunOutcome{RunDone, RunFailed, RunNeedsHuman}

// MergeKind is who merged a run pull request (ADR-0025): auto when GitHub
// auto-merge was on at the merge, human when a person merged by hand, and
// other for a bot or an unknown account.
type MergeKind string

// Merge kinds.
const (
	MergeAuto  MergeKind = "auto"
	MergeHuman MergeKind = "human"
	MergeOther MergeKind = "other"
)

// MergeKinds mirrors run_pull_requests_merge_kind_check.
var MergeKinds = []MergeKind{MergeAuto, MergeHuman, MergeOther}

// ReviewState is a human review's state on a run pull request, as GitHub
// reports it (ADR-0025).
type ReviewState string

// Review states.
const (
	ReviewApproved         ReviewState = "approved"
	ReviewChangesRequested ReviewState = "changes_requested"
	ReviewCommented        ReviewState = "commented"
	ReviewDismissed        ReviewState = "dismissed"
)

// ReviewStates mirrors run_pr_reviews_state_check.
var ReviewStates = []ReviewState{ReviewApproved, ReviewChangesRequested, ReviewCommented, ReviewDismissed}

// RetroStatus is the state of a retro_queue row (ADR-0023, E2): pending
// until the sweep registers its retro intent, then queued, or skipped when
// registration refused it.
type RetroStatus string

// Retro queue states.
const (
	RetroPending RetroStatus = "pending"
	RetroQueued  RetroStatus = "queued"
	RetroSkipped RetroStatus = "skipped"
)

// RetroStatuses mirrors retro_queue_status_check.
var RetroStatuses = []RetroStatus{RetroPending, RetroQueued, RetroSkipped}

// ProviderKind is whose provider a runner session uses: the intent owner's
// own, or the project's service provider.
type ProviderKind string

// Provider kinds.
const (
	ProviderUser    ProviderKind = "user"
	ProviderService ProviderKind = "service"
)

// ProviderKinds mirrors intents_dispatch_provider_kind_check and
// sessions_provider_kind_check.
var ProviderKinds = []ProviderKind{ProviderUser, ProviderService}

// SkillLevel is how a person reads a question. ADR-0009 §2.
type SkillLevel string

// The reading levels, mirrored by users_skill_level_check and
// questions_phrased_for_check.
const (
	SkillPlain     SkillLevel = "plain"
	SkillTechnical SkillLevel = "technical"
)

// SkillLevels mirrors users_skill_level_check.
var SkillLevels = []SkillLevel{SkillPlain, SkillTechnical}

// Valid reports whether l is a known level.
func (l SkillLevel) Valid() bool { return slices.Contains(SkillLevels, l) }

// SkillFor returns the reading level of a user: the override an admin or
// the user set, otherwise plain below engineer and technical from engineer
// up.
func SkillFor(r Role, override SkillLevel) SkillLevel {
	if override.Valid() {
		return override
	}
	if r.AtLeast(RoleEngineer) {
		return SkillTechnical
	}
	return SkillPlain
}

// QuestionKind says who should answer a question.
type QuestionKind string

// The question kinds.
const (
	// QuestionProduct is a gap in what to build. The person who asked for
	// the work answers it.
	QuestionProduct QuestionKind = "product"
	// QuestionTechnical is a gap in how to build it. The session owner
	// answers it.
	QuestionTechnical QuestionKind = "technical"
)

// QuestionKinds mirrors questions_kind_check.
var QuestionKinds = []QuestionKind{QuestionProduct, QuestionTechnical}

// Valid reports whether k is a known kind.
func (k QuestionKind) Valid() bool { return slices.Contains(QuestionKinds, k) }

// Floor is the lowest role that may answer a question of kind k.
func (k QuestionKind) Floor() Role {
	if k == QuestionTechnical {
		return RoleEngineer
	}
	return RoleRequester
}

// QuestionStatus is where a question is in its life.
type QuestionStatus string

// The question states. open moves to answered or expired, never back.
const (
	QuestionOpen     QuestionStatus = "open"
	QuestionAnswered QuestionStatus = "answered"
	QuestionExpired  QuestionStatus = "expired"
)

// QuestionStatuses mirrors questions_status_check.
var QuestionStatuses = []QuestionStatus{QuestionOpen, QuestionAnswered, QuestionExpired}

// Valid reports whether s is a known state.
func (s QuestionStatus) Valid() bool { return slices.Contains(QuestionStatuses, s) }

// PhrasedBy names what wrote the text a recipient reads first.
type PhrasedBy string

// The phrasers.
const (
	PhrasedByTemplate PhrasedBy = "template"
	PhrasedByLLM      PhrasedBy = "llm"
)

// PhrasedBys mirrors questions_phrased_by_check.
var PhrasedBys = []PhrasedBy{PhrasedByTemplate, PhrasedByLLM}

// AnswerSource says where an answer came from.
type AnswerSource string

// The answer sources.
const (
	// AnswerHuman is a person's answer.
	AnswerHuman AnswerSource = "human"
	// AnswerReuse copies a person's earlier answer to a similar question.
	AnswerReuse AnswerSource = "reuse"
)

// AnswerSources mirrors answers_source_check.
var AnswerSources = []AnswerSource{AnswerHuman, AnswerReuse}

// Risk is how much review a decision needs.
type Risk string

// The risk levels.
const (
	RiskLow  Risk = "low"
	RiskHigh Risk = "high"
)

// Risks mirrors decisions_risk_check and decisions_risk_stated_check.
var Risks = []Risk{RiskLow, RiskHigh}

// Valid reports whether r is a known level.
func (r Risk) Valid() bool { return slices.Contains(Risks, r) }

// DecisionStatus is where a decision is in its life.
type DecisionStatus string

// The decision states. proposed moves to accepted or rejected by review, and
// accepted moves to superseded when a later accepted decision replaces it.
const (
	DecisionProposed   DecisionStatus = "proposed"
	DecisionAccepted   DecisionStatus = "accepted"
	DecisionRejected   DecisionStatus = "rejected"
	DecisionSuperseded DecisionStatus = "superseded"
)

// DecisionStatuses mirrors decisions_status_check.
var DecisionStatuses = []DecisionStatus{DecisionProposed, DecisionAccepted, DecisionRejected, DecisionSuperseded}

// Valid reports whether s is a known state.
func (s DecisionStatus) Valid() bool { return slices.Contains(DecisionStatuses, s) }

// Verdict is a reviewer's call on a decision.
type Verdict string

// The verdicts.
const (
	VerdictApproved Verdict = "approved"
	VerdictRejected Verdict = "rejected"
)

// Verdicts mirrors decision_reviews_verdict_check.
var Verdicts = []Verdict{VerdictApproved, VerdictRejected}

// Valid reports whether v is a known verdict.
func (v Verdict) Valid() bool { return slices.Contains(Verdicts, v) }

// AgentKind is the coding agent a session runs, named by its program.
type AgentKind string

// The agents the model router knows.
const (
	AgentClaude   AgentKind = "claude"
	AgentCodex    AgentKind = "codex"
	AgentOpenCode AgentKind = "opencode"
)

// AgentKinds mirrors session_routes_agent_check.
var AgentKinds = []AgentKind{AgentClaude, AgentCodex, AgentOpenCode}

// Valid reports whether k is a known agent.
func (k AgentKind) Valid() bool { return slices.Contains(AgentKinds, k) }

// AgentAuth is how a session's agent signs in to its model provider, as
// the user declares it. Zentri never reads the credential itself.
type AgentAuth string

// The ways an agent signs in. Only an API key session may be routed
// (ADR-0011, spec 1.3).
const (
	AuthAPIKey       AgentAuth = "api_key"
	AuthSubscription AgentAuth = "subscription"
)

// AgentAuths mirrors session_routes_auth_check.
var AgentAuths = []AgentAuth{AuthAPIKey, AuthSubscription}

// Valid reports whether a is a known way to sign in.
func (a AgentAuth) Valid() bool { return slices.Contains(AgentAuths, a) }

// RouteTier is the class of model the router picks for a task.
type RouteTier string

// The tiers.
const (
	TierCheap    RouteTier = "cheap"
	TierFrontier RouteTier = "frontier"
)

// RouteTiers mirrors session_routes_tier_check.
var RouteTiers = []RouteTier{TierCheap, TierFrontier}

// RouteRule names the router rule that picked the tier (ADR-0011, section 3).
type RouteRule string

// The rules, in the order the router tries them.
const (
	RuleFrontierTerm RouteRule = "frontier_term"
	RuleLongPrompt   RouteRule = "long_prompt"
	RuleCheapTerm    RouteRule = "cheap_term"
	RuleShortPrompt  RouteRule = "short_prompt"
	RuleDefault      RouteRule = "default"
)

// RouteRules mirrors session_routes_rule_check.
var RouteRules = []RouteRule{RuleFrontierTerm, RuleLongPrompt, RuleCheapTerm, RuleShortPrompt, RuleDefault}

// RouteClassifier names what settled the tier: the rules alone, or the LLM
// tiebreak after the default rule.
type RouteClassifier string

// The classifiers.
const (
	ClassifierRules RouteClassifier = "rules"
	ClassifierLLM   RouteClassifier = "llm"
)

// RouteClassifiers mirrors session_routes_classifier_check.
var RouteClassifiers = []RouteClassifier{ClassifierRules, ClassifierLLM}

// RouteSkip says why a route picked no model for the agent.
type RouteSkip string

// The reasons. SkipDisabled is only returned: a project with the router off
// records no route.
const (
	SkipDisabled     RouteSkip = "disabled"
	SkipSubscription RouteSkip = "subscription"
	SkipNoModel      RouteSkip = "no_model"
	SkipNoPrompt     RouteSkip = "no_prompt"
)

// RouteSkips mirrors session_routes_skipped_check: the reasons a recorded
// route can carry.
var RouteSkips = []RouteSkip{SkipSubscription, SkipNoModel, SkipNoPrompt}

// DeliveryStatus is where a Slack delivery is in its life (ADR-0010).
type DeliveryStatus string

// The delivery states. pending moves to delivered by an ack, or to dead by a
// failed ack or its last attempt.
const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliveryDelivered DeliveryStatus = "delivered"
	DeliveryDead      DeliveryStatus = "dead"
)

// DeliveryStatuses mirrors slack_deliveries_status_check.
var DeliveryStatuses = []DeliveryStatus{DeliveryPending, DeliveryDelivered, DeliveryDead}

// DeliveryErrorType names why a Slack delivery attempt failed. The bot sends
// one of these, never Slack's own words.
type DeliveryErrorType string

// The delivery error types.
const (
	DeliverySlackRateLimited DeliveryErrorType = "slack_rate_limited"
	DeliverySlackUnavailable DeliveryErrorType = "slack_unavailable"
	DeliverySlackRejected    DeliveryErrorType = "slack_rejected"
	DeliveryTimeout          DeliveryErrorType = "timeout"
)

// DeliveryErrorTypes mirrors slack_deliveries_last_error_type_check.
var DeliveryErrorTypes = []DeliveryErrorType{DeliverySlackRateLimited, DeliverySlackUnavailable, DeliverySlackRejected,
	DeliveryTimeout}

// Valid reports whether e is a known error type.
func (e DeliveryErrorType) Valid() bool { return slices.Contains(DeliveryErrorTypes, e) }

// TriggerKind is what fires a trigger (ADR-0021).
type TriggerKind string

// The trigger kinds.
const (
	TriggerSchedule TriggerKind = "schedule"
	TriggerWebhook  TriggerKind = "webhook"
	TriggerSlack    TriggerKind = "slack"
)

// TriggerKinds mirrors triggers_kind_check.
var TriggerKinds = []TriggerKind{TriggerSchedule, TriggerWebhook, TriggerSlack}

// Valid reports whether k is a known trigger kind.
func (k TriggerKind) Valid() bool { return slices.Contains(TriggerKinds, k) }

// TriggerOutcome is what one firing of a trigger did.
type TriggerOutcome string

// The trigger outcomes. pending is a delivery being handled now, and failed
// one whose registration errored, which the same delivery may retry.
const (
	TriggerPending    TriggerOutcome = "pending"
	TriggerRegistered TriggerOutcome = "registered"
	TriggerJoined     TriggerOutcome = "joined"
	TriggerSkipped    TriggerOutcome = "skipped"
	TriggerFailed     TriggerOutcome = "failed"
)

// TriggerOutcomes mirrors trigger_events_outcome_check.
var TriggerOutcomes = []TriggerOutcome{TriggerPending, TriggerRegistered, TriggerJoined, TriggerSkipped, TriggerFailed}
