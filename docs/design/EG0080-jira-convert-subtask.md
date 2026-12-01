# EG0080 design: jira: convert a sub-task to a Task under an epic

## Decisions in brief

- One Go-side op `jira.convert_subtask` on a new connector `jira-move`, not http-rest YAML ops with agent polling (D1).
- Params `key`, `parent` (required, issue-key pattern), `env`; target project is always the key's own project (D1, D3).
- Scope: `jira_key_scope` `issue_keys: [key, parent]` in the op, checked again in the connector; load time refuses a `jira-move` op without it (D2).
- Refusals before any write are `*policy.ConstraintDenied` (403 `constraint`): parent in another project, key not a sub-task, parent not hierarchyLevel 1. Malformed keys: 403 `validation` (pattern). Everything else: the gateway's `{"status":"error"}` body (D3).
- Task type = the project's non-sub-task type named `Task`, read from `GET /rest/api/3/project/{key}?expand=issueTypes` (D4).
- Move body pinned: `sendBulkNotification:true` (owner, after the live 403 on false), the four infer flags true, `issueIdsOrKeys:[key]`, mapping key `<project>,<Task id>,<parent id>` (D4).
- Wait: poll `bulk/queue/{taskId}` at once, then every 1 s up to 60 s (package variables); `failedAccessibleIssues` decoded raw (absent/null/[]/{} = none); success only on COMPLETE with no failed or invalid issues; then a re-read must show the Task type and the parent (D5).
- Answer: key, id, issue_type {id,name}, parent_key, status_before, status_after, fix_versions, task_id; no `allow_fields` on the op (D6).
- `jira.issue` returns `id`: a `jira.issue` op is added to `config.example/operations.yaml`; the live workspace's gitignored ops file gets `id` too; no other workspace (owner) (D7).
- e2e before the merge: branch build deployed with the worktree's `deploy/update.ps1` (elevated, restarts all workspace gateways), the owner-approved sub-task becomes a Task under the owner-approved epic (D8).

## Acceptance

Restated from EG0080 (frozen at `designed`):
1. Happy path via `TestJiraConvertSubtask` (HTTP handler, `config.example/operations.yaml`, fake Jira): reads key, parent and project types, exactly one bulk move POST with the pinned body, polls to COMPLETE, re-reads, 200 with key, type, parent, status before/after, fixVersions, taskId.
2. Refusals (table): out-of-scope or malformed key/parent, parent in another project, key not a sub-task, parent not hierarchyLevel 1 → 403 `validation`/`constraint`, no move POST.
3. Failures (table): read 4xx (key, parent, project), no Task type, move 400, empty taskId, poll 4xx/5xx, any non-COMPLETE end status, COMPLETE with failed/invalid issues, wait limit, re-read mismatch → `"status":"error"` naming the cause (taskId and last status once a task exists). 1 s / 60 s package variables.
4. Connector registered in `knownConnectors` and `connectorDispatches`, jira site only; `go test ./internal/policy ./internal/server` passes incl. `TestConnectorDispatchMatchesPolicy`, `TestExampleOpsLoad`, `TestExampleJiraOps`.
5. `jira.issue` in `config.example/operations.yaml` with `id`, driven by `TestExampleJiraOps`; the owner's workspace's gets `id`.
6. `.ai/OPERATIONS.md` documents the op.
7. e2e on the deployed branch build: the owner-approved sub-task → Task under its epic; same key, status, fixVersions, `logged_hours`, worklog count; numeric `id`.

## Anchors

- `internal/policy/connectors.go` `knownConnectors`
- `internal/server/dispatch.go` `connectorDispatches`
- `internal/policy/registry.go` load loop calling `validateJiraKeyScope`
- `internal/policy/jira_key_scope.go` `JiraKeyScopeFor`, `CheckIssueKey`, `JiraIssueKeyRe`
- `internal/policy/errors.go` `ConstraintDenied`
- `internal/server/server.go` the `errors.As(err, &cd)` deny and the `"status": "error"` body after `dispatchConnector`; `resolveEnv`
- `internal/server/jira_worklog.go` `newRestClient`, `restClient.do`, `newJiraClient` (default-env rule)
- `internal/server/example_jira_ops_test.go` `TestExampleJiraOps`
- `internal/policy/constraint_types_test.go` `TestExampleOpsLoad`
- `internal/server/dispatch_test.go` `TestConnectorDispatchMatchesPolicy` and its `pickEnv` list; `internal/policy/connector_load_test.go` want-list
- `config.example/operations.yaml` Jira section; `.ai/OPERATIONS.md` Jira ops
- `deploy/update.ps1`, `deploy/workspaces.ps1` `Get-EgwWorkspaces`

