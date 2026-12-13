// SPDX-License-Identifier: Apache-2.0

// Package client is the CLI's HTTP client for the coordinator API
// (server/internal/api/openapi.yaml). It never follows redirects, because a
// redirect could carry the bearer token to another host, and no error it
// returns contains the token.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Timeout bounds every request.
const Timeout = 30 * time.Second

// maxBody bounds a response body. The largest answer, a 500-intent list,
// stays well under it.
const maxBody = 8 << 20

// ErrInsecureServer means a plain http:// URL names a host that is not this
// machine, so the token would cross the network in clear text.
var ErrInsecureServer = errors.New("plain http is allowed only for a loopback host (127.0.0.0/8, ::1, localhost); use https")

// Error is a non-2xx answer from the coordinator.
type Error struct {
	Status  int
	Code    string // from the error envelope; "redirect" for a 3xx
	Message string
	// RetryAfter is the wait a 429 or 503 asked for, zero when it named none.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("coordinator answered %d %s", e.Status, e.Code)
	}
	return fmt.Sprintf("coordinator answered %d %s: %s", e.Status, e.Code, e.Message)
}

// HasStatus reports whether err is an *Error with one of the given statuses.
func HasStatus(err error, statuses ...int) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	for _, s := range statuses {
		if e.Status == s {
			return true
		}
	}
	return false
}

// HasCode reports whether err is an *Error with the given error code.
func HasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// CheckServer validates a coordinator URL and returns it without a trailing
// slash. It refuses plain http unless the host is loopback or
// sandboxHostAlias.
func CheckServer(raw string) (string, error) {
	// Until the URL is known to hold no userinfo, errors must not echo it:
	// someone may have pasted a token into it.
	const shape = "server URL must look like https://host[:port][/path], with no user, query or fragment"
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil {
		return "", errors.New(shape)
	}
	if u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s; got %q", shape, raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopback(u.Hostname()) && !strings.EqualFold(u.Hostname(), sandboxHostAlias) {
			return "", fmt.Errorf("server URL %q: %w", raw, ErrInsecureServer)
		}
	default:
		return "", fmt.Errorf("server URL %q must start with https://", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// sandboxHostAlias is how an OpenShell sandbox names the gateway host. Its
// traffic stays on that host like loopback traffic (ADR-0008 3.7). It is
// launcher.SandboxHostAlias, which this package does not import.
const sandboxHostAlias = "host.openshell.internal"

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Client calls one coordinator with one token.
type Client struct {
	base  string
	token string
	hc    *http.Client
}

// New returns a client for server. An empty token sends no Authorization
// header, for invite redemption.
func New(server, token string) (*Client, error) {
	base, err := CheckServer(server)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{
		Timeout: Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Client{base: base, token: token, hc: hc}, nil
}

// errorEnvelope is the shared error shape.
type errorEnvelope struct {
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// rawBody is a request body sent as it is, not marshaled, such as a license
// file whose bytes must reach the coordinator unchanged.
type rawBody []byte

// send makes one request and returns the status, headers, and body. Only
// transport failures are errors here.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, in any) (int, http.Header, []byte, error) {
	var body io.Reader
	switch in := in.(type) {
	case nil:
	case rawBody:
		body = bytes.NewReader(in)
	default:
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
		}
		body = bytes.NewReader(b)
	}
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// *url.Error names the URL, which holds no secret.
		return 0, nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s: read body: %w", method, path, err)
	}
	return resp.StatusCode, resp.Header, b, nil
}

// apiError turns a non-2xx answer into an *Error. Messages come from the
// server and reach a terminal, so control characters are dropped.
func apiError(status int, header http.Header, body []byte) error {
	e := &Error{Status: status, RetryAfter: retryAfter(header)}
	if status/100 == 3 {
		e.Code = "redirect"
		e.Message = "the coordinator redirected; zt does not follow redirects, so check the server URL"
		return e
	}
	var env errorEnvelope
	if json.Unmarshal(body, &env) == nil && env.Error != nil {
		e.Code, e.Message = Clean(env.Error.Code), Clean(env.Error.Message)
	} else {
		e.Code = strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
	}
	return e
}

// retryAfter reads a Retry-After header given in seconds. The coordinator
// never sends the HTTP-date form.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	status, header, body, err := c.send(ctx, method, path, query, in)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return apiError(status, header, body)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s %s: decode answer: %w", method, path, err)
	}
	return nil
}

