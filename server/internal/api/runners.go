// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strconv"
	"time"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/runners"
)

// The factory runner (ADR-0019). An admin registers a runner; the runner,
// on its own zt_r_ token, leases dispatched intents and reports on its runs.

func createRunner(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in runners.RegisterInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.Register(c.r.Context(), c.p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func listRunners(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	list, err := c.s.d.Runners.List(c.r.Context(), c.p.OrgID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"runners": list}, nil
}

// runner loads the {runner_id} runner and authorizes the route on it.
func (c *call) runner() (runners.Runner, error) {
	id, err := c.pathID("runner_id")
	if err != nil {
		return runners.Runner{}, err
	}
	r, err := c.s.d.Runners.Get(c.r.Context(), id)
	if err != nil {
		return runners.Runner{}, err
	}
	_, err = c.authorize(r.Resource())
	return r, err
}

func retireRunner(c *call) (int, any, error) {
	r, err := c.runner()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.Retire(c.r.Context(), c.p, r)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

type providersRequest struct {
	Providers []string `json:"providers"`
}

func reportRunnerProviders(c *call) (int, any, error) {
	r, err := c.runner()
	if err != nil {
		return 0, nil, err
	}
	var in providersRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.ReportProviders(c.r.Context(), c.p, r, in.Providers)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

type mappingRequest struct {
	// Provider is a name the runner reported; null clears the mapping.
	Provider *string `json:"provider"`
}

func setRunnerMapping(c *call) (int, any, error) {
	r, err := c.runner()
	if err != nil {
		return 0, nil, err
	}
	var in mappingRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.SetMapping(c.r.Context(), c.p, r, domain.AgentKind(c.r.PathValue("agent")), in.Provider)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// leaseRun long-polls for work. 200 with a lease, 204 when none came.
func leaseRun(c *call) (int, any, error) {
	r, err := c.runner()
	if err != nil {
		return 0, nil, err
	}
	wait := 0
	if v := c.r.URL.Query().Get("wait_seconds"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > int(runners.MaxLeaseWait/time.Second) {
			return 0, nil, apperr.Invalid("wait_seconds must be 0 to 25")
		}
		wait = n
	}
	l, err := c.s.d.Runners.Lease(c.r.Context(), r, time.Duration(wait)*time.Second)
	if err != nil {
		return 0, nil, err
	}
	if l == nil {
		return http.StatusNoContent, nil, nil
	}
	return http.StatusOK, l, nil
}

type runHeartbeatRequest struct {
	Activity *string `json:"activity"`
}

func heartbeatRun(c *call) (int, any, error) {
	r, err := c.runner()
	if err != nil {
		return 0, nil, err
	}
	sid, err := c.pathID("session_id")
	if err != nil {
		return 0, nil, err
	}
	var in runHeartbeatRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.Heartbeat(c.r.Context(), r, sid, in.Activity)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func finishRun(c *call) (int, any, error) {
	r, err := c.runner()
	if err != nil {
		return 0, nil, err
	}
	sid, err := c.pathID("session_id")
	if err != nil {
		return 0, nil, err
	}
	var in runners.FinishInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.Finish(c.r.Context(), r, sid, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

type dispatchRequest struct {
	// Agent defaults to claude.
	Agent domain.AgentKind `json:"agent"`
}

// dispatchIntent approves a queued intent for a runner.
func dispatchIntent(c *call) (int, any, error) {
	i, _, err := c.intent()
	if err != nil {
		return 0, nil, err
	}
	var in dispatchRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.Dispatch(c.r.Context(), c.p, i, in.Agent)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func getDispatchSettings(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.Settings(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func updateDispatchSettings(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in runners.SettingsUpdate
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.UpdateSettings(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
