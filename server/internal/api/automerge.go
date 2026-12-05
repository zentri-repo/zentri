// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"zentri.dev/zentri/server/internal/automerge"
	"zentri.dev/zentri/server/internal/mergecheck"
)

// Auto-merge eligibility and budgets (ADR-0022). The check only answers:
// GitHub's native auto-merge performs the merge.

func getAutomerge(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Automerge.Settings(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func updateAutomerge(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in automerge.SettingsUpdate
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Automerge.UpdateSettings(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func runAutomergeCheck(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in mergecheck.Request
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	v, err := c.s.d.Automerge.Check(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

func reportBudgetResults(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in automerge.ReportInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Automerge.Report(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusAccepted, out, nil
}