## Decisions

**D1 Go composite op.** Connector `jira-move`, op `jira.convert_subtask`, `path: convert_subtask` (the action, as
`jira-worklog` uses `path`; any other action is a load error). Rejected: http-rest `jira.move` + `jira.bulk_task`.
A body template cannot pre-check the issue types, cannot turn the epic key into the numeric id the mapping key
needs, cannot pin the target project to the key's (a wrong `project` would move the issue and change its key), and
leaves the agent to poll an async task. Params: `key`, `parent` (type string, required, pattern
`^[A-Z][A-Z0-9_]*-[1-9][0-9]*$`), `env` (string).

**D2 Scope.** The op carries `jira_key_scope` (`projects: $workspace.jira_projects`, `issue_keys: [key, parent]`):
an out-of-scope key is 403 `constraint` before the connector runs. New `internal/policy/jira_move.go`
`checkJiraMove`, called in the registry load loop, refuses a `jira-move` op whose `path` is not `convert_subtask`,
whose `key`/`parent` are not required strings, or with no `jira_key_scope` listing both in `issue_keys`. The
connector checks both keys again with `JiraKeyScopeFor(op, ws)` + `CheckIssueKey` (returned as `ConstraintDenied`).

**D3 Refusals and errors.** After the two issue reads and before any write, the connector returns
`&policy.ConstraintDenied{}` (→ 403 `constraint`) when: parent's `fields.project.key` differs from the key's; the
key's `fields.issuetype.subtask` is not true; the parent's `fields.issuetype.hierarchyLevel` is not 1 (not the type
name, which is localisable). Every other failure returns an error → 200 `{"status":"error","error":...}`.

**D4 Requests** (Jira Cloud v3 on the site's default env only: `executeJiraMove` repeats `newJiraClient`'s
default-env check, error `jira-move operations run on environment X only`, since `newJiraClient` needs Tempo; client
from `newRestClient`; `restClient.do` errors on >= 400 with 300 bytes of body and decodes a 201 normally):
1. `GET /rest/api/3/issue/{key}?fields=issuetype,project,status,fixVersions,parent`
2. `GET /rest/api/3/issue/{parent}?fields=issuetype,project`
   The key's issue must carry `fields.project.key` (else error); the parent's `fields.project.key` must equal it
   (missing or different: `ConstraintDenied`); the parent's numeric `id` must be non-empty (else error, so the
   mapping key is never `P,T,`).
3. `GET /rest/api/3/project/{project}?expand=issueTypes` → first type with `name == "Task"`, `subtask == false` and
   a non-empty id; none (no issueTypes, only a sub-task Task, empty id): error `project <P> has no standard issue type named Task`.
