# EG0083 design: gitlab.mr_note_update: edit an existing MR note

Workspace names are placeholders (EG0038): `acme` maps to the real workspace in the gitignored `.ai/LOCAL.md`.

## Decisions in brief

- New op `gitlab.mr_note_update` (PUT `/projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}`,
  body `{"body": "{{body}}"}`), granted to acme role `dev-bot` only, like `gitlab.mr_note` (D5).
- Own notes only (owner 2026-12-01): a new op-level `precheck: gitlab_own_note`, the second value of the existing
  `precheck` field, not a new constraint type (D1).
- Load check: http-rest, no `slack_file_content`/`multipart`/`jira_attachment_content`, `project_id` required string,
  `mr_iid` required int, `note_id` required string with pattern exactly `^[0-9]+$` (D2).
- Run: GET the note, then GET `/user`, as synthetic GET ops with no precheck, through the op's site, resolved env,
  credential and proxy; the first failure stops (D3).
- Outcomes per GET as `jira_issue_link`: transport error and status >= 400 pass through, < 200 and 3xx and a
  non-object body are 403 `constraint` (D3).
- Ids are compared as canonical positive integer literals (`^[1-9][0-9]*$`) decoded with `UseNumber`, other forms
  deny; the note's `id` must equal `note_id`; `system` must be absent or `false`; a deny names the note id, never
  upstream data (D4).
- No cache of `/user`: two extra GETs per edit of a rarely used write op (D6).
- The posting guard that asks the user for the exact text is the workspace's own agent hook, filed in that
  workspace's store; egw only enforces the grant and the precheck (owner 2026-12-01; D7).
- Dry-run never calls upstream, so it skips the precheck, as for `jira_issue_link` (D3).

## Acceptance

Restated from the todo (`todo show EG0083`): the policy load check and `TestGitLabOwnNoteLoad`; the server precheck
behaviour; the table test `internal/server/gitlab_note_precheck_test.go`; the op and grant in the acme ops and config
files (source and deployed); the `.ai/OPERATIONS.md` section and row and the README line; the e2e on the live acme
gateway running the branch build.

## Anchors

- `internal/policy/errors.go`: `PrecheckJiraIssueLink`, `ConstraintDenied`.
- `internal/policy/registry.go`: `Operation.Precheck`; the `jira_attachment_content` refusal of any precheck.
- `internal/policy/jira_key_scope.go`: `validateJiraKeyScope` (the `switch op.Precheck`).
- `internal/server/server.go`: `executeHttpConnector` (the `op.Precheck == policy.PrecheckJiraIssueLink` call),
  `precheckJiraLink`, the `*policy.ConstraintDenied` handling in the op handler, `handleDryRun`.
- `internal/server/jira_link_precheck_test.go`: `recUpstream`, `auditRecords`, `TestJiraLinkDeletePrecheck`.
- `internal/policy/jira_key_scope_test.go`: `TestJiraScopeLoad`.
- `.ai/OPERATIONS.md`: `### precheck: jira_issue_link`, the GitLab ops table.

## Decisions

### D1. A precheck value, not a constraint
Constraints run before the request from params alone (`CheckConstraints`); ownership needs upstream data, which is
what the op-level `precheck` field exists for. A second value keeps one mechanism: constant
`PrecheckGitLabOwnNote = "gitlab_own_note"` in `internal/policy/errors.go`, the `Precheck` comment names both.

### D2. Load-time checks
A new `case PrecheckGitLabOwnNote` in the `switch op.Precheck` of `validateJiraKeyScope` (the switch already runs for
every op). The function name stays; its doc comment says it also checks every precheck. Refusals:
`operation <id>: precheck gitlab_own_note needs ...` for a non-http-rest op or one with `slack_file_content`,
`multipart` or `jira_attachment_content`; `project_id` missing, not string or not required; `mr_iid` missing, not
int or not required; `note_id` missing, not string, not required, or pattern not exactly `^[0-9]+$`. The method is
not checked (a future DELETE op may reuse the precheck).

