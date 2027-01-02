# Core rules (shared; read on demand)

The core rules the todo rule (`todo.md`) and the review-lane briefs (`review-lanes.md`) cite by name, carried with
them so a repo clone keeps them (T0096). The global agent instructions point here instead of repeating them. Read
"Tests stay quick" before running tests for a change; read the other two before running review lanes, writing a
critic or verifier brief, or starting a review loop.

## Tests stay quick

**Tests stay quick** (user, 2026-11-10). A change must not make the tests noticeably slower: compare the wall
time of the affected tests before and after and report both. Each new test uses the fewest processes, writers, iterations and sleeps that
prove its point; stress runs and measurements go in an opt-in script. A needed slowdown is stated and gets a todo.
**HARD RULE:** run only the tests the change affects; never rerun a suite without a code change in between (noise
is not evidence). Before the merge, run once every test that could exercise a changed file (the tests of the
changed source files and of their callers, found by grep), whatever the risk, short of a full suite.
**A full suite needs the owner's sign-off first and is discouraged** (owner 2026-12-26, CS0189: "full suite should
require my signoff and be discouraged"). A full suite is all or nearly all tests of a repo, or of its whole Go
module or solution (`go test ./...`, a bare `pytest`, `dotnet test`, `python -m unittest` or `run_tests.py`), also
when split into parts or listed by name. One affected package, test project or test file among several is not one.
- Usually only changed code that runs in every test justifies asking: the test runner, test helpers or base classes
  and fixtures, or code their setup calls (user, 2026-11-11). A module the test base only imports (an exception class,
  a constant) does not count: run its callers' tests (user, 2026-11-27).
- Ask with the reason and the expected time. Don't wait for the answer: without a yes, run the changed code's own
  tests and a named sample of the tests that use what changed, merge on those, and say so in the report.
- A yes covers one change, with the rerun after a fix to it; another change asks again.
- Nothing else stands in for the sign-off: not a todo's acceptance, a brief, a script or a project doc that names the
  full suite. An acceptance item that demands one without the owner's quoted words is not run: run the affected tests
  and ask the owner to narrow the item to them.
**Exception, Go** (owner 2026-12-22, TD0964): a diff that changes Go code and no `.py` file runs no Python test; a port
branch that also changes Python files runs only the Python tests its diff changes.
Keep a run's full output in a file (`tee` it to the session scratchpad or the todo's scratch or temp folder, never only through a filter such as `grep`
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
- **New material in a fix is checked as new design** (CS0207, a trial from the 2026-12-27 review-round study: 25 of
  46 later blocking findings in three long todos were defects in what the previous fix had just written). When a fix
  adds a mechanism, state, field or list, the author, before the verifier starts (with no verifier: before the fix
  counts as done), lists the new material and checks each new state or field against every existing writer and each
  new branch against a test; a new list or mechanism is checked through the branches it adds, a list also for the
  cases it leaves out. For a guard, also run a differential probe of master, the branch and the real tool. With no
  code yet (a refine or design round) or none at all (rule text, docs), the writers and branches are those the text
  and the current code name, "a test" is the named test or acceptance item that covers the branch, and the guard
  probe runs master and the real tool against the outcome the text promises.
  The round 2+ brief carries the result as a line of its own, in this form (owner 2027-01-02, CS0277):
  `New material: <item> -> checked against <writer or test>; ...` (or one entry per list line under the label) or
  `New material: none`. In Claude Code the hook `verifier-brief-guard` refuses a critic or verifier launch (naming a
  todo id) or resume that states round 2+ without it, and from round 3 one without the same-kind line of the next bullet.
- **Another shape of the same kind changes the approach** (owner 2026-12-28, CS0182; EV0104 patched one shape per
  round through 6 rule versions and 7 code rounds). When a round's blocking finding is another shape of the same
  kind as a blocking finding of an earlier round of the same step (refine, design or code review), the author does
  not patch just that shape. They change the approach (a narrower rule, another mechanism), or keep it, say why it
  still holds, and fix the finding with its whole class.
  - *Same kind*: the same named cause or invariant broken through another input, event or caller, e.g. a refuse-list
    passed by one more quoting form. A sibling "missed in round 1" counts too, a rejected finding does not. The
    verifier's brief asks it to say which earlier finding a new one repeats.
  - Record the choice in any round, also before round 4: `REVIEW-LOOP round N: same kind as <finding>; changed to
    <approach>` or `...; kept because <why>` (from round 4 on also why it is still not green, below). From round 3 the
    verifier's brief carries that line, or `Same kind: none` when no finding repeats one (CS0277).
  - A changed approach counts as new material (the bullet above) and gets the one round 2+ verifier; when it only
    narrows a rule, the author also checks the cases it now leaves out. In code review the todo moves back as todo.md
    "Delivery" says for a new approach; a design text it departs from is updated, and the same author check and
    verifier cover that text. A departure from the design that no design section or owner decision settles, and a change
    of frozen acceptance, go to the owner first.
