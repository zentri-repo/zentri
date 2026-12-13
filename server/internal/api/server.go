// SPDX-License-Identifier: Apache-2.0

// Package api serves the coordinator's HTTP surface. Every route is a row
// in the table in routes.go, and openapi.yaml documents the same table. A
// test fails when the two drift.
package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/automerge"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/license"
	"zentri.dev/zentri/server/internal/mcp"
	"zentri.dev/zentri/server/internal/mergecheck"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/ratelimit"
	"zentri.dev/zentri/server/internal/report"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/slack"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/telemetry"
	"zentri.dev/zentri/server/internal/triggers"
)

// MaxBodyBytes bounds every request body (threat T16).
const MaxBodyBytes = 1 << 20

// Pinger is the readiness dependency. *pgxpool.Pool satisfies it.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Authenticator turns a bearer token into a principal. *auth.Service
// satisfies it.
type Authenticator interface {
	Authenticate(ctx context.Context, bearer string) (auth.Principal, error)
}

// Deps are the services the API calls.
type Deps struct {
	DB       Pinger
	Authn    Authenticator
	Auth     *auth.Service
	Projects *projects.Service
	Sessions *sessions.Service
	Claims   *claims.Service
	Notices  *notices.Service
	Intents  *intents.Service
	Plans    *plans.Service
	// MergeCheck decides pull requests (ADR-0008).
	MergeCheck *mergecheck.Service
	// Automerge decides auto-merge eligibility (ADR-0022).
	Automerge *automerge.Service
	// Questions, Decisions, PRD, and Stats serve ADR-0009.
	Questions *questions.Service
	Decisions *decisions.Service
	PRD       *prd.Service
	// Context serves the curated knowledge base (ADR-0024).
	Context *kb.Service
	Stats   *stats.Service
	// Report builds pull request reports (ADR-0020).
	Report *report.Service
	// Triggers serves ADR-0021.
	Triggers *triggers.Service
	// Runners serves the factory runner (ADR-0019).
	Runners *runners.Service
	// Router serves ADR-0011.
	Router  *router.Service
	Metrics *telemetry.Metrics
	// EmbedderModel names the intent embedder, for GET /v1/server.
	EmbedderModel string
	// MetricsPublic serves /metrics without a token. Set it only when the
	// coordinator listens on loopback (see LoopbackAddr).
	MetricsPublic bool
	Tracing       *telemetry.Tracing
	Log           *slog.Logger
	Clock         clock.Clock
	// Slack holds identity links and the delivery outbox (ADR-0010).
	Slack *slack.Service
	// License holds the installed license (ADR-0013). Only the two admin
	// license routes read it.
	License *license.Service
}

// Server is the HTTP handler.
type Server struct {
	d       Deps
	handler http.Handler
	mcp     *mcp.Handler
	// mcpOrigin refuses cross-site browser requests to /mcp (ADR-0007).
	mcpOrigin *http.CrossOriginProtection

	sessionLimit, userLimit, anonLimit *ratelimit.Keyed
	// slackUserLimit limits each Slack user the bot acts for (ADR-0010).
	slackUserLimit *ratelimit.Keyed
	// joinLimit, joinCodeLimit and joinCodeIPLimit hold back zt join
	// requests and guesses at their codes (ADR-0028).
	joinLimit, joinCodeLimit, joinCodeIPLimit *ratelimit.Keyed
}

// New builds the handler from the route table.
func New(d Deps) *Server { return newServer(d, routes) }

func newServer(d Deps, table []Route) *Server {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Clock == nil {
		d.Clock = clock.Real{}
	}
	if d.Authn == nil && d.Auth != nil {
		d.Authn = d.Auth
	}
	s := &Server{
		d:               d,
		sessionLimit:    ratelimit.New(ratelimit.SessionToken, d.Clock),
		userLimit:       ratelimit.New(ratelimit.UserToken, d.Clock),
		anonLimit:       ratelimit.New(ratelimit.Anonymous, d.Clock),
		slackUserLimit:  ratelimit.New(ratelimit.SlackUser, d.Clock),
		joinLimit:       ratelimit.New(ratelimit.JoinStart, d.Clock),
		joinCodeLimit:   ratelimit.New(ratelimit.JoinCodeSession, d.Clock),
		joinCodeIPLimit: ratelimit.New(ratelimit.JoinCodeIP, d.Clock),
		mcp: mcp.NewHandler(mcp.Deps{Sessions: d.Sessions, Claims: d.Claims, Notices: d.Notices, Intents: d.Intents,
			Plans: d.Plans, Questions: d.Questions, Decisions: d.Decisions, PRD: d.PRD, Context: d.Context, Log: d.Log, MaxBodyBytes: MaxBodyBytes}),
		mcpOrigin: http.NewCrossOriginProtection(),
	}
	mux := http.NewServeMux()
	for _, rt := range table {
		mux.Handle(rt.Method+" "+rt.Pattern, s.route(rt))
	}
	s.handler = d.Tracing.Wrap(s.observe(mux))
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// reqInfo carries what the matched route learned back to the outer
// middleware, which logs and counts the request.
type reqInfo struct {
	route string
	err   error
	// via and tokenID name a delegated caller: the channel and the
	// integration token it came through.
	via     string
	tokenID uuid.UUID
}

type infoKey struct{}

// requestInfo is the request's reqInfo, or a throwaway one outside observe.
func requestInfo(r *http.Request) *reqInfo {
	if info, _ := r.Context().Value(infoKey{}).(*reqInfo); info != nil {
		return info
	}
	return &reqInfo{}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// observe logs and counts every request by route pattern, never by raw
// path, so metric labels stay bounded.
func (s *Server) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		info := &reqInfo{route: "unmatched"}
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), infoKey{}, info)))
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		d := time.Since(start)
		s.d.Metrics.ObserveHTTP(info.route, r.Method, sw.status, d)
		attrs := []any{"method", r.Method, "route", info.route, "status", sw.status, "duration_ms", d.Milliseconds()}
		if info.via != "" {
			attrs = append(attrs, "via", info.via, "token_id", info.tokenID)
		}
		switch {
		case info.err != nil:
			s.d.Log.Error("request failed", append(attrs, "error", info.err)...)
		case info.route != "/healthz" && info.route != "/readyz" && info.route != "/metrics":
			s.d.Log.Info("request", attrs...)
		}
	})
}

