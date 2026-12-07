// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/router"
)

// fullProject is project() for handlers that need the project's settings.
func (c *call) fullProject() (projects.Project, auth.Grant, error) {
	id, err := c.pathID("project_id")
	if err != nil {
		return projects.Project{}, auth.Deny, err
	}
	p, err := c.s.d.Projects.Get(c.r.Context(), id)
	if err != nil {
		return projects.Project{}, auth.Deny, err
	}
	g, err := c.authorize(auth.Resource{OrgID: p.OrgID, ProjectID: p.ID})
	return p, g, err
}

func checkIntent(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in intents.Input
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Intents.Check(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func registerIntent(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in intents.RegisterInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Intents.Register(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	if !out.Registered {
		// Nothing was stored. The body carries the match to answer.
		return http.StatusConflict, out, nil
	}
	return http.StatusCreated, out, nil
}

func listIntents(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	q := c.r.URL.Query()
	var f intents.Filter
	if v := q.Get("status"); v != "" {
		if f.Statuses, err = intents.ParseStatuses(strings.Split(v, ",")); err != nil {
			return 0, nil, err
		}
	}
	switch v := q.Get("mine"); v {
	case "", "false", "0":
	case "true", "1":
		if c.p.UserID == uuid.Nil {
			return 0, nil, apperr.Invalid("mine needs a user token")
		}
		f.UserID = &c.p.UserID
	default:
		return 0, nil, apperr.Invalid("mine must be true or false")
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > intents.MaxList {
			return 0, nil, apperr.Invalid("limit must be between 1 and " + strconv.Itoa(intents.MaxList))
		}
		f.Limit = n
	}
	list, err := c.s.d.Intents.List(c.r.Context(), id, f)
	if err != nil {
		return 0, nil, err
	}
	// A list never carries raw prompts; read one intent for that.
	return http.StatusOK, map[string]any{"intents": list}, nil
}

// intent loads the {intent_id} intent and authorizes the route on it.
func (c *call) intent() (intents.Intent, auth.Grant, error) {
	id, err := c.pathID("intent_id")
	if err != nil {
		return intents.Intent{}, auth.Deny, err
	}
	i, err := c.s.d.Intents.Get(c.r.Context(), id)
	if err != nil {
		return intents.Intent{}, auth.Deny, err
	}
	g, err := c.authorize(i.Resource())
	return i, g, err
}

func getIntent(c *call) (int, any, error) {
	i, g, err := c.intent()
	if err != nil {
		return 0, nil, err
	}
	if g == auth.Full {
		i = c.s.d.Intents.Reveal(i)
	}
	return http.StatusOK, i, nil
}

type intentStatusRequest struct {
	Status domain.IntentStatus `json:"status"`
}

func setIntentStatus(c *call) (int, any, error) {
	i, _, err := c.intent()
	if err != nil {
		return 0, nil, err
	}
	var in intentStatusRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Intents.SetStatus(c.r.Context(), c.p, i.ID, in.Status)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

type startIntentRequest struct {
	Route         *router.Request `json:"route"`
	SkillsVersion *string         `json:"skills_version"`
}

// startIntent starts a queued intent: it becomes active and gets a new
// session, as an active registration would.
func startIntent(c *call) (int, any, error) {
	i, _, err := c.intent()
	if err != nil {
		return 0, nil, err
	}
	var in startIntentRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Intents.Start(c.r.Context(), c.p, i, in.Route, in.SkillsVersion)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func getIntentThresholds(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Intents.Thresholds(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func setIntentThresholds(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	var in intents.Override
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Intents.SetThresholds(c.r.Context(), c.p, id, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func listUserNotices(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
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
	ns, err := c.s.d.Notices.ListUser(c.r.Context(), c.p.UserID, unacked)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"notices": ns}, nil
}

func ackUserNotices(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in ackRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		return 0, nil, apperr.Invalid("ids must hold 1 to 500 notice IDs")
	}
	n, err := c.s.d.Notices.AckUser(c.r.Context(), c.p.UserID, in.IDs)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"acked": n}, nil
}
