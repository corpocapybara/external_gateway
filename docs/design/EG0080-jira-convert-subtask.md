# EG0080 design: jira: convert a sub-task to a Task under an epic

## Decisions in brief

- One Go-side op `jira.convert_subtask` on a new connector `jira-move`, not http-rest YAML ops with agent polling (D1).
- Params `key`, `parent` (required, issue-key pattern), `env`; target project is always the key's own project (D1, D3).
- Scope: `jira_key_scope` `issue_keys: [key, parent]` in the op, checked again in the connector; load time refuses a `jira-move` op without it (D2).
- Refusals before any write are `*policy.ConstraintDenied` (403 `constraint`): parent in another project, key not a sub-task, parent not hierarchyLevel 1. Malformed keys: 403 `validation` (pattern). Everything else: the gateway's `{"status":"error"}` body (D3).
- Task type = the project's non-sub-task type named `Task`, read from `GET /rest/api/3/project/{key}?expand=issueTypes` (D4).
- Move body pinned: `sendBulkNotification:false` (owner), the four infer flags true, `issueIdsOrKeys:[key]`, mapping key `<project>,<Task id>,<parent id>` (D4).
- Wait: poll `bulk/queue/{taskId}` every 1 s up to 60 s (package variables); success only on COMPLETE with no failed or invalid issues; then a re-read must show the Task type and the parent (D5).
- Answer: key, id, issue_type {id,name}, parent_key, status_before, status_after, fix_versions, task_id; no `allow_fields` on the op (D6).
- `jira.issue` returns `id`: a `jira.issue` op is added to `config.example/operations.yaml`; the owner's workspace's gitignored copy gets `id` too; no other workspace (owner) (D7).
- e2e before the merge: branch build deployed with the worktree's `deploy/update.ps1` (elevated, restarts all workspace gateways), the owner-approved sub-task → epic its epic (owner) (D8).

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

**D4 Requests** (Jira Cloud v3 on the site's default env only, the `newJiraClient` rule; client from
`newRestClient`, no Tempo):
1. `GET /rest/api/3/issue/{key}?fields=issuetype,project,status,fixVersions,parent`
2. `GET /rest/api/3/issue/{parent}?fields=issuetype,project`
3. `GET /rest/api/3/project/{project}?expand=issueTypes` → first type with `name == "Task"` and `subtask == false`;
   none: error `project <P> has no standard issue type named Task`.
4. `POST /rest/api/3/bulk/issues/move`, body built from Go structs (marshalled, so keys are escaped), exactly
   `{"sendBulkNotification":false,"targetToSourcesMapping":{"<P>,<Task id>,<parent id>":{"inferClassificationDefaults":true,"inferFieldDefaults":true,"inferStatusDefaults":true,"inferSubtaskTypeDefault":true,"issueIdsOrKeys":["<key>"]}}}`.
   A non-2xx or an empty `taskId`: error.

**D5 Wait.** `jiraMovePollInterval = time.Second`, `jiraMoveWaitLimit = 60 * time.Second` (package variables).
`GET /rest/api/3/bulk/queue/{taskId}`: `ENQUEUED`/`RUNNING` keep polling; `COMPLETE` succeeds only when
`failedAccessibleIssues` is empty and `invalidOrInaccessibleIssueCount` is 0; any other status, a poll error, or the
limit: error `bulk task <id> <cause> (last status <S>)`; at the limit it adds that the move may still finish. Then
request 1 again: issue type id must be the Task id and `parent.key` the parent, else error naming both.

**D6 Answer.** `{"key","id","issue_type":{"id","name"},"parent_key","status_before","status_after","fix_versions":[names],"task_id"}`.
Dispatch entry `pickEnv: true, shape: true` (like `jira-worklog`); the example op sets no `allow_fields`, so the
whole answer passes. `status_after` differing from `status_before` is reported, not refused (inferStatusDefaults).

**D7 `jira.issue` id.** `config.example/operations.yaml` gains `jira.issue` (GET `/rest/api/3/issue/{key}`,
`jira_key_scope issue_keys [key]`, `allow_fields` with `key`, `id`, summary, status, issuetype, parent key,
fixVersions names). the owner's workspace's `operations.<ws>.yaml` gains `id` and `jira.convert_subtask`; `config.<ws>.yaml` role
`dev-bot` gains `jira.convert_subtask`. Other workspaces unchanged (owner).

**D8 e2e.** Copy `config.*.yaml` and `operations.*.yaml` into the worktree (gitignored there), run the worktree's
`deploy/update.ps1` elevated (one UAC prompt; it builds the branch `egw.exe` and restarts every workspace gateway
with configs identical to main's). Record `jira.issue` + `jira.worklog_issue` the owner-approved sub-task, call the op with parent
its epic, record both again. After the merge, deploy master the same way from the main checkout. The bulk-change
and move permissions of the workspace's Jira credential are unverified until this call.

## Test plan

1. `internal/server/jira_move_test.go` `TestJiraConvertSubtask/happy`: fake Jira scripted queue ENQUEUED→RUNNING→COMPLETE; asserts request sequence, exact POST body, 200 answer fields.
2. `TestJiraConvertSubtask/refusals` table: ABC-1 key, ABC-1 parent, `acme-1`, parent in OPS (in scope), key type Story, parent hierarchyLevel 0 → 403 rule; fake saw no POST.
3. `TestJiraConvertSubtask/failures` table: each D4/D5 failure → `status:"error"` with cause text; wait limit lowered to ms.
4. `go test ./internal/policy ./internal/server`: `TestConnectorDispatchMatchesPolicy`, connector want-list, `TestExampleOpsLoad`, new `TestJiraMoveOpLoad` (each D2 load refusal).
5. `TestExampleJiraOps`: `jira.issue` added; checks `id` in the shaped answer.
6. `.ai/OPERATIONS.md` section read in review.
7. e2e as D8, recorded test.kind=e2e.

## Not changed

`jira.edit` and the other Jira ops; `jira-worklog` and `newJiraClient`; other workspaces; `deploy/*.ps1`; the policy
check order in `server.go`.