- Round 2+ is a **verification round** with a **bigger word cap** (user, 2026-11-10): the round-1 model, about 40
  tool calls and 500 words. It gets the finding ledger (with each applied finding's closure evidence, todo.md
  "Review lanes"), the diff and the fix's list of new material with what each
  entry was checked against (or "no new material"), checks each fix landed and the changed text adds no blocking
  defect, and does not re-review unchanged text or reopen dispositioned findings; it may read unchanged code only to
  check a list entry, also to look for a writer the entry misses.
  A blocking defect it still sees in unchanged text is reported as "missed in round 1".
- **Tight rounds** (owner 2026-12-14, T0472; one session's refine loop on MA0119/MA0121/MA0122 took 56 rounds):
  the author applies all of a round's findings in **one rewrite** before the next round, never a rewrite and
  relaunch per finding. Round 2+ is one verifier, **never a relaunch of the round-1 lanes** (the high-risk panel's
  independent verifier in the lane map below is that one verifier, and the adversarial lane's one first pass beside
  it, after the round-1 rewrite, is not a relaunch; exception: the two mockup lanes, `visual` and `ux`,
  each give a verdict on every new mockup version, todo.md "GUI work"); a critic that returns without `checked: …` gets
  a continuation critic in the same round, not a new round. A finding the critic itself defers to design (or
  another later step) is a note, unless it names a missing test or an unproven acceptance item.
- No round limit (owner 2026-11-21, kept 2026-12-14): while a round is not green, fix and run another round. Only a
  finding that needs an owner decision goes to the owner; keep looping on everything else. From round 4 on, write a
  `REVIEW-LOOP round N: <why it is still not green>` line into the todo note (or the closing report when there is
  no todo), so long loops can be found and investigated later.

## Review-lane map

**Code changes: select review lanes by task risk before committing** (user, 2026-10-26). One brief with request,
acceptance criteria, diff, risk profile, selected lanes, and ≤ 3 key files per lane; build it with
`C:/dev/_tools/scripts/review-board.py <repo> --base <ref> --out <scratchpad>` (unused 11-11). The canonical lanes are
`review-correctness`, `review-scope`, `review-design`, `review-tests` and `review-visual` (where each tool keeps
them: its own file); `review-ux` judges GUI mockups in the refine or design step only, never a code change.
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
  adversarial challenge; use a qualified security reviewer when available. Round 1 runs the four lanes (plus visual for a GUI change); the
  adversarial challenge runs once, as a full pass on the head after the round-1 rewrite (at once when round 1 needs
  none), beside the verifier of the round-1 fixes (todo.md "Review lanes", TD0785).
- **GUI or graphics change** (a GUI as todo.md "GUI work" defines it, plus rendered images, 3D scenes and
  animations): add `review-visual` to whatever tier it gets, the small-todo tier included. It reviews screenshots,
  renders or a recording of the change, not only the diff. For a GUI it runs in MATCH mode: does the finished GUI
  match the approved mockup, nothing else; the design was judged on the mockup (todo.md "GUI work"). The high-risk panel stays the four lanes plus adversarial;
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

**A fix for a recurring item proves its share first** (owner 2026-12-26). When the item already had a fix, or this fix
covers only some shapes of it, replay the item's recorded hits of the last 7 days (all there are, if fewer) against
the planned change before building, and write in the todo `Replay: <removed> of <all> hits (<days>, <command>)`; all
hits of the item count, not only those of the shape. The share is the expected effect on the item's own waste. Hits
that cannot be replayed (rule text, speed): `Replay: n/a, <why>` and an estimated share. Under 10% the fix is not
built alone, also when it passes on time: widen it or group it with other shapes until it reaches 10%. Exempt: a
guard's wrong pass (a safety hole) and a repair (a failing test, an unusable command, lost edits); a false ask or
refusal with a way round is no repair.
