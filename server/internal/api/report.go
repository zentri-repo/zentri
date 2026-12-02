// SPDX-License-Identifier: Apache-2.0

package api

import "net/http"

// getSessionReport returns the session's pull request report (ADR-0020).
func getSessionReport(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Report.Session(c.r.Context(), s)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