// call is one request to a route handler.
type call struct {
	s          *Server
	w          http.ResponseWriter
	r          *http.Request
	route      Route
	p          auth.Principal
	authorized bool
}

// authorize asks the single authorization table whether the caller may do
// this route's action on res. A resource in another org reads as not found,
// so callers cannot probe IDs across orgs.
func (c *call) authorize(res auth.Resource) (auth.Grant, error) {
	c.authorized = true
	g := auth.Authorize(c.p, c.route.Action, res)
	if g != auth.Deny {
		return g, nil
	}
	if res.OrgID != c.p.OrgID {
		return g, apperr.NotFound("resource")
	}
	return g, apperr.Forbidden()
}

// orgResource is the resource for actions on the caller's org as a whole.
func (c *call) orgResource() auth.Resource { return auth.Resource{OrgID: c.p.OrgID} }

func (s *Server) route(rt Route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := requestInfo(r)
		info.route = rt.Pattern
		trace.SpanFromContext(r.Context()).SetName(rt.Method + " " + rt.Pattern)

		if rt.raw != nil {
			rt.raw(s).ServeHTTP(w, r)
			return
		}
		if r.ContentLength > MaxBodyBytes {
			s.writeError(w, info, apperr.TooLarge())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)

		c := &call{s: s, w: w, r: r, route: rt}
		if rt.Action != "" {
			p, err := s.authenticate(r, rt.Action)
			if err != nil {
				s.writeError(w, info, err)
				return
			}
			c.p = p
		} else if err := s.limitAnonymous(w, r); err != nil {
			s.writeError(w, info, err)
			return
		}

		status, body, err := s.safeHandle(c)
		if err == nil && rt.Action != "" && !c.authorized {
			// Fail closed: a handler that never asked authorize() must not
			// answer, even with success.
			err = fmt.Errorf("api: %s %s returned without calling authorize", rt.Method, rt.Pattern)
		}
		if err != nil {
			s.writeError(w, info, err)
			return
		}
		writeJSON(w, status, body)
	})
}

func (s *Server) safeHandle(c *call) (status int, body any, err error) {
	defer func() {
		if v := recover(); v != nil {
			status, body, err = 0, nil, fmt.Errorf("api: panic: %v", v)
		}
	}()
	return c.route.h(c)
}

// authenticate reads the bearer token, rate limits by token, and returns
// the principal for action a. Failed attempts count against the client IP's
// anonymous bucket, so guessing tokens is throttled.
func (s *Server) authenticate(r *http.Request, a auth.Action) (auth.Principal, error) {
	bearer, ok := bearerToken(r)
	if !ok {
		if err := s.limitIP(r); err != nil {
			return auth.Principal{}, err
		}
		return auth.Principal{}, apperr.Unauthenticated()
	}
	p, err := s.d.Authn.Authenticate(r.Context(), bearer)
	if err != nil {
		if _, isApp := apperr.As(err); !isApp {
			return auth.Principal{}, err
		}
		if lerr := s.limitIP(r); lerr != nil {
			return auth.Principal{}, lerr
		}
		return auth.Principal{}, err
	}
	lim, name := s.userLimit, "user_token"
	if p.Kind == domain.TokenSession {
		lim, name = s.sessionLimit, "session_token"
	}
	if ok, wait := lim.Allow(hex.EncodeToString(p.TokenHash)); !ok {
		s.d.Metrics.RateLimited(name)
		return auth.Principal{}, retryAfter(wait)
	}
	return s.delegate(r, p, a)
}