4. `POST /rest/api/3/bulk/issues/move`, body built from Go structs (marshalled, so keys are escaped), exactly
   `{"sendBulkNotification":true,"targetToSourcesMapping":{"<P>,<Task id>,<parent id>":{"inferClassificationDefaults":true,"inferFieldDefaults":true,"inferStatusDefaults":true,"inferSubtaskTypeDefault":true,"issueIdsOrKeys":["<key>"]}}}`.
   A non-2xx or an empty `taskId`: error. `taskId` is decoded raw and accepted as a JSON string or number (the
   spec example is a string); one with `/?#\` or a space is refused. The structs declare fields alphabetically, so
   the marshalled bytes are the order pinned above; the single-key map needs no ordering.

`sendBulkNotification` was false (owner: no notification) until the e2e: Jira answered 403 "You do not have the
necessary permissions to disable bulk mail notifications for this operation." (turning it off needs Jira admin);
the owner chose true (2026-12-01).

**D5 Wait.** `jiraMovePollInterval = time.Second`, `jiraMoveWaitLimit = 60 * time.Second` (package variables; server
tests do not run in parallel, so a test swaps them and restores with `t.Cleanup`). The first poll is immediate, then
one sleep between polls; the loop stops before a sleep that would pass the limit.
`GET /rest/api/3/bulk/queue/{taskId}`: `ENQUEUED`/`RUNNING` keep polling; `COMPLETE` succeeds only when
`failedAccessibleIssues` (decoded as `json.RawMessage`: its JSON type is not pinned by the spec; absent, `null`,
`[]`, `{}` are empty) is empty and `invalidOrInaccessibleIssueCount` is 0; any other status, a poll error, or the
limit: error `bulk task <id> <cause> (last status <S>)`; at the limit it adds that the move may still finish. Then
request 1 again: issue type id must be the Task id and `parent.key` the parent, else error naming both.
The wait uses `restClient.do`'s background context (30 s per request from the httprest client): a client that
disconnects does not cancel it, so its handler runs up to the 60 s limit. Acceptable for a rare write op.
A Go-side refusal is denied after the three reads; like `precheckJiraLink`, those reads are then not in the
allow audit line (the deny line is written).

**D6 Answer.** `{"key","id","issue_type":{"id","name"},"parent_key","status_before","status_after","fix_versions":[names],"task_id"}`.
Dispatch entry `pickEnv: true, shape: true` (like `jira-worklog`); the example op sets no `allow_fields`, so the
whole answer passes. `status_after` differing from `status_before` is reported, not refused (inferStatusDefaults).

**D7 `jira.issue` id.** `config.example/operations.yaml` gains `jira.issue` (GET `/rest/api/3/issue/{key}`,
`jira_key_scope issue_keys [key]`, `allow_fields` with `key`, `id`, summary, status, issuetype, parent key,
fixVersions names). the owner's workspace's `operations.<ws>.yaml` gains `id` and `jira.convert_subtask`; `config.<ws>.yaml` role
`dev-bot` gains `jira.convert_subtask`. Other workspaces unchanged (owner).

**D8 e2e.** Edit the live workspace's `operations.<ws>.yaml` and `config.<ws>.yaml` in the main checkout first (they
must survive the post-merge deploy), then copy every `config.*.yaml` and `operations.*.yaml` into the worktree (gitignored there), run the worktree's
`deploy/update.ps1` elevated (one UAC prompt; it builds the branch `egw.exe` and restarts every workspace gateway
with configs identical to main's). Record `jira.issue` (incl. numeric `id`) + `jira.worklog_issue` for the owner-approved sub-task, call the op with
its epic as parent, record both again; the `id` must be the same before and after (same issue, not a clone). After the merge, deploy master the same way from the main checkout. The bulk-change
and move permissions of the workspace's Jira credential are unverified until this call.

**D9 Docs.** `.ai/OPERATIONS.md` gains a `jira.convert_subtask` section (params, scope and type checks, body, wait,
errors); `.ai/CONNECTORS.md` lists `jira-move` with the other connectors; the `AGENTS.md` architecture diagram's
connector list gains `jira-move`.

## Test plan

1. `internal/server/jira_move_test.go` `TestJiraConvertSubtask/happy`: fake Jira scripted queue ENQUEUED→RUNNING→COMPLETE, routed by call count; the re-read returns another status and fixVersions than the first read, so status_before/after and fix_versions prove which read feeds them; asserts the request sequence, the exact POST body bytes, the 200 answer fields. Workspace has no Tempo site.
2. `TestJiraConvertSubtask/refusals` table, each asserting HTTP 403 and the `rule`, and no POST: key ABC-1, parent ABC-1 (constraint, no request at all); key `acme-1`, parent `ACME-1/x` (validation); parent in SUP (in scope) and parent with no `fields.project`; key type Story (`subtask:false`) and `subtask` absent; parent hierarchyLevel 0 and absent (constraint, after the two reads); `env` other than the default (error, no request).
3. `TestJiraConvertSubtask/failures` table, each asserting `status:"error"`, the cause text, and taskId plus last status once a task exists: 404 on key, on parent, on project; parent with empty id; project with no issueTypes, with only a sub-task Task, with a Task of empty id; move 400; 201 with empty taskId; poll 404 and 500; FAILED, CANCELLED, CANCEL_REQUESTED, DEAD, an unknown status; COMPLETE with failedAccessibleIssues a non-empty array, a non-empty object, invalid count 1; RUNNING forever with interval and limit lowered to ms ("may still finish"); re-read with the wrong type, with the wrong parent. Plus success rows: COMPLETE with failedAccessibleIssues `[]`, `{}`, `null`, absent; numeric taskId.
4. `go test ./internal/policy ./internal/server`: `TestConnectorDispatchMatchesPolicy`, connector want-list, `TestExampleOpsLoad`, new `TestJiraMoveOpLoad` (each D2 load refusal).
5. `TestExampleJiraOps`: `jira.issue` added (comment "six" → seven ops); asserts the request path and `id` in the shaped answer.
6. `.ai/OPERATIONS.md` op section, `.ai/CONNECTORS.md` connector entry, the connector list in `AGENTS.md`'s architecture diagram: read in review.
7. e2e as D8, recorded test.kind=e2e.

## Not changed

`jira.edit` and the other Jira ops; `jira-worklog` and `newJiraClient`; other workspaces; `deploy/*.ps1`; the policy
check order in `server.go`.
