---
date: 2026-12-22
author: agent
todos: [EG0118, EG0119]
branches: [agent/eg0118, agent/eg0119]
sessions: []
---
# Handover: finish EG0118, then build and deliver EG0119

## Done
- The user asked "start on EG0117"; it was split into EG0118 (cli-tools) and EG0119 (deploy) and stays as their parent.
- EG0118: refined, design none, state in-progress. Code, tests and docs committed as 611e2e8 on agent/eg0118 (worktree .worktrees/EG0118, clean). The five acceptance tests pass, fail against the parent's code, and the package's 17 other tests pass.
- EG0118 code review round 1 on 611e2e8, both lanes by agents of session ba809711-73e9-4d6e-8e37-b94d9d02c200: correctness PASS, tests PASS, no blocking finding. The move to in-review was blocked there (context guard), so state, review fields, announce and evidence are not recorded yet.
- EG0119: refined (critic round 1 PASS), design none, state in-progress. Worktree .worktrees/EG0119 has no changes yet.

## Left, in order
1. EG0118: fix or reject, each with a reason, the review notes (none blocking):
   - N1 server.go apiPublish, apiAdminRegenerate, apiService: when elevated, an error now skips recheck/refresh, so after "published, but restart failed" the UI keeps the old state. The unelevated path already did.
   - N2 server.go deploy with checker.go checkAll: checkAll returns at once when a check is running, so a periodic check that started mid-deploy gets no follow-up. The success path had this race before.
   - N3 after the 5 min helper timeout the re-check runs while update.ps1 may still work.
   - N4 elevate_test.go: no test that a successful deploy is re-checked too; add an exit 0 case.
   - N5 TestDeployRechecksAfterFailure returns once lastCheck is set, but checkAll then writes state.json into the TempDir; poll for state.json instead.
   - N6 the install workspace folder is pre-created, so a MkdirAll before the check would pass; one refusal case without that folder, asserting it stays absent.
   - N7 no test for an egw.exe that exists but cannot start; a text file as egw.exe, expect "run Re-deploy".
2. EG0118: rerun the package tests, move to in-review. A round 2 verifier is needed when production code changes; else say in the note that only tests changed since 611e2e8.
3. EG0118: set announce, evidence per acceptance item, move to reviewed (lanes correctness,tests), then todo deliver. Bucket cli-tools needs no owner sign-off.
4. EG0119: build it. Plan: at the end of deploy/update.ps1 collect the services that are not Running (Get-Service with -ErrorAction SilentlyContinue; a failure counts as not running), go on with the rest, then name them and `exit 1` instead of "Deploy done"; not a throw. Harness runUpdate in deploy/update_windows_test.go: a status per service, services that do not start, one not installed, and a caller script that uses & and prints LASTEXITCODE. Cases are in the todo's body and acceptance.
5. EG0119: review lanes, then ask the owner for the sign-off in chat (bucket deploy, owner_signoff: review). Never record one that was not given. Then deliver.
6. After each delivery run the affected tests on master; EG0117 closes with its last part through todo done.

## Open sessions and agents
- None. All four agents have reported.

## Next briefs
- None.

## Key files
- todo/EG0118.md, todo/EG0119.md
- cmd/egw-desktop/elevate.go, elevate_test.go, server.go; deploy/update.ps1, deploy/update_windows_test.go
- docs/design/EG0114-deploy-config-check.md, section "Decisions in brief" (D3: any non-zero exit refuses)
- Trap: deliver removes the worktree, so never leave a shell with its working directory in .worktrees/<ID>; use git -C and go -C.
- Trap: env-guard blocks writes it reads as the user Temp folder; use the todo's temp folder with a literal path.
- Trap: the files have CRLF line ends; the machine is often at 100% CPU, so use -parallel 4 for ./deploy.
- The uncommitted .ai/shared/rules files, todo/EG0115.md and todo/PRIORITY.md in the main checkout belong to others.
