# Core rules (shared; read on demand)

The core rules the todo rule (`todo.md`) and the review-lane briefs (`review-lanes.md`) cite by name, carried with
them so a repo clone keeps them (T0096). The global agent instructions point here instead of repeating them. Read
"Tests stay quick" before running tests for a change; read the other two before running review lanes, writing a
critic or verifier brief, or starting a review loop.

## Tests stay quick

**Tests stay quick** (user, 2026-11-10). A change must not make the suite noticeably slower: compare wall time
before and after and report both. Each new test uses the fewest processes, writers, iterations and sleeps that
prove its point; stress runs and measurements go in an opt-in script. A needed slowdown is stated and gets a todo.
**HARD RULE:** run only the tests the change affects; never rerun a suite without a code change in between (noise
is not evidence). Before the merge, run once every test that could exercise a changed file (the tests of the
changed modules and of their callers, found by grep), whatever the risk; the full suite only when the changed
code runs in every test: the test runner, test helpers or base classes and fixtures, or code their setup calls (user,
2026-11-11). A module the shared test base only imports (an exception class, a constant) does not count: run its
callers' tests (user, 2026-11-27).
Keep a run's full output in a file (`tee` it to a temp or scratch folder, never only through a filter such as `grep`
or `tail`; a runner that already logs it in full needs none), read a failure from that file, and never rerun a suite
to find a failure (user, 2026-11-23). No code touched (docs, rules, todos): no tests.

**UI work is tested in the real app** (user, 2026-11-11). For a change a user sees in an app's UI, the check in the
running app, started the way its user starts it, over its real backend and data, is part of testing and counts for
more than code tests. Unit tests of the logic do not replace it, nor does a browser harness or a stubbed backend.
If the app cannot be run, the work is not tested: list the check as open and ask the owner.

## Review loops converge

**Review loops converge in two or three rounds** (user, 2026-11-10; T0048/T0054 refinement took 7 rounds, one or
two new findings each, because capped critics reported the first few and stopped):
- Round 1 is a **full pass**: the critic walks every item (each acceptance line, field, test, changed file) and
  lists **every** finding, one line each, tagged **blocking** or **note**. The word cap shortens wording, never
  the list; it ends with "checked: …" naming what it covered.
- **Blocking** = a missing test, an untested branch or an acceptance item with no proof; the author would build
  or ship the wrong thing; an outcome is uncheckable or unproven; or it contradicts the code or an owner decision.
  A review lane's **major** counts as blocking. Everything else is a note: recorded, never a reason for another
  round; one left neither fixed nor rejected with a reason goes into the follow-up todo (todo rule "Found work").
- The fixer fixes the **class**: a finding about one item ("X has no test") is checked against every sibling item.
- Round 2+ is a **verification round** with a **bigger word cap** (user, 2026-11-10): the round-1 model, about 40
  tool calls and 500 words. It gets the finding ledger and the diff, checks
  each fix landed and the changed text adds no blocking defect, and does not re-review unchanged text or reopen
  dispositioned findings.
  A blocking defect it still sees in unchanged text is reported as "missed in round 1".
- No round limit (owner 2026-11-21): while a round is not green, fix and run another round. Only a finding that
  needs an owner decision goes to the owner; keep looping on everything else. From round 4 on, write a
  `REVIEW-LOOP round N: <why it is still not green>` line into the todo note (or the closing report when there is
  no todo), so long loops can be found and investigated later.

## Review-lane map

**Code changes: select review lanes by task risk before committing** (user, 2026-10-26). One brief with request,
acceptance criteria, diff, risk profile, selected lanes, and ≤ 3 key files per lane; build it with
`C:/dev/_tools/scripts/review-board.py <repo> --base <ref> --out <scratchpad>` (unused 11-11). The canonical lanes are
`review-correctness`, `review-scope`, `review-design`, `review-tests` and `review-visual` (where each tool keeps
them: its own file).
- Docs-only, isolated test-only, and one-line config changes: no formal panel; author evidence plus lightweight
  verification by the primary assistant (architect).
