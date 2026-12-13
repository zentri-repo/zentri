// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"zentri.dev/zentri/server/internal/auth"
)

// Route is one row of the route table.
type Route struct {
	Method  string
	Pattern string
	// OperationID names the operation in openapi.yaml.
	OperationID string
	// Action is what authorize() decides on. Empty means the route is
	// public and takes no token.
	Action auth.Action

	h   func(c *call) (int, any, error)
	raw func(s *Server) http.Handler
}

// routes is every HTTP route the coordinator serves.
var routes = []Route{
	{Method: "GET", Pattern: "/healthz", OperationID: "getHealth", raw: (*Server).healthz},
	{Method: "GET", Pattern: "/readyz", OperationID: "getReady", raw: (*Server).readyz},
	// /metrics is public on loopback. Beyond it, metrics() runs the token
	// checks itself (ADR-0008).
	{Method: "GET", Pattern: "/metrics", OperationID: "getMetrics", Action: auth.MetricsRead, raw: (*Server).metrics},

	{Method: "POST", Pattern: "/v1/auth/redeem", OperationID: "redeemInvite", h: redeemInvite},
	{Method: "POST", Pattern: "/v1/join", OperationID: "startJoin", h: startJoin},
	{Method: "POST", Pattern: "/v1/join/poll", OperationID: "pollJoin", h: pollJoin},
	// The browser pages. page() runs the cookie, origin and form checks.
	{Method: "GET", Pattern: "/connect", OperationID: "getConnect", Action: auth.JoinRead, raw: page(auth.JoinRead, getConnect)},
	{Method: "POST", Pattern: "/connect/sign-in", OperationID: "signInConnect", raw: page("", signInConnect)},
	{Method: "POST", Pattern: "/connect/decide", OperationID: "decideConnect", Action: auth.JoinDecide, raw: page(auth.JoinDecide, decideConnect)},
	{Method: "POST", Pattern: "/connect/sign-out", OperationID: "signOutConnect", Action: auth.BrowserSignOut, raw: page(auth.BrowserSignOut, signOutConnect)},

	{Method: "GET", Pattern: "/v1/me", OperationID: "getMe", Action: auth.MeRead, h: getMe},
	{Method: "GET", Pattern: "/v1/server", OperationID: "getServer", Action: auth.ServerRead, h: getServer},

	{Method: "POST", Pattern: "/v1/users", OperationID: "createUser", Action: auth.UsersCreate, h: createUser},
	{Method: "GET", Pattern: "/v1/users", OperationID: "listUsers", Action: auth.UsersList, h: listUsers},
	{Method: "POST", Pattern: "/v1/users/{user_id}/invites", OperationID: "createInvite", Action: auth.InvitesCreate, h: createInvite},
	{Method: "PUT", Pattern: "/v1/users/{user_id}/skill-level", OperationID: "setUserSkillLevel", Action: auth.UsersSkillSet, h: setUserSkillLevel},

	{Method: "GET", Pattern: "/v1/tokens", OperationID: "listTokens", Action: auth.TokensList, h: listTokens},
	{Method: "POST", Pattern: "/v1/tokens/{token_id}/revoke", OperationID: "revokeToken", Action: auth.TokensRevoke, h: revokeToken},
	{Method: "POST", Pattern: "/v1/integration-tokens", OperationID: "createIntegrationToken", Action: auth.IntegrationTokensCreate, h: createIntegrationToken},

	{Method: "POST", Pattern: "/v1/projects", OperationID: "createProject", Action: auth.ProjectsCreate, h: createProject},
	{Method: "GET", Pattern: "/v1/projects", OperationID: "listProjects", Action: auth.ProjectsList, h: listProjects},
	{Method: "GET", Pattern: "/v1/projects/{project_id}", OperationID: "getProject", Action: auth.ProjectsRead, h: getProject},
	{Method: "PATCH", Pattern: "/v1/projects/{project_id}", OperationID: "updateProject", Action: auth.ProjectsUpdate, h: updateProject},
	{Method: "POST", Pattern: "/v1/projects/{project_id}/sessions", OperationID: "createSession", Action: auth.SessionsCreate, h: createSession},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/sessions", OperationID: "listSessions", Action: auth.SessionsList, h: listSessions},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/claims", OperationID: "listProjectClaims", Action: auth.ProjectClaimsList, h: listProjectClaims},
	{Method: "POST", Pattern: "/v1/projects/{project_id}/merge-check", OperationID: "runMergeCheck", Action: auth.MergeCheckRun, h: runMergeCheck},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/automerge", OperationID: "getAutomerge", Action: auth.AutomergeRead, h: getAutomerge},
	{Method: "PATCH", Pattern: "/v1/projects/{project_id}/automerge", OperationID: "updateAutomerge", Action: auth.AutomergeUpdate, h: updateAutomerge},
	{Method: "POST", Pattern: "/v1/projects/{project_id}/automerge-check", OperationID: "runAutomergeCheck", Action: auth.AutomergeCheck, h: runAutomergeCheck},
	{Method: "POST", Pattern: "/v1/projects/{project_id}/budget-results", OperationID: "reportBudgetResults", Action: auth.BudgetsReport, h: reportBudgetResults},

	{Method: "GET", Pattern: "/v1/sessions/{session_id}", OperationID: "getSession", Action: auth.SessionsRead, h: getSession},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/status", OperationID: "setSessionStatus", Action: auth.SessionsTransition, h: setSessionStatus},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/heartbeat", OperationID: "heartbeatSession", Action: auth.SessionsHeartbeat, h: heartbeatSession},
	{Method: "POST", Pattern: "/v1/session/refresh", OperationID: "refreshSessionToken", Action: auth.SessionRefresh, h: refreshSessionToken},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/claims", OperationID: "requestClaims", Action: auth.ClaimsCreate, h: requestClaims},
	{Method: "GET", Pattern: "/v1/sessions/{session_id}/claims", OperationID: "listSessionClaims", Action: auth.ClaimsList, h: listSessionClaims},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/claims/release", OperationID: "releaseClaims", Action: auth.ClaimsRelease, h: releaseClaims},
	{Method: "GET", Pattern: "/v1/sessions/{session_id}/notices", OperationID: "listNotices", Action: auth.NoticesList, h: listNotices},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/notices/ack", OperationID: "ackNotices", Action: auth.NoticesAck, h: ackNotices},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/notes", OperationID: "postNote", Action: auth.NotesPost, h: postNote},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/plans", OperationID: "submitPlan", Action: auth.PlansSubmit, h: submitPlan},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/snapshots", OperationID: "createSnapshot", Action: auth.SnapshotsCreate, h: createSnapshot},
	{Method: "GET", Pattern: "/v1/sessions/{session_id}/diff", OperationID: "getSessionDiff", Action: auth.SessionDiffRead, h: getSessionDiff},
	{Method: "GET", Pattern: "/v1/sessions/{session_id}/report", OperationID: "getSessionReport", Action: auth.SessionReportRead, h: getSessionReport},
	{Method: "GET", Pattern: "/v1/sessions/{session_id}/context-usage", OperationID: "getSessionContextUsage", Action: auth.SessionContextRead, h: getSessionContextUsage},
	{Method: "GET", Pattern: "/v1/sessions/{session_id}/retro", OperationID: "getSessionRetro", Action: auth.SessionRetroRead, h: getSessionRetro},

	{Method: "POST", Pattern: "/v1/projects/{project_id}/triggers", OperationID: "createTrigger", Action: auth.TriggersCreate, h: createTrigger},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/triggers", OperationID: "listTriggers", Action: auth.TriggersList, h: listTriggers},
	{Method: "GET", Pattern: "/v1/triggers/{trigger_id}", OperationID: "getTrigger", Action: auth.TriggersRead, h: getTrigger},
	{Method: "PATCH", Pattern: "/v1/triggers/{trigger_id}", OperationID: "updateTrigger", Action: auth.TriggersUpdate, h: updateTrigger},
	{Method: "DELETE", Pattern: "/v1/triggers/{trigger_id}", OperationID: "deleteTrigger", Action: auth.TriggersDelete, h: deleteTrigger},
	// A webhook is public: the trigger's HMAC key authenticates it (ADR-0021).
	{Method: "POST", Pattern: "/v1/hooks/{trigger_id}", OperationID: "deliverWebhook", h: deliverWebhook},
	{Method: "POST", Pattern: "/v1/integrations/slack/trigger-messages", OperationID: "postSlackTriggerMessage", Action: auth.SlackTriggerMessage, h: postSlackTriggerMessage},

	// The factory runner (ADR-0019). A runner acts only on its own
	// {runner_id}, on its zt_r_ token.
	{Method: "POST", Pattern: "/v1/runners", OperationID: "createRunner", Action: auth.RunnersCreate, h: createRunner},
	{Method: "GET", Pattern: "/v1/runners", OperationID: "listRunners", Action: auth.RunnersList, h: listRunners},
	{Method: "DELETE", Pattern: "/v1/runners/{runner_id}", OperationID: "retireRunner", Action: auth.RunnersDelete, h: retireRunner},
	{Method: "PUT", Pattern: "/v1/runners/{runner_id}/providers", OperationID: "reportRunnerProviders", Action: auth.RunnerProvidersReport, h: reportRunnerProviders},
	{Method: "PUT", Pattern: "/v1/runners/{runner_id}/mappings/{agent}", OperationID: "setRunnerMapping", Action: auth.RunnerMappingSet, h: setRunnerMapping},
	{Method: "POST", Pattern: "/v1/runners/{runner_id}/lease", OperationID: "leaseRun", Action: auth.RunnerLease, h: leaseRun},
	{Method: "POST", Pattern: "/v1/runners/{runner_id}/runs/{session_id}/heartbeat", OperationID: "heartbeatRun", Action: auth.RunnerHeartbeat, h: heartbeatRun},
	{Method: "POST", Pattern: "/v1/runners/{runner_id}/runs/{session_id}/finish", OperationID: "finishRun", Action: auth.RunnerReport, h: finishRun},
	{Method: "POST", Pattern: "/v1/intents/{intent_id}/dispatch", OperationID: "dispatchIntent", Action: auth.IntentsDispatch, h: dispatchIntent},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/dispatch", OperationID: "getDispatchSettings", Action: auth.DispatchSettingsRead, h: getDispatchSettings},
	{Method: "PATCH", Pattern: "/v1/projects/{project_id}/dispatch", OperationID: "updateDispatchSettings", Action: auth.DispatchSettingsUpdate, h: updateDispatchSettings},

	{Method: "POST", Pattern: "/v1/projects/{project_id}/intents/check", OperationID: "checkIntent", Action: auth.IntentsCheck, h: checkIntent},
	{Method: "POST", Pattern: "/v1/projects/{project_id}/intents", OperationID: "registerIntent", Action: auth.IntentsCreate, h: registerIntent},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/intents", OperationID: "listIntents", Action: auth.IntentsList, h: listIntents},
	{Method: "GET", Pattern: "/v1/intents/{intent_id}", OperationID: "getIntent", Action: auth.IntentsRead, h: getIntent},
	{Method: "POST", Pattern: "/v1/intents/{intent_id}/status", OperationID: "setIntentStatus", Action: auth.IntentsTransition, h: setIntentStatus},
	{Method: "POST", Pattern: "/v1/intents/{intent_id}/start", OperationID: "startIntent", Action: auth.IntentsStart, h: startIntent},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/intent-thresholds", OperationID: "getIntentThresholds", Action: auth.IntentThresholdsRead, h: getIntentThresholds},
	{Method: "PUT", Pattern: "/v1/projects/{project_id}/intent-thresholds", OperationID: "setIntentThresholds", Action: auth.IntentThresholdsUpdate, h: setIntentThresholds},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/router", OperationID: "getProjectRouter", Action: auth.RouterRead, h: getProjectRouter},
	{Method: "PUT", Pattern: "/v1/projects/{project_id}/router", OperationID: "setProjectRouter", Action: auth.RouterUpdate, h: setProjectRouter},
	{Method: "GET", Pattern: "/v1/me/notices", OperationID: "listUserNotices", Action: auth.UserNoticesList, h: listUserNotices},
	{Method: "POST", Pattern: "/v1/me/notices/ack", OperationID: "ackUserNotices", Action: auth.UserNoticesAck, h: ackUserNotices},

	{Method: "POST", Pattern: "/v1/sessions/{session_id}/questions", OperationID: "askQuestion", Action: auth.QuestionsCreate, h: askQuestion},
	{Method: "GET", Pattern: "/v1/questions/{question_id}", OperationID: "getQuestion", Action: auth.QuestionsRead, h: getQuestion},
	{Method: "POST", Pattern: "/v1/questions/{question_id}/answer", OperationID: "answerQuestion", Action: auth.QuestionsAnswer, h: answerQuestion},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/questions", OperationID: "listQuestions", Action: auth.QuestionsList, h: listQuestions},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/decisions", OperationID: "proposeDecision", Action: auth.DecisionsPropose, h: proposeDecision},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/decisions", OperationID: "listDecisions", Action: auth.DecisionsList, h: listDecisions},
	{Method: "GET", Pattern: "/v1/decisions/{decision_id}", OperationID: "getDecision", Action: auth.DecisionsRead, h: getDecision},
	{Method: "POST", Pattern: "/v1/decisions/{decision_id}/review", OperationID: "reviewDecision", Action: auth.DecisionsReview, h: reviewDecision},
	{Method: "POST", Pattern: "/v1/sessions/{session_id}/prd", OperationID: "updatePRD", Action: auth.PRDUpdate, h: updatePRD},
	{Method: "GET", Pattern: "/v1/intents/{intent_id}/prd", OperationID: "getPRD", Action: auth.PRDRead, h: getPRD},

	// The curated knowledge base (ADR-0024).
	{Method: "GET", Pattern: "/v1/projects/{project_id}/context/search", OperationID: "searchContext", Action: auth.ContextSearch, h: searchContext},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/context", OperationID: "listContextDocuments", Action: auth.ContextList, h: listContextDocuments},
	{Method: "POST", Pattern: "/v1/projects/{project_id}/context", OperationID: "addContextDocument", Action: auth.ContextAdd, h: addContextDocument},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/context/{document_id}", OperationID: "getContextDocument", Action: auth.ContextRead, h: getContextDocument},
	{Method: "DELETE", Pattern: "/v1/projects/{project_id}/context/{document_id}", OperationID: "removeContextDocument", Action: auth.ContextRemove, h: removeContextDocument},
	{Method: "GET", Pattern: "/v1/projects/{project_id}/stats", OperationID: "getProjectStats", Action: auth.StatsRead, h: getProjectStats},

	// Slack links and the bot's delivery outbox (ADR-0010).
	{Method: "POST", Pattern: "/v1/me/slack-link-code", OperationID: "createMySlackLinkCode", Action: auth.SlackLinkCodeCreate, h: createMySlackLinkCode},
	{Method: "POST", Pattern: "/v1/users/{user_id}/slack-link-code", OperationID: "createSlackLinkCode", Action: auth.SlackLinkCodeCreateFor, h: createSlackLinkCode},
	{Method: "GET", Pattern: "/v1/me/slack-link", OperationID: "getMySlackLink", Action: auth.SlackLinkRead, h: getMySlackLink},
	{Method: "DELETE", Pattern: "/v1/me/slack-link", OperationID: "deleteMySlackLink", Action: auth.SlackUnlink, h: deleteMySlackLink},
	{Method: "DELETE", Pattern: "/v1/users/{user_id}/slack-link", OperationID: "deleteSlackLink", Action: auth.SlackUnlinkFor, h: deleteSlackLink},
	{Method: "POST", Pattern: "/v1/integrations/slack/links", OperationID: "createSlackLink", Action: auth.SlackLinkCreate, h: createSlackLink},
	{Method: "POST", Pattern: "/v1/integrations/slack/deliveries/lease", OperationID: "leaseSlackDeliveries", Action: auth.SlackDeliveriesLease, h: leaseSlackDeliveries},
	{Method: "POST", Pattern: "/v1/integrations/slack/deliveries/{delivery_id}/ack", OperationID: "ackSlackDelivery", Action: auth.SlackDeliveriesAck, h: ackSlackDelivery},
	{Method: "POST", Pattern: "/v1/integrations/github/pull-requests/lease", OperationID: "leaseRunPullRequests", Action: auth.RunPullRequestsLease, h: leaseRunPullRequests},
	{Method: "POST", Pattern: "/v1/integrations/github/pull-requests/{session_id}/ack", OperationID: "ackRunPullRequest", Action: auth.RunPullRequestsAck, h: ackRunPullRequest},
	{Method: "POST", Pattern: "/v1/integrations/github/pull-requests/events", OperationID: "recordRunPullRequestEvent", Action: auth.RunPullRequestsEvent, h: recordRunPullRequestEvent},

	{Method: "GET", Pattern: "/v1/admin/license", OperationID: "getLicense", Action: auth.LicenseRead, h: getLicense},
	{Method: "PUT", Pattern: "/v1/admin/license", OperationID: "installLicense", Action: auth.LicenseInstall, h: installLicense},

	// The MCP SDK reads the body and writes the answer, so the route is raw
	// and serveMCP runs the token checks itself.
	{Method: "POST", Pattern: "/mcp", OperationID: "mcpConnect", Action: auth.MCPConnect, raw: (*Server).serveMCP},
}

// Routes returns a copy of the route table, for tests and docs.
func Routes() []Route { return append([]Route(nil), routes...) }
