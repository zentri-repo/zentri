// SPDX-License-Identifier: Apache-2.0

package api

import (
	"fmt"
	"net/http"
	"strings"

	"zentri.dev/zentri/server/internal/retro"
	"zentri.dev/zentri/server/internal/runners"
)

// getSessionRetro serves the digest a retro of the session reads
// (ADR-0023, E2). Only the session's owner and the leads read it.
func getSessionRetro(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	d, err := c.s.d.Runners.RetroDigest(c.r.Context(), s.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

// retroTitle is every retro pull request's title.
const retroTitle = "Retro: proposed skill changes"

// retroPR is what the App puts on GitHub for a retro run. The body carries
// IDs and counts only, never session text, and the pull request is always
// a draft, so a person reviews every skill change.
func retroPR(l runners.PullRequest, c retro.Counts) runPR {
	var b strings.Builder
	b.WriteString("A Zentri retro proposes these skill changes. Review each one before merging.\n\n")
	fmt.Fprintf(&b, "- Reviewed session: `%s`\n- Retro session: `%s`\n- Intent: `%s`\n", *l.RetroOfSessionID, l.SessionID, l.IntentID)
	fmt.Fprintf(&b, "- Signals: %d questions (%d repeated), %d claim conflicts, %d unclaimed edits, %d failed checks\n",
		c.Questions, c.RepeatQuestions, c.ClaimConflicts, c.UnclaimedEdits, c.FailedChecks)
	b.WriteString("\nRead the digest with `zt retro session <reviewed session>`.\n")
	return runPR{PullRequest: l, Title: retroTitle, Body: b.String(), Draft: true}
}
