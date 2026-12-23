# EG0122 finding: jira-move and jira-worklog replies and integers above 2^53

Checked on master 1333ef3 (2026-12-23). Result: **no lossy path in either file; no code change.**

An integer loses digits above 2^53 only when it is decoded into `float64` (an `interface{}` target or a float
field) and written out again. Both connectors decode every upstream answer through `restClient.do`
(`internal/server/jira_worklog.go:129`, `json.Unmarshal(resp.Body, out)` at :148), and every `out` passed to it
is a typed struct. No call passes an `interface{}` or map target.

## internal/server/jira_move.go
- Issue id and issue type id: `string` fields (:29, :33); project issue type id: `string` (:183).
- `hierarchyLevel`: `*int` (:36), only compared with 1, never in the reply.
- `taskId`: `json.RawMessage` (:211), the upstream bytes kept verbatim, trimmed of quotes and returned as the
  string `task_id` (:216, :248).
- `failedAccessibleIssues`: `json.RawMessage` (:91), used verbatim in an error text only (:266).
- `invalidOrInaccessibleIssueCount`: `int` (:92), a count, error text only.
- The reply map (:240-249) holds strings and a `[]string` only; `json.Marshal` at :139 writes no number.

## internal/server/jira_worklog.go
- `tempoWorklogId` and `issue.id`: `int64` (:161, :163), exact up to 2^63-1; a larger value fails the decode with
  an error, it is never rounded. Both leave as decimal strings through `strconv.FormatInt` (:184, :188);
  `worklogEntry.ID` is a `string` (:345).
- Jira issue id: `string` (:192), parsed with `strconv.ParseInt(.., 10, 64)` (:754) and sent to Tempo as an
  `int64` `issueId` (:823), which `json.Marshal` writes with every digit.
- Seconds fields: `int` (:170, :171, :206-208), 64-bit on the build targets (windows/amd64).
- Every `float64` in the file is an hours value computed from integer seconds (`hoursOf` :328, the report fields
  :351, :474-479, :493, :501) or the `hours` request param (:394); none carries an upstream integer id.
  An upstream seconds value above 2^53 would make that derived two-decimal hours figure inexact (:328-329, :592);
  it is not an id and no real duration is that large, and an update sends the seconds as an exact int.
- Request params that name ids are strings: `worklog_id` (:851), `key` (:677, :772, :850).
- `json.Unmarshal` at :997 reads the local activities file, not an upstream answer.

## After the connector
Both connectors return the marshalled reply to `executeOp` (dispatch.go:44-45), whose reply shaping keeps
integers exact since EG0111.

## Review
Independent correctness and tests review, round 1: PASS, no blocking finding. It re-derived every `.do(` call
(jira_move.go:150, :188, :213, :259; jira_worklog.go:222, :233, :239, :260, :315, :830, :864, :933; :956 passes
nil) and every other decode site, and found no input that loses an id digit. A numeric `key` or `worklog_id`
param fails the `.(string)` read and is refused, not rounded. No test added: no code changed.