var (
	errSlackUserNotLinked = &apperr.Error{Status: http.StatusForbidden, Code: "slack_user_not_linked",
		Message: "this Slack user is not linked to a Zentri user; run /zentri link"}
	errSlackUserHeader = apperr.Invalid(slack.HeaderUser + " must be one <team_id>:<user_id>")
)

// delegate applies the Zentri-Slack-User header (ADR-0010 section 3). Only
// the Slack bot's integration token may send it, and any other token that
// does is refused with 401. The header turns the bot into the linked user,
// marked as delegated, so authorize() holds it to the allowlist. An unlinked
// Slack user is refused with 403. The one exception is slack.link.create,
// where the bot redeems a link code for the named Slack user and stays
// itself. Each Slack user named in the header has its own rate limit, inside
// the bot token's, and slack.link.create spends it too.
func (s *Server) delegate(r *http.Request, p auth.Principal, a auth.Action) (auth.Principal, error) {
	if len(r.Header.Values(slack.HeaderUser)) == 0 {
		return p, nil
	}
	if p.Kind != domain.TokenIntegration || !p.HasScope(auth.ScopeSlackActAsVerifiedUser) {
		return auth.Principal{}, apperr.Unauthenticated()
	}
	who, err := slackUser(r)
	if err != nil {
		return auth.Principal{}, err
	}
	if ok, wait := s.slackUserLimit.Allow(who.TeamID + ":" + who.UserID); !ok {
		s.d.Metrics.RateLimited("slack_user")
		return auth.Principal{}, retryAfter(wait)
	}
	if a == auth.SlackLinkCreate {
		return p, nil
	}
	if s.d.Slack == nil {
		return auth.Principal{}, errors.New("api: a delegated call with no Slack service")
	}
	u, linked, err := s.d.Slack.Resolve(r.Context(), p.OrgID, who)
	if err != nil {
		return auth.Principal{}, err
	}
	if !linked {
		return auth.Principal{}, errSlackUserNotLinked
	}
	d := auth.Delegate(p, u.ID, u.Handle, u.Role)
	info := requestInfo(r)
	info.via, info.tokenID = d.Via.String(), p.TokenID
	return d, nil
}

// slackUser reads the one Zentri-Slack-User header.
func slackUser(r *http.Request) (slack.Identity, error) {
	vals := r.Header.Values(slack.HeaderUser)
	if len(vals) != 1 {
		return slack.Identity{}, errSlackUserHeader
	}
	who, ok := slack.ParseIdentity(vals[0])
	if !ok {
		return slack.Identity{}, errSlackUserHeader
	}
	return who, nil
}

func (s *Server) limitAnonymous(_ http.ResponseWriter, r *http.Request) error {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		return s.limitIP(r)
	}
	return nil // Probes and metrics are not limited.
}

func (s *Server) limitIP(r *http.Request) error {
	if ok, wait := s.anonLimit.Allow(clientIP(r)); !ok {
		s.d.Metrics.RateLimited("anonymous")
		return retryAfter(wait)
	}
	return nil
}

// rateLimited is a 429 that carries Retry-After.
type rateLimited struct {
	err  *apperr.Error
	wait time.Duration
}

func (e rateLimited) Error() string { return e.err.Error() }
func (e rateLimited) Unwrap() error { return e.err }

func retryAfter(wait time.Duration) error {
	return rateLimited{err: apperr.TooMany("rate_limited", "too many requests"), wait: wait}
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || tok == "" {
		return "", false
	}
	return strings.TrimSpace(tok), true
}

// clientIP is the TCP peer. Forwarded headers are not trusted, because v0.1
// expects no proxy in front of the coordinator.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeError answers with the error's status and code. Errors that are not
// apperr values are internal: the client sees a generic 500 and the log
// gets the detail.
func (s *Server) writeError(w http.ResponseWriter, info *reqInfo, err error) {
	var rl rateLimited
	if errors.As(err, &rl) {
		secs := int(rl.wait/time.Second) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		err = apperr.TooLarge()
	}
	ae, ok := apperr.As(err)
	if !ok {
		info.err = err
		ae = &apperr.Error{Status: http.StatusInternalServerError, Code: "internal", Message: "internal error"}
	}
	if ae.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="zentri"`)
	}
	writeJSON(w, ae.Status, errorBody{Error: errorDetail{Code: ae.Code, Message: ae.Message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decode reads one JSON object and rejects unknown fields and trailing
// data. An empty body decodes as the zero value.
func (c *call) decode(v any) error {
	dec := json.NewDecoder(c.r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return apperr.Invalid("request body: " + err.Error())
	}
	if dec.More() {
		return apperr.Invalid("request body: one JSON object expected")
	}
	return nil
}

// LoopbackAddr reports whether a listen address binds loopback only:
// localhost, 127.0.0.0/8 or ::1. An empty host binds every interface, and
// an address that does not parse counts as beyond loopback.
func LoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