// Clean makes server-supplied text safe to print: control characters, which
// could drive the terminal, become spaces.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// Redeem exchanges an invite code for a user token.
func (c *Client) Redeem(ctx context.Context, code, label string) (Redeemed, error) {
	var out Redeemed
	in := map[string]string{"code": code}
	if label != "" {
		in["label"] = label
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/redeem", nil, in, &out)
	if err == nil && out.Token == "" {
		err = errors.New("POST /v1/auth/redeem: the answer holds no token")
	}
	return out, err
}

// Healthz asks the liveness probe. See probe.
func (c *Client) Healthz(ctx context.Context) (int, ProbeStatus, error) {
	return c.probe(ctx, "/healthz")
}

// Readyz asks the readiness probe. See probe.
func (c *Client) Readyz(ctx context.Context) (int, ProbeStatus, error) {
	return c.probe(ctx, "/readyz")
}

// probe asks a public probe without the token. It returns the HTTP status
// and the body of any answer, a 503 included, since a 503 from /readyz says
// why. Only a transport failure is an error. A body that is not a
// ProbeStatus leaves the fields empty.
func (c *Client) probe(ctx context.Context, path string) (int, ProbeStatus, error) {
	anon := *c
	anon.token = ""
	code, _, body, err := anon.send(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return 0, ProbeStatus{}, err
	}
	var s ProbeStatus
	if json.Unmarshal(body, &s) != nil {
		s = ProbeStatus{}
	}
	s.Status, s.Reason = Clean(s.Status), Clean(s.Reason)
	return code, s, nil
}

// Me describes the caller's token.
func (c *Client) Me(ctx context.Context) (Me, error) {
	var out Me
	return out, c.do(ctx, http.MethodGet, "/v1/me", nil, nil, &out)
}

// Users lists the org's users. It needs a lead or admin token.
func (c *Client) Users(ctx context.Context) ([]User, error) {
	var out struct {
		Users []User `json:"users"`
	}
	return out.Users, c.do(ctx, http.MethodGet, "/v1/users", nil, nil, &out)
}

// CreateUser adds a user to the org. It needs an admin token.
func (c *Client) CreateUser(ctx context.Context, handle, role string) (User, error) {
	var out User
	return out, c.do(ctx, http.MethodPost, "/v1/users", nil, map[string]string{"handle": handle, "role": role}, &out)
}

// CreateInvite issues a one-time invite for a user. It needs an admin token.
func (c *Client) CreateInvite(ctx context.Context, userID string) (Invite, error) {
	var out Invite
	err := c.do(ctx, http.MethodPost, "/v1/users/"+url.PathEscape(userID)+"/invites", nil, nil, &out)
	if err == nil && out.Code == "" {
		err = errors.New("the answer holds no invite code")
	}
	return out, err
}

// CreateIntegrationToken issues a token for a service and returns it. The
// coordinator shows it only in this answer. It needs an admin token.
func (c *Client) CreateIntegrationToken(ctx context.Context, label, scope string) (string, error) {
	var out struct {
		Token string `json:"token"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/integration-tokens", nil, map[string]string{"label": label, "scope": scope}, &out)
	if err == nil && out.Token == "" {
		err = errors.New("the answer holds no token")
	}
	return out.Token, err
}

// RevokeToken ends a token for good. Its owner or an admin may.
func (c *Client) RevokeToken(ctx context.Context, tokenID string) error {
	return c.do(ctx, http.MethodPost, "/v1/tokens/"+url.PathEscape(tokenID)+"/revoke", nil, nil, nil)
}

// SetSkillLevel sets a user's skill level and returns the user. A nil level
// clears it, so the user's role decides again. Only an admin, or the user
// for themself, may set it; anyone else gets a 403.
func (c *Client) SetSkillLevel(ctx context.Context, userID string, level *string) (User, error) {
	in := struct {
		SkillLevel *string `json:"skill_level"`
	}{level}
	var out User
	return out, c.do(ctx, http.MethodPut, "/v1/users/"+url.PathEscape(userID)+"/skill-level", nil, in, &out)
}

// Server reports the coordinator's version and embedder. It needs a user
// or admin token.
func (c *Client) Server(ctx context.Context) (ServerInfo, error) {
	var out ServerInfo
	return out, c.do(ctx, http.MethodGet, "/v1/server", nil, nil, &out)
}

// Projects lists the org's projects.
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	var out struct {
		Projects []Project `json:"projects"`
	}
	return out.Projects, c.do(ctx, http.MethodGet, "/v1/projects", nil, nil, &out)
}

// CreateProject adds a project to the org. It needs a lead or admin token.
func (c *Client) CreateProject(ctx context.Context, in ProjectInput) (Project, error) {
	var out Project
	return out, c.do(ctx, http.MethodPost, "/v1/projects", nil, in, &out)
}

// RegisterIntent registers a task. A 409 that carries a match is not an
// error: the result then has Registered false, a Reason, and the Check to
// answer.
func (c *Client) RegisterIntent(ctx context.Context, projectID string, in RegisterInput) (IntentRegistered, error) {
	path := "/v1/projects/" + url.PathEscape(projectID) + "/intents"
	status, header, body, err := c.send(ctx, http.MethodPost, path, nil, in)
	if err != nil {
		return IntentRegistered{}, err
	}
	var env errorEnvelope
	switch {
	case status == http.StatusConflict && (json.Unmarshal(body, &env) != nil || env.Error == nil):
	case status/100 != 2:
		return IntentRegistered{}, apiError(status, header, body)
	}
	var out IntentRegistered
	if err := json.Unmarshal(body, &out); err != nil {
		return IntentRegistered{}, fmt.Errorf("POST %s: decode answer: %w", path, err)
	}
	if out.Registered && out.Intent == nil {
		return IntentRegistered{}, fmt.Errorf("POST %s: a registered answer holds no intent", path)
	}
	return out, nil
}

// Intents lists a project's intents, newest first. Empty statuses means
// every status.
func (c *Client) Intents(ctx context.Context, projectID string, statuses []string, mine bool) ([]Intent, error) {
	q := url.Values{}
	if len(statuses) > 0 {
		q.Set("status", strings.Join(statuses, ","))
	}
	if mine {
		q.Set("mine", strconv.FormatBool(mine))
	}
	var out struct {
		Intents []Intent `json:"intents"`
	}
	return out.Intents, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/intents", q, nil, &out)
}

// Intent reads one intent.
func (c *Client) Intent(ctx context.Context, id string) (Intent, error) {
	var out Intent
	return out, c.do(ctx, http.MethodGet, "/v1/intents/"+url.PathEscape(id), nil, nil, &out)
}

// Session reads one session.
func (c *Client) Session(ctx context.Context, id string) (Session, error) {
	var out Session
	return out, c.do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(id), nil, nil, &out)
}

// SessionReport is the part of a session's report that zt reads: its risk
// and the pull request body the coordinator wrote from what it holds.
type SessionReport struct {
	Risk     string `json:"risk"`
	Markdown string `json:"markdown"`
}

// SessionReport reads the report of one session.
func (c *Client) SessionReport(ctx context.Context, id string) (SessionReport, error) {
	var out SessionReport
	return out, c.do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(id)+"/report", nil, nil, &out)
}

// RetroDigest is the digest a retro of a session reads (ADR-0023, E2).
// The CLI prints it as the server sends it.
type RetroDigest = map[string]any

// SessionRetro reads the retro digest of one session. Only the session's
// owner and the leads may.
func (c *Client) SessionRetro(ctx context.Context, id string) (RetroDigest, error) {
	var out RetroDigest
	return out, c.do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(id)+"/retro", nil, nil, &out)
}

// SetSessionStatus moves a session through its state machine.
func (c *Client) SetSessionStatus(ctx context.Context, id, status string) (Session, error) {
	var out Session
	in := map[string]string{"status": status}
	return out, c.do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/status", nil, in, &out)
}

// Heartbeat reports that the session's agent is alive. It sends no body, so
// it never takes the session's notice digest.
func (c *Client) Heartbeat(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/heartbeat", nil, nil, nil)
}

// HeartbeatDigest reports that the agent is alive and takes the session's
// notice digest, empty when nothing is new.
func (c *Client) HeartbeatDigest(ctx context.Context, id string) (string, error) {
	var out struct {
		Digest string `json:"digest"`
	}
	in := map[string]bool{"digest": true}
	err := c.do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/heartbeat", nil, in, &out)
	return out.Digest, err
}

// Claim asks to write paths for a session, with the session's own token.
// Each path is granted or denied on its own.
func (c *Client) Claim(ctx context.Context, sessionID string, in ClaimInput) (ClaimResult, error) {
	var out ClaimResult
	return out, c.do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(sessionID)+"/claims", nil, in, &out)
}

// CreateSnapshot posts the session's change against its base commit, with
// the session's own token.
func (c *Client) CreateSnapshot(ctx context.Context, sessionID string, in SnapshotInput) (SnapshotResult, error) {
	var out SnapshotResult
	return out, c.do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(sessionID)+"/snapshots", nil, in, &out)
}

// StartIntent starts the caller's queued intent and creates its session. A
// non-nil route asks the model router for a model. A 409 with code
// CodeIntentNotQueued means the intent is not queued.
func (c *Client) StartIntent(ctx context.Context, id string, route *RouteRequest, skillsVersion string) (IntentStarted, error) {
	path := "/v1/intents/" + url.PathEscape(id) + "/start"
	var in any
	if route != nil || skillsVersion != "" {
		in = struct {
			Route         *RouteRequest `json:"route,omitempty"`
			SkillsVersion string        `json:"skills_version,omitempty"`
		}{route, skillsVersion}
	}
	var out IntentStarted
	if err := c.do(ctx, http.MethodPost, path, nil, in, &out); err != nil {
		return IntentStarted{}, err
	}
	if out.Intent == nil {
		return IntentStarted{}, fmt.Errorf("POST %s: the answer holds no intent", path)
	}
	return out, nil
}

// RefreshSession extends the calling session token.
func (c *Client) RefreshSession(ctx context.Context) (TokenInfo, error) {
	var out TokenInfo
	return out, c.do(ctx, http.MethodPost, "/v1/session/refresh", nil, nil, &out)
}

// UserNotices lists the caller's own notices, oldest first.
func (c *Client) UserNotices(ctx context.Context, unacked bool) ([]UserNotice, error) {
	q := url.Values{}
	if unacked {
		q.Set("unacked", "true")
	}
	var out struct {
		Notices []UserNotice `json:"notices"`
	}
	return out.Notices, c.do(ctx, http.MethodGet, "/v1/me/notices", q, nil, &out)
}

// SessionNotices lists a session's unacknowledged notices, oldest first.
// Listing does not mark them delivered, so the agent still sees them.
func (c *Client) SessionNotices(ctx context.Context, sessionID string) ([]Notice, error) {
	var out struct {
		Notices []Notice `json:"notices"`
	}
	path := "/v1/sessions/" + url.PathEscape(sessionID) + "/notices"
	return out.Notices, c.do(ctx, http.MethodGet, path, url.Values{"unacked": {"true"}}, nil, &out)
}

// Questions lists a project's questions, newest first.
func (c *Client) Questions(ctx context.Context, projectID string, f QuestionQuery) ([]Question, error) {
	q := url.Values{}
	if len(f.Statuses) > 0 {
		q.Set("status", strings.Join(f.Statuses, ","))
	}
	if f.Answerable {
		q.Set("answerable", "true")
	}
	if f.Mine {
		q.Set("mine", "true")
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	var out struct {
		Questions []Question `json:"questions"`
	}
	return out.Questions, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/questions", q, nil, &out)
}

// Question reads one question.
func (c *Client) Question(ctx context.Context, id string) (Question, error) {
	var out Question
	return out, c.do(ctx, http.MethodGet, "/v1/questions/"+url.PathEscape(id), nil, nil, &out)
}

// AnswerQuestion answers an open question and returns it answered. A 409
// with code CodeQuestionClosed means it is no longer open.
func (c *Client) AnswerQuestion(ctx context.Context, id string, in AnswerInput) (Question, error) {
	var out Question
	return out, c.do(ctx, http.MethodPost, "/v1/questions/"+url.PathEscape(id)+"/answer", nil, in, &out)
}

// Decisions lists a project's decisions: newest first, or by similarity to
// a non-empty Q.
func (c *Client) Decisions(ctx context.Context, projectID string, f DecisionQuery) ([]Decision, error) {
	q := url.Values{}
	if f.Q != "" {
		q.Set("q", f.Q)
	}
	if len(f.Statuses) > 0 {
		q.Set("status", strings.Join(f.Statuses, ","))
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	var out struct {
		Decisions []Decision `json:"decisions"`
	}
	return out.Decisions, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/decisions", q, nil, &out)
}

// Decision reads one decision.
func (c *Client) Decision(ctx context.Context, id string) (Decision, error) {
	var out Decision
	return out, c.do(ctx, http.MethodGet, "/v1/decisions/"+url.PathEscape(id), nil, nil, &out)
}

// ReviewDecision approves or rejects a proposed decision and returns it
// decided. A 409 with code CodeDecisionNotProposed means it is no longer
// proposed. A 403 means the caller may not review it.
func (c *Client) ReviewDecision(ctx context.Context, id string, in ReviewInput) (Decision, error) {
	var out Decision
	return out, c.do(ctx, http.MethodPost, "/v1/decisions/"+url.PathEscape(id)+"/review", nil, in, &out)
}

// ProjectStats reads a project's value metrics over the last days days. Zero
// days means the server's default.
func (c *Client) ProjectStats(ctx context.Context, projectID string, days int) (ProjectStats, error) {
	q := url.Values{}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	var out ProjectStats
	return out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/stats", q, nil, &out)
}

// Router reads a project's model router settings.
func (c *Client) Router(ctx context.Context, projectID string) (RouterView, error) {
	var out RouterView
	return out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/router", nil, nil, &out)
}

// SetRouter replaces a project's model router settings. It needs a lead.
func (c *Client) SetRouter(ctx context.Context, projectID string, in RouterConfig) (RouterView, error) {
	var out RouterView
	return out, c.do(ctx, http.MethodPut, "/v1/projects/"+url.PathEscape(projectID)+"/router", nil, in, &out)
}
