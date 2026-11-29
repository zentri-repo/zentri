// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"zentri.dev/zentri/server/internal/mergecheck"
)

// runMergeCheck decides a pull request against the project's claims,
// sessions, and intents (ADR-0008). It writes nothing.
func runMergeCheck(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in mergecheck.Request
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	v, err := c.s.d.MergeCheck.Run(c.r.Context(), p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}