- Trivial, isolated production change: one relevant independent lane.
- **Small todo** (owner 2026-11-23, T0250): size S or smaller, risk low, under 150 changed lines; the S case of
  the next tier, with both lanes in one agent. One refine (and design) critic covering both critic lanes, its
  description saying "refine" (or "design") and the todo id, with a round 2 only after a blocking finding; one
  combined correctness+tests code-review lane (one agent, its description naming both lanes and the todo id); a
  verifier only after a blocking finding. The other tiers apply instead when the change is high risk (the last
  tier; touching another bucket counts), changes agent instructions (AGENTS.md, CLAUDE.md, the shared rules in
  `.ai`), hooks or agent settings, or has 150 changed lines or more.
- Under 150 changed lines and not high risk (below): correctness and tests only (user, 2026-11-05).
- Normal behavior or multi-file change: select relevant lanes; behavior changes normally include correctness and
  tests, add scope for broad diffs/requirement risk, and add design for ownership/interface/structural risk.
- High risk (security, persistence/schema, concurrency, public API, core algorithm, significant performance or
  availability impact, broad architecture/blast radius): the four lanes (correctness, scope, design, tests) plus an
  adversarial challenge; use a qualified security reviewer when available.
- **GUI or graphics change** (a GUI as todo.md "GUI work" defines it, plus rendered images, 3D scenes and
  animations): add `review-visual` to whatever tier it gets, the small-todo tier included. It reviews screenshots,
  renders or a recording of the change, not only the diff. The high-risk panel stays the four lanes plus adversarial;
  a high-risk GUI change gets that panel plus visual.

Reviewers work independently on first pass. High-risk work or material contested findings stay unaccepted until an
independent verifier runs or the authorized owner accepts the residual risk. Use the adversarial challenge only for
high-risk work; with no adversarial role, ask an independent selected reviewer for a separately labeled adversarial
pass. Use a chair for high-risk adjudication or material disagreement; with no chair role, the primary assistant
chairs and records dispositions; no chair accepts for the owner. With no qualified security reviewer, give
correctness and design an explicit security-focused brief, label specialist security coverage UNVERIFIED, and get
owner risk acceptance before accepting a high-risk security change. Verify material findings yourself; prove a "test proves nothing" claim by breaking the
production line, showing the test fails, and reverting. Do not change this lane map based on model tier until
benchmark evidence and the tier-weighting concept have been independently reviewed.

## Reuse the machine's tools

**A one-off script is the last resort** (T0278, from the 2026-11-24 daily review). Text replacements: use the Edit
tool, or for many write the old/new pairs as JSON and run `python -X utf8 C:/dev/_tools/scripts/apply-edits.py
<edits.json>` (each old must match once); never a Python replace script. To see what a hook decides on a recorded
call, replay it with `C:/dev/shared/claude-shared/hooks/tests/hook_impl.py` (the route in that repo's
`hooks/native/README.md`, "Replaying a hook call"); never write a new replay script. To read a commit or range,
run `pwsh -File C:/dev/_tools/scripts/git-review.ps1 -Repo <repo> -Ref <ref|A..B>` (log, stat and a diff capped at
15k chars, cut files named; T0294) instead of separate git log, show and diff calls.

## Payback gate for tooling fixes

**A tooling fix is built only when it pays back within two weeks** (owner 2026-11-29, T0348). A tooling fix is
work on the hooks, the ToDo tool, Watchdog, the session-review scripts, or agent config and rules. Its todo names
the measured daily waste: weighted tokens per day and minutes per day, from the daily review checkpoint's
`waste.txt` (its class row) or another named measurement. It also names the expected effect, the share of that
waste the fix removes. It passes the gate in either of two ways:
- **on tokens**: daily weighted waste x effect x 14 is at least the fix's cost, the median weighted per done for
  its size in the checkpoint's `todo-cost.txt` section 1 (1.0M for S and 3.1M for M on 2026-11-28);
- **on time**: it names a measured time loss above 0 (owner waits or session stalls, e.g. `waste.txt`'s minutes)
  and how that loss hinders development. There is no minutes threshold: time counts (owner: "Yes, time counts").

A fix that fails both is not filed; the daily review moves its action to Table 2 as "no action: fails payback
gate" (the `waste` column, `/daily-review` step 4.2). This is not a feature freeze (the owner declined one on
2026-11-16): the gate orders and filters tooling fixes, it does not stop them.
