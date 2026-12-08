// SPDX-License-Identifier: Apache-2.0

package domain_test

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/migrations"
)

func strs[T ~string](vs []T) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return out
}

// checkIn matches `CONSTRAINT <name> CHECK (<column> IN ('a', 'b'))`.
var checkIn = regexp.MustCompile(`CONSTRAINT (\w+_check) CHECK \(\w+ IN \(([^)]*)\)\)`)

func TestEnumsMatchMigrations(t *testing.T) {
	want := map[string][]string{
		"users_role_check":                 strs(domain.Roles),
		"sessions_status_check":            strs(domain.SessionStatuses),
		"file_claims_mode_check":           strs(domain.ClaimModes),
		"file_claims_release_reason_check": strs(domain.ReleaseReasons),
		"notices_kind_check":               strs(domain.NoticeKinds),
		"intents_status_check":             strs(domain.IntentStatuses),
		"intents_class_check":              strs(domain.IntentClasses),
		"intents_resolution_check":         strs(domain.Resolutions),
		"tokens_kind_check":                strs(domain.TokenKinds),
		"audit_log_actor_kind_check":       strs(domain.ActorKinds),
		"session_symbols_kind_check":       strs(domain.SymbolKinds),
		"users_skill_level_check":          strs(domain.SkillLevels),
		"questions_kind_check":             strs(domain.QuestionKinds),
		"questions_answer_floor_check":     strs(domain.Roles),
		"questions_phrased_for_check":      strs(domain.SkillLevels),
		"questions_phrased_by_check":       strs(domain.PhrasedBys),
		"questions_status_check":           strs(domain.QuestionStatuses),
		"answers_source_check":             strs(domain.AnswerSources),
		"decisions_risk_check":             strs(domain.Risks),
		"decisions_risk_stated_check":      strs(domain.Risks),
		"decisions_status_check":           strs(domain.DecisionStatuses),
		"decision_reviews_verdict_check":   strs(domain.Verdicts),
		"session_routes_agent_check":       strs(domain.AgentKinds),
		"session_routes_auth_check":        strs(domain.AgentAuths),
		"session_routes_tier_check":        strs(domain.RouteTiers),
		"session_routes_rule_check":        strs(domain.RouteRules),
		"session_routes_classifier_check":  strs(domain.RouteClassifiers),
		"session_routes_skipped_check":     strs(domain.RouteSkips),

		// 00010, the Slack outbox.
		"slack_deliveries_status_check":          strs(domain.DeliveryStatuses),
		"slack_deliveries_last_error_type_check": strs(domain.DeliveryErrorTypes),

		// 00016, triggers.
		"triggers_kind_check":          strs(domain.TriggerKinds),
		"trigger_events_outcome_check": strs(domain.TriggerOutcomes),

		// 00018, runners.
		"intents_dispatch_check":               strs(domain.DispatchStates),
		"intents_dispatch_provider_kind_check": strs(domain.ProviderKinds),
		"sessions_provider_kind_check":         strs(domain.ProviderKinds),
		"runner_user_providers_agent_check":    strs(domain.AgentKinds),

		// 00020, run pull requests.
		"run_pull_requests_outcome_check": strs(domain.RunPROutcomes),
		"run_pull_requests_status_check":  strs(domain.RunPRStatuses),

		// 00023, the retro queue.
		"retro_queue_outcome_check": strs(domain.RunPROutcomes),
		"retro_queue_status_check":  strs(domain.RetroStatuses),

		// 00027, factory metrics.
		"sessions_run_outcome_check":         strs(domain.RunOutcomes),
		"run_pull_requests_merge_kind_check": strs(domain.MergeKinds),
		"run_pr_reviews_state_check":         strs(domain.ReviewStates),
	}

	// Later migrations may redefine a constraint, so the last definition wins.
	got := map[string][]string{}
	files, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	for _, f := range files {
		b, err := fs.ReadFile(migrations.FS, f)
		if err != nil {
			t.Fatal(err)
		}
		// Only the Up section defines the schema. Down restores older lists.
		up, _, _ := strings.Cut(string(b), "-- +goose Down")
		for _, m := range checkIn.FindAllStringSubmatch(up, -1) {
			var vals []string
			for _, v := range strings.Split(m[2], ",") {
				vals = append(vals, strings.Trim(strings.TrimSpace(v), "'"))
			}
			got[m[1]] = vals
		}
	}

	for name, vals := range got {
		w, ok := want[name]
		if !ok {
			t.Errorf("migration constraint %s has no Go mirror in package domain", name)
			continue
		}
		a, b := slices.Clone(w), slices.Clone(vals)
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			t.Errorf("%s: Go has %v, SQL has %v", name, w, vals)
		}
	}
	for name := range want {
		if _, ok := got[name]; !ok {
			t.Errorf("Go enum for %s has no CHECK constraint in the migrations", name)
		}
	}
}

func TestRoleAtLeast(t *testing.T) {
	cases := []struct {
		r, floor domain.Role
		want     bool
	}{
		{domain.RoleAdmin, domain.RoleViewer, true},
		{domain.RoleEngineer, domain.RoleEngineer, true},
		{domain.RoleEngineer, domain.RoleLead, false},
		{domain.RoleViewer, domain.RoleRequester, false},
		{domain.Role("root"), domain.RoleViewer, false},
	}
	for _, c := range cases {
		if got := c.r.AtLeast(c.floor); got != c.want {
			t.Errorf("%s.AtLeast(%s) = %v, want %v", c.r, c.floor, got, c.want)
		}
	}
}

func TestTerminal(t *testing.T) {
	var terminal []domain.SessionStatus
	for _, s := range domain.SessionStatuses {
		if s.Terminal() {
			terminal = append(terminal, s)
		}
	}
	want := []domain.SessionStatus{domain.SessionDone, domain.SessionFailed, domain.SessionAbandoned}
	if !slices.Equal(terminal, want) {
		t.Fatalf("terminal states = %v, want %v", terminal, want)
	}
}
