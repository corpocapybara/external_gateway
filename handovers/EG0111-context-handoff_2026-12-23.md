---
date: 2026-12-23
author: agent
todos: [EG0111, EG0113]
branches: [agent/eg0111-batch]
sessions: []
---
# Handover: EG0111 + EG0113 batch, from in-testing to done

Batch delivery (one branch, one merge, one `todo done EG0111 EG0113 --apply`; rules: `todo rules batch`). Handed over only because this session's context is full; nothing is blocked.

## Done
- Branch agent/eg0111-batch, worktree .worktrees/EG0111, one commit bec8398 (5 files, 124 insertions, 20 deletions).
- Refine: 2 rounds, passed. Design: none.
- Tests on bec8398: `go test ./internal/server ./internal/policy ./internal/connectors/uonet ./cmd/egw ./cmd/egw-admin ./cmd/egw-desktop` all ok (internal/server 25.055s, internal/policy 4.726s). The new tests fail with master's server.go and dsquery.go (TestGrafanaESDryRun, TestGrafanaBigIntegerExact, TestOpResponseNotJSONObject, 4 rows of TestLoadDsQuery).
- Code review: one combined correctness+tests lane, round 1 PASS, no blocking finding; both todos moved to reviewed with review.head=bec8398.
- `todo evidence` recorded for every acceptance item of both todos; `announce` set on both; both are in-testing.

## Left, in order
1. Move both to tested on bec8398, e.g. `todo move EG0111 tested --repo C:/dev/apps/external_gateway --evidence test.head=bec8398 --evidence "test.command=go test ./internal/server ./internal/policy ./internal/connectors/uonet ./cmd/egw ./cmd/egw-admin ./cmd/egw-desktop" --evidence "test.line=ok internal/server 25.055s; ok internal/policy 4.726s; ok uonet, cmd/egw, cmd/egw-admin, cmd/egw-desktop"` (same for EG0113). Do not rerun the tests: no code changed since that run.
2. The server bucket's flow lists tests `scripted, e2e` (e2e: a live op call through the running gateway). No e2e has run: it needs the branch build deployed (deploy/update.ps1, Admin shell). If the move into tested is refused for it, ask the owner; do not bypass.
3. `git merge --no-ff agent/eg0111-batch` into master in the main checkout, push (master also holds other sessions' unpushed commits: the earlier push was refused as "1 commit on master is not a todo commit; push by hand", so check with the owner before pushing theirs), `todo done EG0111 EG0113 --apply`, `git branch -d agent/eg0111-batch`.
4. Branch agent/eg0115 (another session, in review) edits .ai/OPERATIONS.md, internal/policy/dsquery.go, dsquery_test.go and internal/server/teleport_app_test.go too: if it lands first, rebase and rerun only the tests of the files it touched.
5. Report per todo: final state, what changed, what is open.

## Open sessions and agents
None: every critic and review agent has reported; no side session or background task is running.

## Next briefs
None. Notes for the closing report, all outside both todos: number literals in query/queries and in replies now pass verbatim (1.0, 1e3 are no longer normalised); a null upstream body used to panic and is now answered as upstream_body; the dry run decodes only the first JSON value and skips the scope and tunnel checks (pre-existing); jira_move.go and jira_worklog.go re-marshal replies before executeOp and may still round big integers (not checked).

## Key files
- internal/server/server.go (handleDryRun, executeOp, buildOpBody, exactBodyNumbers)
- internal/policy/dsquery.go
- internal/server/teleport_app_test.go, internal/policy/dsquery_test.go
- .ai/OPERATIONS.md
- handovers/eg0111-eg0113-batch_2026-12-23.md (the earlier note)
