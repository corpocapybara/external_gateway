---
date: 2026-12-12
author: agent
todos: [EG0097]
branches: [agent/eg0097]
sessions: []
---
# Handover: EG0097 review round 1 fixes, then e2e, merge, done

## Done
- EG0097 in-progress (owner re-sized L->M), branch agent/eg0097, worktree C:/dev/apps/external_gateway/.worktrees/EG0097, all committed (code, tests, docs).
- Design: docs/design/EG0097-google-oauth-consent.md (read `## Decisions in brief`).
- Tests: `go run ./cmd/tools/gotest2junit -race -run 'TestOAuth|TestExampleConfigLoads' ./internal/server/ ./internal/config/` 68 tests, 0 failed; full `./internal/server/... ./internal/config/...` exit 0.
- Code review round 1, high-risk panel spawned in the previous session as review-<lane> agents: scope PASS, design PASS, correctness PASS, adversarial PASS, tests FAIL (2 blocking).
- Split-off drafts EG0099 (GSheets ops) and EG0100 (egw-desktop pending consent), both blocked by EG0097; leave them draft.
- TestExampleConfigLoads decodes config.example/config.yaml with yaml (config.Load refuses the template's empty agent token_sha256 placeholders); scope lane judged it meets the Docs item.

## Left, in order
1. Fix tests-lane BLOCKING:
   a. TestOAuthCrossWorkspaceSecretNotWritten: add a foreign `refresh_secret_ref` case (refresh rotation write and callback write both refused).
   b. TestOAuthConsentCallback: start a cooldown for the key before the callback; assert it is cleared after.
2. Fix cheap notes in the same pass:
   - consentCallback closes its server before the page flushes (correctness N1): close only after the handler returns (e.g. Shutdown with a short ctx); fix the wrong comment in `cancel`.
   - startConsent: refuse up front (403 oauth_consent, no listener) when secret_ref/refresh_secret_ref is outside the workspace (correctness N2, adversarial N3); add a case.
   - TestOAuthConsentCallbackRejects: pin 400 for state cases, exact status for the others. TestOAuthConsentStart: capture logs and assert no URL/state/challenge.
   - Replace sleeps in the stored-became-non-empty, callback-lock and replay tests with deterministic test hooks (e.g. a hook func called just before taking oauthRefreshMu).
   - Optional: `isCrossTenant` substring match -> typed sentinel error in internal/secrets (design N1).
   - Document that non-JSON oauth sites now pre-refresh a missing token and fail with "oauth: no access token and refresh failed" instead of calling without a bearer (correctness N3).
   - For the final report (accepted, no change): invalid_grant on a JSON env leaves the dead refresh token, so a token call repeats once a consent lapses; an agent holding consent_url can cancel or complete the consent (owner policy item 4).
3. Rerun affected tests with -race, commit, round 2 = ONE review-verifier agent (description naming EG0097) with the finding ledger and diff.
4. `todo move EG0097 reviewed` (lanes correctness,design,scope,tests,adversarial; rounds 2), then test evidence.
5. E2E with the owner: deploy (`deploy/update.ps1`, admin shell; ask the owner if not elevated); in the local workspace config (see .ai/LOCAL.md, untracked) set the gdocs site oauth to `client_json_ref: secret://<ws>/gclientsecret` + refresh_secret_ref + the three scopes, remove `disabled: true`; delete the gdocs access and refresh secrets via /admin/secrets DELETE; gdocs.list -> consent_url; owner opens it; gdocs.list returns docs; delete the access secret again -> succeeds, no consent_url. Record test.kind=e2e.
6. `--no-ff` merge agent/eg0097 into master, push, `todo done --apply`, remove worktree and branch, `todo work clear EG0097 --session <id>`.

## Open sessions and agents
- None: all review lanes reported; no side sessions.

## Next briefs
- Round-2 verifier brief: give the round-1 findings above (tests B1, B2 + the applied notes) and `git diff <round-1 tip>..agent/eg0097`; cap ~30 tool calls, <=400 words; end with `checked:`.

## Key files
internal/server/oauth_consent.go, internal/server/oauth_client.go, internal/server/server.go (acquireAccessToken, refreshOAuthToken, executeOp consent arm, writeDenyFields), internal/config/config.go, internal/server/oauth_consent_test.go, internal/config/client_json_test.go, docs/GDOCS.md, AGENTS.md, config.example/config.yaml.