### D3. Running the precheck
New file `internal/server/gitlab_note_precheck.go`, `precheckGitLabOwnNote(ws, op, params, workspace, envName)`,
same contract as `precheckJiraLink`: status 0 and nil error to go on; else a response to return or a
`*policy.ConstraintDenied`. Called from `executeHttpConnector` next to the Jira call. Two synthetic GET ops
(`ID: op.ID + ".precheck"`, `Precheck` empty, so no recursion): the note path with params `project_id` (string),
`mr_iid` (int, passed through unchanged and expanded like every op's path param), `note_id` (string), then `/user`
with no params; both get `env: envName` (the resolved name, so
`cluster` and `default_env` hit the same env as the op). Each GET in order: transport error -> returned as error;
status >= 400 -> that status and body; < 200 or 300-399 -> deny (redirects are not followed by the http-rest
client); body not a JSON object -> deny. The note GET also proves the note is on that MR (GitLab answers 404
otherwise). `handleDryRun` returns before any dispatch, so dry-run needs no change. Audit: only a
`*policy.ConstraintDenied` is audited as `deny` (rule `constraint`); a transport error or a passed-through status
>= 400 takes the existing upstream path and is audited as `allow` with that status (0 for a transport error), as for
every op today.

### D4. Ownership check
Bodies are decoded with `json.Decoder.UseNumber`; trailing data after the value counts as not a JSON object
(deny), as in `shapeResponse`. The note's `system` must be absent or JSON `false`. The note's
`id` must equal `note_id` (fail closed if GitLab ever answers another note). `author` must be an object (extra
fields ignored) and `author.id` and the `/user` `id` must be `json.Number` values in canonical positive form
`^[1-9][0-9]*$` (GitLab ids are plain positive integers); anything else (`"7"`, `7.0`, `-0`, `-7`, `7e0`, `null`,
missing) denies, fail closed, even when it names the same number. Compared as strings, so ids above 2^53 compare
exactly. A bot token user passes like any other user when the ids match. Deny details: `note <id>: written by another user`, `note <id>: system note`, `note <id>: author id
missing or not an integer`, `token user id missing or not an integer`, `note <id>: unexpected status <n>`,
`note <id>: response is not a JSON object` (and the `/user` equivalents). No username or other upstream value is
echoed. Author ids never change, so the GET-then-PUT gap leaves no ownership race.

### D5. Op, grant and docs
Op in the acme ops file next to `gitlab.mr_note_create`, `response.allow_fields` copied from `gitlab.mr_note`, grant
in role `dev-bot` next to `gitlab.mr_note`; both gitignored, deployed with `deploy/update.ps1`. `.ai/OPERATIONS.md`
gets `### precheck: gitlab_own_note` (needs, outcome table for both GETs, id rule, load errors, dry-run) and a GitLab
table row; README's GitLab `api`-scope write list gains the op.

### D6. No /user cache
Caching the token user's id would save one GET per edit but needs invalidation on secret writes and reloads. The op
is a rare manual write, so two extra GETs cost nothing that matters.

### D7. Posting guard outside egw
egw has no user-approval mechanism; the workspace's agent hook asks the user for the exact text. Adding this op to
that hook is filed in that workspace's own todo store (owner 2026-12-01), not part of this change.

## Test plan

- Policy load check: `internal/policy` `TestGitLabOwnNoteLoad` (one valid op, one op per refusal); the existing
  unknown-precheck case in `TestJiraScopeLoad` still passes.
- Server precheck behaviour and test: `internal/server/gitlab_note_precheck_test.go` `TestGitLabOwnNotePrecheck`, one
  table over `recUpstream`, asserting status, rule, exact request list and one audit record per row; the rows are the
  ones the acceptance lists (own note, other author, 404, 401, transport errors, 3xx both GETs, array body, system
  values, id type edges and big ids, PUT 403 pass-through, allow_fields on the PUT reply, `note_id` `abc`, env and
  cluster stg, dry-run), plus `7e0` vs `7` (deny; valid JSON but not canonical, unlike `07`, which is invalid JSON), a note `id` other than `note_id` (deny), `author` with extra
  fields (allowed), a note body with trailing data after the object (deny), PUT 200 with a non-JSON body
  (`upstream_body` returned) and a missing `body` (403 `validation`, no request). Every deny row also asserts the
  detail names the note id (or the token user) and that neither the detail nor the audit record contains the other
  author's username or any `/user` field. `TestGitLabOwnNoteLoad` includes a valid `DELETE` op (method unchecked, D2). Harness details: every allow-path fixture uses canonical positive ids and a note `id` equal to the path `note_id`. The test op sets `Response: policy.ResponsePolicy{AllowFields: ...}` copied from
  `gitlab.mr_note` and the PUT handler returns a JSON object with one extra field, which must be stripped. The
  note-GET transport error uses a closed server's env; the `/user` transport error uses a handler that answers the
  note GET with `Connection: close` (so `/user` opens a fresh connection, which Go's transport does not retry) and
  hijacks and closes the connection on `/user`. The dry-run row calls `srv.handleDryRun` directly (the router, not
  `executeOp`, reads `?dry_run=true`) with a valid own-note body and expects 200 and no upstream request.
  Transport-error rows expect an `allow` audit record with upstream status 0, pass-through rows `allow` with the
  upstream status, deny rows `deny` with rule `constraint`.
- D6 and D7 need no test: D6 adds no code, D7 is outside egw.
- Op and grant: `grep -n gitlab.mr_note_update` on the acme ops and config sources and deployed copies.
- Docs: read the new section and row.
- E2e: live acme gateway on the branch build (owner runs the elevated deploy): capabilities, own-note edit with
  owner-approved text, other user's note 403 with before/after `gitlab.mr_discussions`, missing body 403.
  Run: `go build ./...` and `go vet ./internal/policy/ ./internal/server/`, then `go test` on the changed packages
  and their importers found by grep: `./internal/policy/ ./internal/server/ ./cmd/egw/ ./cmd/egw-admin/
  ./cmd/egw-desktop/ ./internal/connectors/uonet/`.

## Not changed

`CheckConstraints`, the http-rest connector, `handleDryRun`, `precheckJiraLink`, `gitlab.mr_note` and
`gitlab.mr_note_create`, capabilities, MCP and checksum code (none reads `Precheck`).
