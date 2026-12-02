# 0020. The pull request report: written from what the coordinator holds, with a risk label that never says less than the facts

- Status: Accepted (M9 slice A; no GitHub App renders it yet)
- Date: 2026-12-02
- Deciders: owner (chose the M9 direction on 2026-12-02, [ROADMAP](../plan/ROADMAP.md#m9-the-software-factory))

## Context

`zt done --pr` opened a pull request whose body named only the session and its intent. The reviewer then had to find the rest somewhere else: what the agent planned, which decisions it took and how risky they were, what it asked and what people answered, and which other sessions touched the same files. The coordinator already holds all of that. M9 runs agents that nobody watches (slice D), so the pull request becomes the place where a person first reads the work. Auto-merge eligibility (slice C) also needs a risk value that a machine can read.

The forces are these.

1. **An agent writes most of the facts.** Plan text, decision titles, question text, and symbol names come from the agent, and from tickets and messages the agent read. A body built from them can carry markdown that hides text, pings people, or plants a fake label.
2. **An agent can understate risk** (T45). ADR-0009 §4.2 already stops a decision from saying `low` when its text names a risky area. A report label needs the same floor, and the plan and the paths can name a risky area that no decision mentions.
3. **The body leaves Zentri.** It goes to GitHub, where people outside the team may read it. Plans and diffs are scanned for secrets before storage (T18), but answers, decision text, and notices are separate inputs.
4. **The session token is gone by the time zt opens the pull request.** `zt done` ends the session first, which revokes the token. Only the user token is left.
5. **A pull request body is limited** to 65,536 characters on GitHub.
6. **The pull request must still open** when the coordinator is old, down, or refuses. The push has already happened by then.

## Decision

1. **One read route.** `GET /v1/sessions/{session_id}/report` returns the report as JSON together with its rendered markdown. Its action is `session_report.read`. The session's own token can read it, and so can a user who has the viewer role or above in the project. A peer session cannot, because the report carries questions and answers that peers do not see (T1). A caller in another org gets 404. Every read happens in one repeatable-read, read-only transaction, so the report shows one moment in time. The route writes nothing.
2. **What the report holds**, all of it already stored:
   - the intent's summary and ticket,
   - the latest plan (summary, steps, files),
   - the latest snapshot's numstat and its public symbols,
   - every path the session ever claimed,
   - its decisions with risk and status, including whether a later accepted decision of the session replaced each one, counted the way the merge check counts it,
   - its questions with their answers, and whether each answer was reused,
   - its overlap notices (`unclaimed_edit`, `claim_conflict`, `overlap_symbol`, `overlap_plan`, `symbol_near_duplicate`), worded as the digest words them. Lines that read the same fold into one, with a count.
   - the route the model router chose.
3. **The risk label is `high` when any of these holds, and `low` otherwise:**
   - one of the session's decisions is `high`;
   - the ADR-0009 §4.2 keyword floor (`decisions.RiskAreas`) matches the intent summary, the plan summary, or a plan step;
   - the floor matches the words of a changed, claimed, or planned path, split on `/ _ . -`.

   Each reason is written down in fixed wording. The agent cannot lower the label. It can only add facts that raise it.
4. **Attention list.** The report lists, in fixed wording, what someone has to settle before merging: a session that is not `done`, a high-risk decision that is not replaced and is still proposed or was rejected, and a question that is open or expired.
5. **Rendering.** The markdown begins with one machine-readable line, `<!-- zentri:report v1 session=<id> risk=<low|high> -->`. Slice C and the GitHub App read that line, and the report prints it only once. Free text is backslash-escaped. A zero-width space follows every `@`, so a body never mentions anyone. Names and paths go into code spans, with any backtick turned into `'`. The report caps its lists: 50 file rows, 40 symbols, and 20 items in any other list. Lines are cut at 300 characters and the whole body at 60,000 bytes, on a UTF-8 boundary. Each cut says that it happened.
6. **Secret scan twice.** Every text field goes through `secretscan.Redact` before rendering, and the finished markdown goes through it once more. `redacted` in the JSON says whether the scan replaced anything.
7. **`zt done --pr`** reads the report with the user token after it pushes, and uses its markdown as the pull request body. If the read fails or the markdown is empty, the pull request opens with the old one-line body, and zt explains why on stderr. The report never blocks the pull request.

## Consequences

- A reviewer reads the plan, the decisions, the answers, and the overlaps in the pull request itself, and the risk label is at least as high as the facts warrant.
- Slice C can gate auto-merge on `risk=low` from the marker line, and slice D's runner uses the same body.
- Because the floor is keyword-based, it raises false alarms. For example, a path named `auth_test_fixtures.go` makes a report `high`. A false `high` costs a reviewer some attention. A false `low` could let work merge unread, so the report errs toward `high`.
- The report reflects what the coordinator holds when zt reads it. A later answer or decision does not update the pull request body. Rerunning `zt done --pr` on a pull request that already exists does not update it either: the forge refuses a second pull request for the branch.
- Deferred: the GitHub App adapter that renders and updates the report, and the optional sections the roadmap names (benchmark or budget results, a security scan summary, and screenshots from `zt upload`). None of that data exists in the coordinator yet.
- `make docs-gen` adds the route to the API reference.

## Alternatives considered

- **The agent writes the body.** That is the cheapest option, but the agent then sets its own risk and decides what to leave out, which is the opposite of force 2.
- **zt builds the body from local state.** zt does not hold other sessions' overlaps, answers given in Slack, or decision reviews, and two clients would have to keep one format in step.
- **Let a peer session read the report**, as it reads plans and diffs. Questions can carry product context meant for one session, and nothing a peer needs is only in the report.
- **A `risk:` label on GitHub instead of a marker line.** A label needs write access to the repository's labels, which the CLI path does not ask for. The GitHub App can add one later from the marker line.
- **Fail `zt done --pr` when the report fails.** The branch is already pushed by then, so failing would leave the user to open the pull request by hand for no gain.
