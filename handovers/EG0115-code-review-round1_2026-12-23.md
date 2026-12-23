---
date: 2026-12-23
author: agent
todos: [EG0115]
branches: [agent/eg0115]
sessions: []
---
# Handover: EG0115 code review round 1 open (machine went to sleep, 2026-12-23)

State: EG0115 `in-review`, branch `agent/eg0115` (tip b7608fe, rebased on master addeefb), worktree `.worktrees/EG0115`, clean. Risk high: panel = correctness, scope, design, tests, adversarial, then one verifier.

## Done
- Refined (2 rounds) and designed (2 rounds); design `docs/design/EG0115-grafana-flux.md` (read `## Decisions in brief`).
- Guard fixes committed in b7608fe: string-key member access (`schema["_from"]`), `array._from`, unclosed and mismatched brackets, test cases per form.
- `go test -count=1 -run "DsQuery|GrafanaQuery" ./internal/policy/ ./internal/server/`: ok, ok (on b7608fe).
- Branch build passes `--check-config` for cc, cm, thp with the current live files (`.scratch/EG0115/egw.exe`).
- Review round 1, three of five lanes returned; apply their findings in ONE rewrite:
  - Scope lane (pass): OPERATIONS.md "ds_query" Flux bullets: non-ASCII is accepted inside a regex too; any `.bucket`/`.defaultBucket`/`.organization` is refused, not only `v.`; name the other refusals (unbalanced brackets, ambiguous `/`, number touching a name, string escapes).
  - Design lane (accept after 1): (1) gofmt: `fluxIdent =regexp` lacks a space in ds_query_flux.go; (2) drive the identifier switch from `fluxGuarded` so the five names live in one table; (3) the `fluxImports` comment is wrong for schema (`_from`, covered by D5). Notes left: named type for the uid map, three-value fluxSlash, map-order key in the refusal.
  - Tests lane (changes needed, majors = blocking): (a) regex after each keyword `return and or not if exists` unpinned; (b) `at(i-2).is("array")` unpinned: add refused `foo.from(host: "x")`, `schema.from(...)` and `f = array.from`; (c) the digit arm of "a number runs into a name" has no case (`x = 5m3`); (d) acceptance 5: live `operations.thp.yaml` lacks `flux_datasource_uids` (planned for the live step). Minors: compare the whole forwarded body; the mixed request asserts both queries forwarded; allowed cases for `!= < > <= >= + * % ^`, tab and CRLF, a time with fraction and offset, text starting with `v.` and ending with a variable, the string `"from"`.

## Left, in order
1. Collect the correctness and adversarial lanes (below), apply all findings in one commit on the branch, rerun the go test line above, run one `review-verifier` (round 2), move `reviewed` with `review.lanes=correctness,scope,design,tests,adversarial`.
2. Owner: a high-risk security change with no specialist security reviewer: the core lane map asks for owner risk acceptance before accepting; ask once, with the residuals (Flux stdlib version not recorded, live token permissions not read).
3. Live check (acceptance 5 and 6): add `flux_datasource_uids: [<the metrics bucket's -flux uid, .ai/LOCAL.md line 138>]` under grafana.query's ds_query in `operations.thp.yaml` (main checkout, gitignored; update its comment), then the owner runs `.scratch/EG0115/deploy-branch.ps1` ELEVATED (this shell is not; the gateway must run as LocalSystem for the Teleport tunnel). Call with `.scratch/EG0116/call.ps1 -Op grafana.query -BodyFile <json>`: a Flux read (from, range last hour, limit) must answer 200 with a row; the same text with a `to(bucket: ...)` stage on `grafana.query?dry_run=true` must answer 403 constraint. A Teleport login may be needed (owner types password + OTP). Record `todo evidence EG0115 1..6` and test.kind=e2e.
4. `--no-ff` merge to master, push, `todo done EG0115 --apply`, remove worktree and branch, `todo work clear EG0115 --session <id>`.

## Open sessions and agents
No side sessions. Two background review agents of session 4bdf1133-b9f5-47f8-84da-ac660f305ed5 were still running; if that session does not resume, relaunch both (agent types `review-correctness` and `review-adversarial`, description naming EG0115):
- correctness: agent abc8cbac14e2003d1, C:\Users\krzys\AppData\Local\Temp\claude\86fe8367bba3092f\4bdf1133-b9f5-47f8-84da-ac660f305ed5\tasks\abc8cbac14e2003d1.output
- adversarial: agent a2fd58792b3ea0fe6, same folder, a2fd58792b3ea0fe6.output

## Next briefs
None written; no continuation session was started (the machine was going to sleep).

## Key files
internal/server/ds_query_flux.go, internal/server/ds_query_flux_test.go, internal/policy/dsquery.go, .ai/OPERATIONS.md (worktree); `.scratch/EG0115/` (acceptance.txt, deploy-branch.ps1, egw.exe) in the main checkout.
