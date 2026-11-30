// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/pkg/version"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/sessions"
)

func (s *Server) healthz() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}

func (s *Server) readyz() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if s.d.DB == nil || s.d.DB.Ping(ctx) != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "reason": "database unreachable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
}

func (s *Server) metrics() http.Handler {
	h := s.d.Metrics.Handler()
	if s.d.MetricsPublic {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(r, auth.MetricsRead)
		if err != nil {
			s.writeError(w, requestInfo(r), err)
			return
		}
		if auth.Authorize(p, auth.MetricsRead, auth.Resource{OrgID: p.OrgID}) == auth.Deny {
			s.writeError(w, requestInfo(r), apperr.Forbidden())
			return
		}
		h.ServeHTTP(w, r)
	})
}

// pathID parses a UUID path parameter.
func (c *call) pathID(name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.r.PathValue(name))
	if err != nil {
		return uuid.Nil, apperr.Invalid(name + " must be a UUID")
	}
	return id, nil
}

type redeemRequest struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

func redeemInvite(c *call) (int, any, error) {
	var in redeemRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Auth.RedeemInvite(c.r.Context(), in.Code, in.Label)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

// me describes the caller.
type me struct {
	TokenID   uuid.UUID        `json:"token_id"`
	Kind      domain.TokenKind `json:"kind"`
	OrgID     uuid.UUID        `json:"org_id"`
	UserID    *uuid.UUID       `json:"user_id,omitempty"`
	Handle    string           `json:"handle,omitempty"`
	Role      domain.Role      `json:"role,omitempty"`
	SessionID *uuid.UUID       `json:"session_id,omitempty"`
	ProjectID *uuid.UUID       `json:"project_id,omitempty"`
	Scopes    []string         `json:"scopes"`
	// Via is "slack" for a linked Slack user acting through the bot.
	Via string `json:"via,omitempty"`
}

func optID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func getMe(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	p := c.p
	return http.StatusOK, me{TokenID: p.TokenID, Kind: p.Kind, OrgID: p.OrgID, UserID: optID(p.UserID),
		Handle: p.Handle, Role: p.Role, SessionID: optID(p.SessionID), ProjectID: optID(p.ProjectID), Scopes: p.Scopes,
		Via: p.Via.String()}, nil
}

// serverInfo is what the coordinator says about itself, for zt doctor.
type serverInfo struct {
	Version  string `json:"version"`
	Embedder string `json:"embedder"`
}

func getServer(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, serverInfo{Version: version.Version, Embedder: c.s.d.EmbedderModel}, nil
}

func createUser(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in auth.NewUser
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	u, err := c.s.d.Auth.CreateUser(c.r.Context(), c.p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, u, nil
}

func listUsers(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	us, err := c.s.d.Auth.ListUsers(c.r.Context(), c.p.OrgID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"users": us}, nil
}

func createInvite(c *call) (int, any, error) {
	id, err := c.pathID("user_id")
	if err != nil {
		return 0, nil, err
	}
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	inv, err := c.s.d.Auth.CreateInvite(c.r.Context(), c.p, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, inv, nil
}

// skillLevelUpdate is the body of PUT /v1/users/{user_id}/skill-level.
// skill_level must be present: null clears it, and an empty body is not
// read as a clear.
type skillLevelUpdate struct {
	SkillLevel json.RawMessage `json:"skill_level"`
}

func setUserSkillLevel(c *call) (int, any, error) {
	id, err := c.pathID("user_id")
	if err != nil {
		return 0, nil, err
	}
	// A user in another org reads as missing, the same as one that is.
	target, err := c.s.d.Auth.GetUser(c.r.Context(), c.p.OrgID, id)
	if err != nil {
		return 0, nil, err
	}
	if _, err := c.authorize(auth.Resource{OrgID: target.OrgID, OwnerUserID: target.ID}); err != nil {
		return 0, nil, err
	}
	var in skillLevelUpdate
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.SkillLevel == nil {
		return 0, nil, apperr.Invalid("skill_level is required; null clears it")
	}
	var level *domain.SkillLevel
	if err := json.Unmarshal(in.SkillLevel, &level); err != nil {
		return 0, nil, apperr.Invalid("skill_level must be a string or null")
	}
	u, err := c.s.d.Auth.SetSkillLevel(c.r.Context(), c.p, id, level)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, u, nil
}

func listTokens(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	ts, err := c.s.d.Auth.ListTokens(c.r.Context(), c.p)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"tokens": ts}, nil
}

func revokeToken(c *call) (int, any, error) {
	id, err := c.pathID("token_id")
	if err != nil {
		return 0, nil, err
	}
	res, err := c.s.d.Auth.TokenResource(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	if _, err := c.authorize(res); err != nil {
		return 0, nil, err
	}
	info, err := c.s.d.Auth.RevokeToken(c.r.Context(), c.p, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, info, nil
}

type integrationTokenRequest struct {
	Label string `json:"label"`
	Scope string `json:"scope"`
}

type issuedToken struct {
	Token     string         `json:"token"`
	TokenInfo auth.TokenInfo `json:"token_info"`
}

func createIntegrationToken(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in integrationTokenRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	sec, info, err := c.s.d.Auth.CreateIntegrationToken(c.r.Context(), c.p, in.Label, in.Scope)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, issuedToken{Token: sec.Value, TokenInfo: info}, nil
}

type projectRequest struct {
	Name                 string `json:"name"`
	CaseInsensitivePaths bool   `json:"case_insensitive_paths"`
	EditsFailOpen        bool   `json:"edits_fail_open"`
}

func createProject(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in projectRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	p, err := c.s.d.Projects.Create(c.r.Context(), c.p.Actor(), c.p.OrgID, in.Name,
		projects.Settings{CaseInsensitivePaths: in.CaseInsensitivePaths, EditsFailOpen: in.EditsFailOpen})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, p, nil
}

func listProjects(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	ps, err := c.s.d.Projects.List(c.r.Context(), c.p.OrgID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"projects": ps}, nil
}

// project loads the {project_id} project and authorizes the route on it.
func (c *call) project() (uuid.UUID, auth.Grant, error) {
	id, err := c.pathID("project_id")
	if err != nil {
		return uuid.Nil, auth.Deny, err
	}
	p, err := c.s.d.Projects.Get(c.r.Context(), id)
	if err != nil {
		return uuid.Nil, auth.Deny, err
	}
	g, err := c.authorize(auth.Resource{OrgID: p.OrgID, ProjectID: p.ID})
	return p.ID, g, err
}

func getProject(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	p, err := c.s.d.Projects.Get(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, p, nil
}

type projectUpdate struct {
	EditsFailOpen *bool `json:"edits_fail_open"`
}

func updateProject(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	var in projectUpdate
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.EditsFailOpen == nil {
		return 0, nil, apperr.Invalid("edits_fail_open is required")
	}
	p, err := c.s.d.Projects.SetEditsFailOpen(c.r.Context(), c.p.Actor(), id, *in.EditsFailOpen)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, p, nil
}

func createSession(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Sessions.Create(c.r.Context(), c.p.Actor(), c.p.OrgID, c.p.UserID, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func listSessions(c *call) (int, any, error) {
	id, g, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	ss, err := c.s.d.Sessions.List(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	if g == auth.Summary {
		out := make([]sessions.Summary, 0, len(ss))
		for _, s := range ss {
			out = append(out, s.Summary())
		}
		return http.StatusOK, map[string]any{"sessions": out}, nil
	}
	return http.StatusOK, map[string]any{"sessions": ss}, nil
}

func listProjectClaims(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	cs, err := c.s.d.Claims.ListProject(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"claims": cs}, nil
}

// session loads the {session_id} session and authorizes the route on it.
func (c *call) session() (sessions.Session, auth.Grant, error) {
	id, err := c.pathID("session_id")
	if err != nil {
		return sessions.Session{}, auth.Deny, err
	}
	s, err := c.s.d.Sessions.Get(c.r.Context(), id)
	if err != nil {
		return sessions.Session{}, auth.Deny, err
	}
	g, err := c.authorize(s.Resource())
	return s, g, err
}

func getSession(c *call) (int, any, error) {
	s, g, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	if g == auth.Summary {
		return http.StatusOK, s.Summary(), nil
	}
	return http.StatusOK, s, nil
}

type statusRequest struct {
	Status domain.SessionStatus `json:"status"`
}

func setSessionStatus(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in statusRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Sessions.Transition(c.r.Context(), c.p.Actor(), s.ID, in.Status)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// heartbeatRequest is optional. An empty body only keeps the session alive.
type heartbeatRequest struct {
	Activity *string `json:"activity"`
	Digest   bool    `json:"digest"`
}

type heartbeatResponse struct {
	Session        sessions.Session `json:"session"`
	ClaimsExtended int64            `json:"claims_extended"`
	Digest         string           `json:"digest,omitempty"`
}

func heartbeatSession(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in heartbeatRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, n, err := c.s.d.Sessions.Heartbeat(c.r.Context(), s.ID, in.Activity)
	if err != nil {
		return 0, nil, err
	}
	res := heartbeatResponse{Session: out, ClaimsExtended: n}
	if in.Digest {
		res.Digest = c.digest(s.ID)
	}
	return http.StatusOK, res, nil
}

func refreshSessionToken(c *call) (int, any, error) {
	res := auth.Resource{OrgID: c.p.OrgID, ProjectID: c.p.ProjectID, SessionID: c.p.SessionID}
	if _, err := c.authorize(res); err != nil {
		return 0, nil, err
	}
	info, err := c.s.d.Auth.RefreshSessionToken(c.r.Context(), c.p)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, info, nil
}

type claimsRequest struct {
	Paths         []string `json:"paths"`
	AlreadyEdited bool     `json:"already_edited"`
}

type claimsResponse struct {
	claims.Result
	Digest string `json:"digest,omitempty"`
}

func requestClaims(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in claimsRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	res, err := c.s.d.Claims.Request(c.r.Context(), c.p.Actor(), s.ID, in.Paths, claims.Options{AlreadyEdited: in.AlreadyEdited})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, claimsResponse{Result: res, Digest: c.digest(s.ID)}, nil
}

type noteResponse struct {
	DeliveredTo []uuid.UUID `json:"delivered_to"`
	Digest      string      `json:"digest,omitempty"`
}

func postNote(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in notices.NoteInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	to, err := c.s.d.Notices.Post(c.r.Context(), s.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, noteResponse{DeliveredTo: to, Digest: c.digest(s.ID)}, nil
}

// digest renders the notice digest for a response to a session's own token.
// Other callers get none, so a person reading the session never marks its
// notices delivered. A failure costs only the digest: the notices stay
// undelivered for the next response.
func (c *call) digest(sessionID uuid.UUID) string {
	if c.p.Kind != domain.TokenSession || c.p.SessionID != sessionID {
		return ""
	}
	d, err := c.s.d.Notices.Digest(c.r.Context(), sessionID)
	if err != nil {
		c.s.d.Log.Warn("notice digest failed", "session_id", sessionID, "error", err)
		return ""
	}
	return d
}

func listSessionClaims(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	cs, err := c.s.d.Claims.ListSession(c.r.Context(), s.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"claims": cs}, nil
}

type releaseRequest struct {
	Paths []string `json:"paths"`
	All   bool     `json:"all"`
}

func releaseClaims(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in releaseRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.All == (len(in.Paths) > 0) {
		return 0, nil, apperr.Invalid("give either paths or all: true")
	}
	released, err := c.s.d.Claims.Release(c.r.Context(), c.p.Actor(), s.ID, in.Paths, in.All)
	if err != nil {
		return 0, nil, err
	}
	if released == nil {
		released = []string{}
	}
	return http.StatusOK, map[string]any{"released": released}, nil
}

func listNotices(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	unacked := false
	switch v := c.r.URL.Query().Get("unacked"); v {
	case "", "false", "0":
	case "true", "1":
		unacked = true
	default:
		return 0, nil, apperr.Invalid("unacked must be true or false")
	}
	ns, err := c.s.d.Notices.List(c.r.Context(), s.ID, unacked)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"notices": ns}, nil
}

type ackRequest struct {
	IDs []uuid.UUID `json:"ids"`
}

func ackNotices(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in ackRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		return 0, nil, apperr.Invalid("ids must hold 1 to 500 notice IDs")
	}
	n, err := c.s.d.Notices.Ack(c.r.Context(), s.ID, in.IDs)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"acked": n}, nil
}
