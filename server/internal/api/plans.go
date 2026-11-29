// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strconv"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/plans"
)

type planResponse struct {
	plans.SubmitResult
	Digest string `json:"digest,omitempty"`
}

func submitPlan(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in plans.PlanInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Plans.Submit(c.r.Context(), s.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, planResponse{SubmitResult: out, Digest: c.digest(s.ID)}, nil
}

type snapshotResponse struct {
	plans.SnapshotResult
	Digest string `json:"digest,omitempty"`
}

func createSnapshot(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in plans.SnapshotInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Plans.CreateSnapshot(c.r.Context(), s.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, snapshotResponse{SnapshotResult: out, Digest: c.digest(s.ID)}, nil
}

func getSessionDiff(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	q := plans.DiffQuery{Path: c.r.URL.Query().Get("path")}
	if v := c.r.URL.Query().Get("offset"); v != "" {
		if q.Offset, err = strconv.Atoi(v); err != nil {
			return 0, nil, apperr.Unprocessable("offset must be a byte offset")
		}
	}
	out, err := c.s.d.Plans.Diff(c.r.Context(), s.ID, q)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
