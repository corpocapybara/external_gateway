# Operations Guide

## Operation definition structure

Operations are defined in YAML files (`operations.globex.yaml`, `operations.acme.yaml`) and loaded at startup, and again on `POST /admin/reload`, into the operation registry. An ops file that defines no operations is not an empty catalog: the registry then falls back to five built-in ops without constraints (`jira.search`, `jira.create`, `jira.comment`, `jira.status`, `pg.query`; `registerBuiltIn` in `internal/policy/registry.go`), so never deploy an empty ops file.

```yaml
operations:
  <operation-id>:
    connector: http-rest          # Which connector to use
    site: gitlab                  # References site in config.<ws>.yaml
    method: GET                   # HTTP method (for http-rest connector)
    path: /projects/{project_id|urlencode}/repository/branches
    params:                       # Parameter definitions
      project_id:
        type: string
        required: true
      search:
        type: string              # Optional param, no required field
      per_page:
        type: int
        default: 100
        max: 100
    body_template: |              # Optional: JSON body template for POST/PUT
      {"name":"{{name}}", "maxResults":{{maxResults}}}
    constraints:                  # Optional: validation constraints
      - type: readonly
      - type: jql_scope
    response:                     # Optional: field allowlisting
      allow_fields:
        - name
        - commit.short_id
        - commit.committed_date
```

## Path template features

### Parameter substitution

`{param_name}` — replaced with the param's string value (from request body params).

Raw `{param_name}` values are rejected if they contain `/`, `%`, `..`, `?`, `#`, `\` or control chars (path injection). A param whose real values contain `/` (Jenkins `job`, GitHub file `path`, Bitbucket `branch`) must set `multi_segment: true` in its param def; `..`, `?` etc. are still rejected. A `multi_segment` value may carry `%XX` escapes (Jenkins branch jobs: `job/repo/job/release%252F9.19`), except escapes decoding to `/`, `\`, `.`, `?`, `#` or a control char (`%2F`, `%2e`, …). Otherwise use `|urlencode`. Placeholders are expanded in a single pass, so a value containing `{other}` stays literal. Paths take single braces only: an op whose `path` contains `{{` or `}}` is refused at load (the `{{x}}` form belongs to `body_template`).

### URL encoding

`{param_name|urlencode}` — replaced with URL-path-encoded value. Essential for GitLab project IDs containing `/`. A value of `.` or `..` is refused. After a `?` in the path the value is query-escaped instead, so it cannot add query parameters.

A raw `{param_name}` also refuses `;`, and after a `?` in the path `&`, `=` and `+`.

### Site variables

Taken from the environment in `config.<ws>.yaml` (`expandPathTemplate`, `internal/server/pathtemplate.go`):

- `{site.workspace_id}` — env `workspace_id` (Bitbucket or Clockify workspace ID)
- `{site.user_id}` — env `user_id`
- `{site.workspace}` — env `workspace` (Bitbucket workspace slug)
- `{site.org}` — env `org` (GitHub organization or user)
- `{site.group}` — env `group`

### Query parameter paths

When a path contains `?path={key}` or `&path={key}`, the value is URL-query-escaped (once) instead of checked as a path value, for path-through-query scenarios such as the Kibana console proxy.

## Body templates

Write `"{{param_name}}"` (quotes in the template) for string values, which are JSON-escaped, and a bare `{{param_name}}` for numbers, booleans, objects and lists. Placeholder names are `[A-Za-z0-9_]+`; `{{now}}` is the UTC time as `yyyymmddhhmmss`:

```yaml
body_template: |
  {"query":{"bool":{"must":[{"query_string":{"query":"{{query}}"}}]}},"size":{{size}}}
```

The template is filled in one pass: text inside a substituted value (even `{{other}}`) is never substituted again,
and placeholders with no matching param render as empty.

## Extra headers and file uploads

`headers:` adds fixed request headers to one operation (e.g. `X-Atlassian-Token: no-check` for Jira uploads, or
`X-ExperimentalApi: opt-in` for experimental Service Management endpoints). Auth headers are set after them.

`multipart:` sends the body as `multipart/form-data` with one file part. The agent passes the file name and the
file's bytes base64-encoded; the gateway never reads a path from disk. Both params must be declared (give the name a
`pattern` and the content a `maxlen`), and the op cannot also have a `body_template`. The audit log records the
content param as its length only. An op call's JSON body is capped at 20 MB (HTTP 413 above that).

```yaml
multipart:
  field: file                 # form field name
  filename_param: filename
  content_param: content_base64
```

The `{{now}}` substitution is available for generating timestamps:
```yaml
body_template: |
  {"name":"gateway-login-{{now}}"}
```

## Elasticsearch multi-search (`msearch`, EG0109)

`msearch: {index_pattern: 'logs-acme.*'}` builds a `_msearch` body from the required params `index` (string) and
`query` (object): two lines, each marshalled JSON. `index` must be one name matching the pattern, or a wildcard that stays
inside it (`logs-acme.app-*` and `logs-acme.*` pass, `logs-*` does not; `*` stands for index name characters; no comma
or whitespace). Only on an `http-rest` `POST` op outside slack, without `body_template` or
`multipart`, and with `headers: {Content-Type: application/x-ndjson}` (load refuses the op without it). Neither param goes into the query string. The pattern limits the target index only: `query` can reference other
indices the datasource reads (`docs/TELEPORT.md` "App tunnels").

## Grafana datasource query (`ds_query`, EG0110, EG0115)

`ds_query: {datasource_uids: [<uid>, ...], flux_datasource_uids: [<uid>, ...]}` builds the `/api/ds/query` body from the required params `queries`
(array, with `max_items` from 1 to 10), `from` and `to` (strings, e.g. `now-1h`, `now`); none goes into the query string.
Only on an `http-rest` `POST` op outside slack with `path: /api/ds/query`, without `body_template`, `multipart`,
`msearch` or a file content handler; load refuses the other shapes, an empty `datasource_uids` and a `Content-Type` header
(any letter case) other than exactly `Content-Type: application/json`. An integer above 2^53 in `queries`, or in an
`msearch` `query` (a `search_after` value), is sent with the digits given, and every op's JSON reply keeps the
upstream's digits (EG0111). The optional `flux_datasource_uids` names the Flux datasources (no uid in both lists):
the list a uid is in picks its guard.

Every query is checked before anything is sent, also on `?dry_run=true`; one refusal (403 `rule: constraint`) refuses the whole request:

- `datasource` is an object whose string `uid` is listed. A `datasourceId` key anywhere, or a `datasource` key below
  the top level (any letter case), is refused. Expression queries (`__expr__`) are refused unless `__expr__` is
  listed; a listed one must still pass the read-only guard, which an expression carrying `rawQuery: true` and a
  `SELECT` text does. Do not list `__expr__`.
- Read-only guard, `datasource_uids`: `rawQuery` is the JSON `true` and `query` is a string whose `;`-separated statements each start
  with `SELECT` or `SHOW` and hold no word ending in `INTO` (quoted too, so some harmless queries are refused).
  Builder-mode and Flux queries are refused, as are a `query` text containing `|>` (the Flux pipe) and a query
  object with a `rawSql` key (the guard reads only `query`).
- The gateway cannot see a datasource's query language: a Flux datasource goes in `flux_datasource_uids` only, never
  in `datasource_uids`, whose word checks do not parse Flux. List only datasources whose credentials are read-only.
- Read-only guard, `flux_datasource_uids` (each refusal names its reason; why: `docs/design/EG0115-grafana-flux.md`):
  - Keys: only `refId`, `datasource`, `query`, `rawQuery` (`true`), `intervalMs`, `maxDataPoints`, `resultFormat`,
    `hide`. `options` is refused: Grafana pastes its values into the text.
  - Reads: `from(bucket: "<name>")` written exactly so, `buckets()`, `array.from(`. `to`, `wideTo` and `cardinality`
    are refused as names, also behind leading underscores (read a column so named as `r["to"]`; a `to:` label is
    fine), and so is a string such as `"_from"` that names one of the five behind an underscore.
  - Imports: `array`, `date`, `experimental/aggregate`, `influxdata/influxdb/schema`, `join`, `math`, `regexp`,
    `strings`, `timezone`, `types`. `option`, `builtin`, `package`, `testcase` are refused.
  - Variables: `v.timeRangeStart`, `v.timeRangeStop`, `v.windowPeriod`, each standing alone. Any other `.bucket`,
    `.defaultBucket` or `.organization` is refused wherever it stands (string, comment, `r.bucket`), not only on
    `v`: Grafana replaces such names in the text. Read a column so named as `r["bucket"]`.
  - No `$` in strings and no escape but `\n \r \t \\ \"`; no `"` or `\/` in a regex, which closes on its line. No
    non-ASCII character outside strings, regexes and comments.
  - Also refused: unbalanced brackets, a `/` that could divide or open a regex (after `}`, `<-`, `.`, at the start
    of the text or right after the imports), and a number touching a name or another number (`5mto`, `5m3`).

## Jira attachment content (`jira_attachment_content`, EG0008)

`jira_attachment_content: true` on an http-rest op serves one attachment's content. The op needs required params
`key` (issue key) and `id` (attachment id), or `filename` instead of or next to `id` (below); give them patterns that pin the project (e.g. `^PROJ-[0-9]+$`,
`^[0-9]+$`). egw reads `/rest/api/2/issue/{key}?fields=attachment`, checks that `id` (exact string) is listed
on that issue and that the issue answers under the same key, then downloads `/secure/attachment/{id}/{filename}`
from the site's `base_url` (the upstream `content` URL is never used; redirects are not followed). Basic (with
`user`) or bearer auth only; `proxy_host` sites are not supported. The op's `path` and `method` are ignored;
`body_template`, `response.allow_fields`, `multipart`, `slack_file_content` and `precheck` are refused at load.

- Types: `image/png|jpeg|gif|webp` and `application/pdf` come back as `encoding: base64`; text types (`text/*`
  except `text/html`, JSON, XML, YAML) as `encoding: text` (invalid UTF-8 becomes U+FFFD). Anything else is refused.
- Cap: the op's `jira_attachment_max_bytes` (an integer 1 to 10,485,760; default 1 MB = 1,048,576 bytes) for
  the attachment's listed size and its body; the issue JSON is always capped at 1 MB.
- Refusals (403 `rule: constraint`, no download): id not on the issue, issue answered under another key, type not
  served, listed size over the cap.
- Errors (`status: error` reply): bad key/id, auth or env not usable, upstream non-200 (including 3xx), body over
  the cap, unusable filename (empty, `.`, `..`), a download Content-Type outside the listed type's class (a png
  served as `application/octet-stream` fails; a download without a Content-Type is accepted). Project scope rests on the
  op's `key` pattern or a `jira_key_scope` constraint: the loader does not require one, so always pin it.
- Reply: `{"attachment": {id, filename, mimeType, size}, "encoding", "content"}`. Taint redaction still runs on
  the whole reply, so text that happens to contain a gateway secret is redacted.

**Jira Cloud and lookup by filename (EG0082).** `jira_attachment_api: cloud` (default `server`; any other value
fails loading) downloads `/rest/api/3/attachment/content/{id}?redirect=false` instead of `/secure/attachment/...`
(Cloud answers 200 with the bytes; without `redirect=false` it would 303 to its media host, which egw never
follows). The filename check (empty, `.`, `..`) applies only to server mode, where the name is in the URL. Both
fields fail loading on an op without `jira_attachment_content`.

ADF media nodes in `jira.comments` / `jira.issue` carry only a media UUID and an `alt` such as
`image-20261130-154625.png`; Jira's attachment list has no UUID, so the filename is the link. An op may declare a
`filename` param (give it a `maxlen`) next to or instead of `id`; when both are declared neither may be required,
and do not give `id` a pattern (an empty `id` would be refused before the handler, which checks `^[0-9]+$` itself).
A call passes exactly one of `id` or `filename` (an empty string counts as absent). `filename` must equal the
attachment's filename byte for byte (case-sensitive). Refusals (403 `rule: constraint`, no download): no attachment
with that name; several (the detail lists their ids: call again with `id`). An attachment id taken from Jira that is
not numeric is an error.

Saving the content to a file an agent can open: PowerShell 7 (`pwsh`), since Windows PowerShell 5.1's JSON
parser refuses replies over about 2 MB. Never print `$r` (the base64 can be 13 MB), and pick the output path
yourself rather than from the reply's filename:

```powershell
$h = @{ Authorization = "Bearer <token>" }
$b = @{ key = "PROJ-123"; filename = "image-20261130-154625.png" } | ConvertTo-Json -Compress
$r = Invoke-RestMethod -Uri "http://127.0.0.1:<port>/v1/workspaces/<ws>/op/jira.attachment_content" `
  -Method Post -Body $b -ContentType "application/json" -Headers $h -SkipHttpErrorCheck
if ($r.error) { throw "egw: $($r.error) $($r.detail)" }  # 403 refusal or status-error reply
$out = Join-Path $env:TEMP "jira-attachment.png"
[IO.File]::WriteAllBytes($out, [Convert]::FromBase64String($r.content))
```

A text attachment (`encoding: text`) is written with `[IO.File]::WriteAllText($out, $r.content)` instead.

## Slack file content (`slack_file_content`, EG0085)

`slack_file_content: true` sends the op to `internal/server/slack_file.go`: `files.info` by the `file` id, then the
file's `url_private` download (details: `docs/SLACK.md`). It serves the same classes as Jira attachment content:
images (png, jpeg, gif, webp) and PDF as `encoding: base64`, text as `encoding: text`; any other type is a 403
`rule: constraint` before download. `slack_file_max_bytes` sets the op's cap for the listed size and the body: a YAML
integer from 1 to 10485760 (default 1 MB); a string, float, out-of-range value, or the field on an op without
`slack_file_content`, fails loading naming the op. The `files.info` JSON keeps its own 1 MB limit. The save recipe
above works for its replies too (`$r.content`, `$r.encoding`).

## Parameter types & features

| Feature | Example | Notes |
|---------|---------|-------|
| `type: string` | JQL query, project ID | Must be a JSON string |
| `type: int` | `maxResults`, `per_page` | Must be a JSON number without a fraction; `"5"` (a string) is denied |
| `type: bool` | `remove_source_branch` | Must be JSON `true`/`false` |
| `type: enum` | `project`, `state` | A JSON string that must be one of `values:`, or, with `from: $workspace.<list>`, in that workspace policy list |
| `type: array` | `values` (gsheets rows) | Must be a JSON array; `max_items: N` caps its length; `rows: true` makes every item an array of scalar cells (at most `max_items` wide) |
| `type: float` | Numeric thresholds | No type check (`ValidateParams` has no case for it) |
| `type: object` | `fields` | A JSON object, rendered into `{{name}}` as raw JSON (place it unquoted in the body template). Absent keys are simply not sent, so optional fields need no empty-string placeholder |
| `type: list` | `labels`, jira.search `fields` | A JSON array, rendered into `{{name}}` as raw JSON (place it unquoted). No validation of its own, not even that it is an array: guard it with a constraint (e.g. `jira_fields`), or use `type: array` |
| `keys: [a, b]` | `[resolution]` | For `type: object`: every key the agent sends must be listed, otherwise the request is denied |
| `pattern: '^KEY-[0-9]+$'` | Issue key scoped to one project | For `type: string`: the value must match this Go regexp (anchor it with `^`/`$`) |
| `required: true` | `project_id` | Request fails if missing |
| `default: "value"` | `per_page: 100` | Used when param not provided |
| `max:` / `min:` | `maxResults: 50` | For `type: int` only; each applies only when non-zero |
| `maxlen:` | `text` | For `type: string` only; counts UTF-8 bytes |
| `values: [a, b]` | `state: [opened, closed]` | For `type: enum` only: must be one of the listed values |
| `from: $workspace.<list>` | `from: $workspace.gitlab_projects` | For `type: enum` only: the value must be in that policy list (`jira_projects`, `bitbucket_repos`, `gitlab_projects`, `github_repos`, `pg_allowed_tables`, `slack_channels`, `kibana_clusters`, `kibana_indices`, `clockify_projects`). An empty or unset list restricts nothing |
| `multi_segment: true` | Jenkins `job`, GitHub file `path` | Lets a raw `{param}` path value contain `/` (see "Parameter substitution") |

An unknown `type:` is not refused at load and gets no type check.

A parameter the operation does not declare is denied (`env`/`cluster` are always accepted). A missing or unknown
parameter is denied with rule `validation` and a detail naming the operation's parameters (`env` always among them),
so an agent's retry needs no guess: `unknown parameter: fields (valid: env, jql, maxResults, nextPageToken; required: jql)`.

## Constraints

Each entry under `constraints:` needs a `type` that is exactly one of the 11 types below (list:
`constraintTypes` in `internal/policy/constraint_types.go`):

| Type | Effect |
|------|--------|
| `jql_scope`, `jira_fields`, `jira_key_scope` | Enforced by `CheckConstraints` (sections below). |
| `env_scope` | `envs: [dev, stg]`: the `env` param must be exactly one of the listed names, else 403 `constraint` (section below). Required on a postgres `exec` op (EG0081). |
| `readonly` | Marker only; its check does nothing. |
| `allowed_tables` | Marker only; the postgres connector enforces the workspace's `pg_allowed_tables`. |
| `project_scope`, `repo_scope` | No effect. Their ops scope the param with a literal `enum`, which can drift from the workspace policy. |
| `max_rows`, `statement_timeout` | No effect. The postgres connector hard-codes 1000 rows and a 5000 ms timeout; YAML values are ignored. |
| `kibana_index_scope` | `indices: $workspace.kibana_indices` (the only accepted value; the op needs a `type: string` `index` param). Checks the `index` param, else its declared default; omitted with no default is refused. The value is split on commas, each element trimmed of space/tab; an empty element is refused, and each must be 1-255 bytes of `A-Z a-z 0-9 . _ - *`, not start with `-` or `_` (so `_all`, `-x`, `_cat` are refused), not be `.`, and hold no `..`. Each element must be covered, case-sensitively, by a `kibana_indices` glob (only `*` wild): every name it can match must match the glob, so `logstash-*` is refused when only `logstash-nth-stg*` is allowed; entry `*` covers all. An empty `kibana_indices` leaves the op unscoped (EG0021). |

Any other type is refused when the ops file loads: `operation <id>: unknown constraint type "<t>"` (matching is
exact, so `JQL_SCOPE` is refused), or `operation <id>: constraint has no type` when `type` is missing, null, empty
or not a string. So a typo in a deployed ops file stops the service from starting; `/admin/reload` returns 500
`ops reload failed: ...` and keeps the old ops; egw-desktop's pre-publish check shows the error. An op built in
code with an unknown or missing type is denied at request time (403, rule `constraint`, detail
`unknown constraint type "<t>" on <id>`).

### readonly
Marks an operation as read-only. Write operations must NOT have this constraint.

### env_scope
Limits the environments an op may run in, by name (EG0081). `envs` must be a non-empty list of non-empty names, else
the ops file fails to load. At request time the `env` param must equal one entry exactly (case-sensitive), else 403
`constraint` before any connection. The check reads the `env` param as sent: constraints run before defaults, so a
postgres `exec` op must declare `env` required without a default (load check). It limits by env name only: which
host a name points at is the workspace config, which is trusted.

```yaml
constraints:
  - type: env_scope
    envs: [dev, stg]
```

### postgres.exec
Runs one DELETE or UPDATE on a non-prod database (EG0081). Params: `env`, `db`, `sql` (required), `max_rows` (int,
default 100, 1..1000) and `preview` (bool). Any op with connector `postgres` whose id ends in `.exec` is this op.

- **Env limit**: an `env_scope` constraint is required at load, with no env whose lower-cased name starts with
  `prod`; a call on another env is 403 `constraint` and never connects.
- **Statement rules** (checked before the secret is read or a connection opened, 403 `constraint`): exactly one
  statement; DELETE or UPDATE with a WHERE clause; no WITH (top-level or nested), RETURNING, WHERE CURRENT OF or
  nested INSERT/UPDATE/DELETE/MERGE; no function on the postgres denied list; every table (target, USING, FROM,
  subqueries) inside `pg_allowed_tables`. An empty `pg_allowed_tables` refuses every statement. `WHERE true` passes:
  the row cap is the guard there.
- **Execution**: one read-write transaction with `SET LOCAL statement_timeout = 5000`; the statement is prepared
  (extended protocol, one command only). More rows changed than `max_rows`, with or without `preview`: rolled back,
  403 `constraint` naming the count and the cap. `preview: true`: rolled back, returns `{"affected": N,
  "committed": false}`. Otherwise committed, `{"affected": N, "committed": true}`. A timeout or other error returns
  the gateway error response; a commit error is "outcome not confirmed" (a lost connection may still have committed).
- **`preview` vs `?dry_run=true`**: dry_run checks params and constraints (including `env_scope`) only; it does not
  check the SQL or connect. `preview` runs the statement and rolls back.
- **Load check**: an exec op also needs an int `max_rows` param with `min` >= 1, `max` <= 1000 and a `default`.
- **Identifiers**: a quoted table or schema name that is not all lower case (`"Waves"`) is refused, since the
  allow-list match folds case.
- **Side effects**: the cap is checked after the statement ran, so a large change holds its locks until the rollback;
  `preview` rolls back the transaction, but non-transactional effects of triggers or functions (sequences, NOTIFY)
  stay.
- **Not counted or blocked**: rows changed by FK cascades, triggers, view rules or in child tables/partitions of an
  allowed parent are not in `affected` and not checked against the allow-list; user-defined functions in WHERE/SET
  are not blocked (only the denied list).
- **Audit**: the allow record keeps `sql`, `env`, `db`, `preview`, `max_rows` in params and adds `affected` and
  `committed` (false on any error, with the error text; a commit error means not confirmed); a refusal or cap
  breach is a deny record.
- **Approval**: the user's approval of the exact statement is the workspace's agent hook, not egw.
- The op may not have a `response` block (load check), so `affected`/`committed` are always returned.

### jql_scope
For Jira JQL operations. Rewrites the `jql` param to `(<jql>) AND project in (<jira_projects>)`, so a query cannot leave the workspace's `jira_projects` policy list. An empty or unset `jira_projects` (with no `projects` on the constraint) leaves the query unscoped. A missing or blank `jql` is denied.

A trailing `ORDER BY` is split off first and re-appended after the scope (JQL rejects it inside parentheses): `status = Open ORDER BY updated DESC` becomes `(status = Open) AND project in (A,B) ORDER BY updated DESC`. The clause may only list sort fields (`created`, `"Story Points" DESC`, `cf[10117] ASC`, comma-separated). Anything else after `ORDER BY`, and unbalanced parentheses or quotes anywhere in the JQL, are denied with rule `constraint` — a stray `)` would otherwise close the wrapper early and let an `OR (...)` branch escape the scope.

```yaml
constraints:
  - type: jql_scope
```

Workspace policy:
```yaml
policy:
  jira_projects:
    - MD
    - SW
    - Acme
```

For a second Jira whose projects differ from `jira_projects`, pin the scope in the operation with a literal list,
or name another policy list (`projects: $workspace.jira_projects`, `$workspace.bitbucket_repos` or
`$workspace.pg_allowed_tables`). An empty literal list denies the request rather than leaving it unscoped:
```yaml
constraints:
  - type: jql_scope
    projects: [DESK]
```

### jira_fields
For Jira searches. Lets the caller choose which fields Jira returns, from an allowlist. It checks only the `fields`
param: absent passes (the param's `default` is sent); present must be a non-empty JSON array of strings, each in
`allowed`. Refusals are rule `constraint`, with one of two details:
- `parameter fields must be a non-empty JSON array of field names (allowed: summary, status)` (null, a string, an
  object, `[]`, a non-string item);
- `field "*all" is not allowed (allowed: summary, status)` (the first item not listed; Jira's `*all`,
  `*navigable` and `-field` forms are refused unless listed literally).

```yaml
params:
  fields:
    type: list
    default: [summary, status]
body_template: |
  {"jql":"{{jql}}","maxResults":{{maxResults}},"fields":{{fields}}}
constraints:
  - type: jira_fields
    allowed: [summary, status, customfield_10333]
response:
  allow_fields:
    - issues[].fields.summary
    - issues[].fields.status
    - issues[].fields.customfield_10333
```

The ops file fails to load (`operation <id>: jira_fields ...`) when `allowed` is missing, empty, not a list or holds
a non-string; when the op does not declare `fields` as `type: list`; when `body_template` lacks `{{fields}}` (the
value would go out as a query param, unguarded); when `fields` has no `default` (an omitted `fields` would render
`"fields":,`, invalid JSON); or when the `default` is not a non-empty list of names from `allowed`. An op built in code with a bad `allowed` refuses every request that sends `fields`.
Response shaping is unchanged: every allowed field needs an `allow_fields` entry, or its value is stripped from the
reply even though Jira returned it.

### jira_key_scope
Scopes Jira issue keys and pinned project keys at dotted paths inside the params (first segment a declared param,
later segments object members, no array indexing). Denied with 403 `rule: constraint`, the detail naming the path.

```yaml
jira.create:
  params:
    fields: {type: object, required: true}
    update: {type: object, default: {}}
  body_template: '{"fields":{{fields}},"update":{{update}}}'
  constraints:
    - type: jira_key_scope
      projects: $workspace.jira_projects      # or a literal list [ACME, SUP]
      issue_keys: [fields.parent.key]
      project_keys: [fields.project.key]
      required: [fields.project.key]
      absent: [fields.issuelinks, update.issuelinks, update.parent, update.project]
```

- `projects` (required): `$workspace.jira_projects` or a non-empty literal list. An empty or unset workspace list
  leaves the project part unrestricted (as the worklog ops) while every shape, object, required and absent check
  still applies.
- `issue_keys`: a present value must be a string exactly matching `^[A-Z][A-Z0-9_]*-[0-9]+$` with its project in
  `projects`. An absent path passes.
- `project_keys`: a present value must equal one of `projects`. The object holding a pinned key (`fields.project`,
  `fields.parent`) must have `key` as its only member: `{id: ..}`, `{key: .., id: ..}`, a string or null is denied.
- `required`: paths that must be present (each must also be in `issue_keys` or `project_keys`). `absent`: paths that
  must not be present at all (any value, null included).
- Walking through a non-object (`update` a string) is a deny, never "absent". Defaults apply after constraints, so a
  first-segment param may only default to `{}`.
- Load errors (`operation <id>: ...`): `projects` missing, an empty literal list, an unknown `$workspace.` field, a
  path whose first segment is not a declared param (or an empty segment or `[`), a `required` path not in
  `issue_keys`/`project_keys`, an `absent` path also in another list, or a first-segment param whose `default` is
  anything but `{}`.

### precheck: jira_issue_link
An op-level field (not a constraint) for ops that act on an issue link by id, which carries no issue key itself.
Needs an http-rest op (no `slack_file_content`, no `multipart`), an `id` param with `pattern: '^[0-9]+$'` and a
`jira_key_scope` constraint (its `projects` scopes both ends). The gateway first GETs
`/rest/api/2/issueLink/{id}` through the same site, env, credential and proxy, then:

```yaml
jira.link_delete:
  connector: http-rest
  site: jira
  method: DELETE
  path: /rest/api/2/issueLink/{id}
  params:
    id: {type: string, required: true, pattern: '^[0-9]+$'}
  precheck: jira_issue_link
  constraints:
    - type: jira_key_scope
      projects: $workspace.jira_projects
```

| GET outcome | Result |
|-------------|--------|
| 2xx, `inwardIssue.key` and `outwardIssue.key` both in scope | the op's request is sent; its status and body are returned (a DELETE 404 included) |
| 2xx, either key out of scope, missing or not a string; body not a JSON object | 403 `constraint`, audit deny, op request not sent |
| status below 200 or 300-399 (redirects are not followed) | 403 `constraint`, op request not sent |
| status >= 400 | that status and body returned, op request not sent |
| transport error | the usual upstream error response, op request not sent |

The GET uses the environment the op resolves (`env`, else `cluster`, else `default_env`), so both requests always hit
the same one. A 403 detail names which end failed but never echoes the upstream issue key. Dry-run does not run the
precheck (it never calls upstream).

Load errors (`operation <id>: ...`): an unknown `precheck` name; `id` not declared as a required `type: string` with
`pattern: '^[0-9]+$'`; no `jira_key_scope` constraint; a connector other than http-rest, or `multipart` /
`slack_file_content` set.

### precheck: gitlab_own_note
An op-level field for ops that act on one GitLab MR note by id and may touch only the token user's own notes
(EG0083; GitLab itself lets a Maintainer edit anyone's note). Needs an http-rest op (no `slack_file_content`,
`multipart` or `jira_attachment_content`) with `project_id` (required string), `mr_iid` (required int) and `note_id`
(required string, `pattern: '^[0-9]+$'`), and its `path` must be exactly
`/projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}`, so the note checked is the note the op
acts on; the method is not checked. The gateway first GETs
`/projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}`, then, only if that passes, `/user`, both
through the same site, env, credential and proxy, then:

```yaml
gitlab.mr_note_update:
  connector: http-rest
  site: gitlab
  method: PUT
  path: /projects/{project_id|urlencode}/merge_requests/{mr_iid}/notes/{note_id}
  params:
    project_id: {type: string, required: true}
    mr_iid: {type: int, required: true}
    note_id: {type: string, required: true, pattern: '^[0-9]+$'}
    body: {type: string, required: true}
  body_template: |
    {"body": "{{body}}"}
  precheck: gitlab_own_note
```

| GET outcome (note, then `/user`) | Result |
|-------------|--------|
| both 2xx JSON objects; note `id` equals `note_id`, `system` absent or `false`, `author.id` equals the `/user` `id` | the op's request is sent; its status and body are returned |
| note by another user, a system note, another note id, an id that is not a plain positive integer literal (`"7"`, `7.0`, `7e0`, `-7`, `null`, missing), a body that is not one JSON object (array, invalid, trailing data) | 403 `constraint`, audit deny, op request not sent |
| status below 200 or 300-399 (redirects are not followed) | 403 `constraint`, op request not sent |
| status >= 400 (GitLab answers 404 for a note on another MR) | that status and body returned, op request not sent |
| transport error | the usual upstream error response, op request not sent |

Ids are compared as the exact digits GitLab sent (decoded with `UseNumber`), so ids above 2^53 compare exactly; any
other literal form of the same number is refused, fail closed. The GET uses the environment the op resolves (`env`,
else `cluster`, else `default_env`). A 403 detail names the note id but never the author or any `/user` field.
Dry-run does not run the precheck (it never calls upstream). This guards whose note may be edited; asking the user
to approve the exact text is the workspace's own agent hook, not egw.

Load errors (`operation <id>: precheck gitlab_own_note needs ...`): a connector other than http-rest, or
`slack_file_content` / `multipart` / `jira_attachment_content` set; `project_id`, `mr_iid` or `note_id` missing or not
of the type, required flag and pattern above; any other `path`.

### Tunnels (not a constraint type)
A required VPN/tunnel is checked before executing via `requires_tunnel` in the environment config, not in the
operation definition; `type: tunnel` under `constraints:` is refused at load.

## Environment selection

A request targets the environment named by `env` (or `cluster`, or an op param default), else the site's
`default_env`, else the site's only environment. A site with several environments and no `default_env` denies
an env-less request with `missing required parameter: env`; an unknown name is denied too. egw never guesses.
Two connectors differ: a `postgres` op reads `env` (and `db`) only, so both must be sent or defaulted in the op
(`default_env` and the single-environment fallback are not used), and a `teleport` op without `env` covers every
cluster. Give a multi-environment site a default (checked at config load):
```yaml
sites:
  jira:
    default_env: prod      # never a VPN-only env
    environments:
      prod: { ... }
      corpo: { ... }
```

## Response field filtering

The `allow_fields` list in an operation definition restricts which fields are returned from upstream. Supports nested dot-notation and array wildcards:

```yaml
response:
  allow_fields:
    - hits.total
    - hits.hits[]._source.@timestamp
    - hits.hits[]._source.message
    - hits.hits[]._source.level
```

Fields not listed are stripped from the response before returning to the agent. This is `shapeResponse` in `internal/server/server.go`, applied for every connector (`.ai/CONNECTORS.md` "Response shaping"): JSON unmarshal → `ResponseShaper.Shape()` → re-marshal. Non-JSON responses and upstream errors (status 400 or above) pass through unchanged, so an error body is not filtered. The service log's `body_preview` is taken before the filter (`.ai/DEVELOPMENT.md` "Logging").

A listed path whose upstream field is present but empty or null stays in the response: an empty array projects to `[]` (`fields.fixVersions[].name` gives `"fixVersions": []`) and a null parent projects to `null` (`fields.customfield_10340.value` gives `"customfield_10340": null`). A path the upstream never sent is omitted.

## Complete operation reference

### Jira write ops in `config.example/operations.yaml` (EG0014)
Writes take Jira's own `fields` / `update` objects verbatim; `jira_key_scope` pins the keys inside them. The
globex/acme tables below describe their own (older) op files, which are unchanged.

| Operation | Request | Params | Scope |
|-----------|---------|--------|-------|
| jira.create | POST `/rest/api/2/issue` (**write**) | `fields` (object, required), `update` (object, default `{}`) | `fields.project.key` required and in `jira_projects`; `fields.parent.key` in scope; `fields.issuelinks`, `update.issuelinks`, `update.parent`, `update.project` refused |
| jira.edit | PUT `/rest/api/3/issue/{key}` (**write**) | `key`, `fields`, `update` (objects, default `{}`) | `key` and `fields.parent.key` in scope; same refused paths plus `fields.project` |
| jira.link | POST `/rest/api/2/issueLink` (**write**) | `type` (link type name), `inward`, `outward` (issue keys) | both keys in scope |
| jira.link_delete | DELETE `/rest/api/2/issueLink/{id}` (**write**) | `id` (`^[0-9]+$`) | `precheck: jira_issue_link`: both ends of the link in scope |
| jira.versions | GET `/rest/api/3/project/{project}/versions` | `project` (enum from `jira_projects`) | returns id, name, released, archived, releaseDate |
| jira.editmeta | GET `/rest/api/3/issue/{key}/editmeta` | `key` | `key` in scope |
| jira.attachment_content | `jira_attachment_content` handler, Cloud (EG0082) | `key`, and `id` or `filename` (a media node's `alt`) | `key` in scope; 10 MB cap; see Jira attachment content |
| jira.attachments | GET `/rest/api/3/issue/{key}?fields=attachment` (read-only) | `key` | `key` in scope; returns `key` and `fields.attachment[]` with `id`, `filename`, `size`, `mimeType`, `created` (no download URL); feed `id` to jira.attachment_content |
| jira.issue | GET `/rest/api/3/issue/{key}` | `key` | `key` in scope; returns `key`, numeric `id`, summary, status, type, parent key, fixVersions names |
| jira.convert_subtask | connector `jira-move` (**write**, below) | `key` (sub-task), `parent` (epic) | both keys in scope; same project; type checks |

Create uses API v2, so its `description` is a wiki-markup string; edit uses API v3, so its `description` is an ADF
document. Example: `jira.edit` with `{"key":"ACME-1","update":{"fixVersions":[{"add":{"name":"9.21.0"}}]}}`.

Only the paths listed in the Scope column are checked. Any other content of `fields` / `update` passes through as
is, including custom fields that hold an issue key (Epic Link, Parent Link), `fields.subtasks` and version or
issue-type ids; Jira's own permissions are the only guard there (accepted residual risk of pinning keys, not
field names). The `jira.create` / `jira.edit` rows in the globex/acme tables below describe their own op files.

### outlook.* (connector `outlook-calendar`, EG0094)
Three ops on an `outlook` site (Microsoft Graph, bearer + `oauth`): `outlook.calendars` (list), `outlook.event_create`
(idempotent per calendar on `key`) and `outlook.event_delete` (by `key`, only events egw created). The action is
`path`; `checkOutlookCalendar` refuses an unknown action, a create or delete without a required patterned `key`, and
a delete declaring any param beyond `env`, `calendar_id`, `calendar_name`, `key`. Params, replies and the sign-in:
`docs/OUTLOOK_CALENDAR.md`.

### jira.convert_subtask (connector `jira-move`, EG0080)
Jira Cloud refuses an edit of a sub-task's `issuetype` to a standard type (400 "The issue type selected is
invalid"); only the bulk move API converts it. The op does the whole conversion in one call, on the `jira` site's
default env only (no Tempo site needed); design `docs/design/EG0080-jira-convert-subtask.md`.

1. Scope: the op's `jira_key_scope` (`issue_keys: [key, parent]`) refuses out-of-scope keys (403 `constraint`), the
   params' issue-key pattern malformed ones (403 `validation`); the loader refuses a `jira-move` op without both.
2. Reads `key` (type, project, status, fixVersions, parent) and `parent` (type, project). Refused with 403
   `constraint`, before any write: the parent is not in the key's project (a move to another project would change
   the key), the key's type is not a sub-task, the parent's type is not hierarchy level 1 (epic).
3. Reads `GET /rest/api/3/project/{project}?expand=issueTypes` for the standard (`subtask:false`) type named `Task`.
4. `POST /rest/api/3/bulk/issues/move` with `{"sendBulkNotification":true,"targetToSourcesMapping":{"<project>,<Task
   id>,<parent numeric id>":{"inferClassificationDefaults":true,"inferFieldDefaults":true,"inferStatusDefaults":true,
   "inferSubtaskTypeDefault":true,"issueIdsOrKeys":["<key>"]}}}`. Needs Jira's global Bulk change and the project's
   Move issues permission for the gateway's credential.
   `sendBulkNotification` is true: turning the notification off needs Jira admin rights (403 otherwise).
5. Polls `GET /rest/api/3/bulk/queue/{taskId}` at once, then every 1 s, for up to 60 s. Success: `COMPLETE` with no
   `failedAccessibleIssues` and `invalidOrInaccessibleIssueCount` 0. Then re-reads the issue: it must be the Task
   type under `parent`.
6. Answer: `key`, `id`, `issue_type` {`id`,`name`}, `parent_key`, `status_before`, `status_after` (a workflow
   without the old status may remap it), `fix_versions`, `task_id`.

Every other failure (a read 4xx, no Task type, move 400, empty taskId, poll error, a FAILED / CANCELLED /
CANCEL_REQUESTED / DEAD / unknown status, failed issues, the 60 s limit, a re-read that is not the target) is the
gateway's `{"status":"error"}` body naming the cause, with the taskId and last bulk status once a task exists. At
the limit the move may still finish: check the issue in Jira before retrying.

### Globex Workspace (operations.globex.yaml)

| Operation | Connector | Site | Description |
|-----------|-----------|------|-------------|
| jira.issue | http-rest | jira | Get issue details |
| jira.comments | http-rest | jira | Get issue comments |
| jira.search | http-rest | jira | JQL search (scoped to MD/SW) |
| jira.comment | http-rest | jira | Add comment to issue |
| jira.assign | http-rest | jira | Assign issue |
| jira.transitions | http-rest | jira | Get available transitions |
| jira.status_history | http-rest | jira | Get status change history |
| jira.status | http-rest | jira | Transition issue status (**write**; `transition_id` from jira.transitions, not a name) |
| jira.me | http-rest | jira | Get current user |
| jira.create | http-rest | jira | Create issue |
| jira.edit | http-rest | jira | Edit issue fields (**write**) |
| confluence.search | http-rest | confluence | CQL search |
| confluence.page | http-rest | confluence | Get page (body.storage) |
| confluence.comments | http-rest | confluence | Get page comments |
| confluence.me | http-rest | confluence | Get current user |
| confluence.edit | http-rest | confluence | Update page (**write**) |
| confluence.export | http-rest | confluence | Export page as rendered HTML |
| mcp.tools | mcp | mcp | List Atlassian Rovo MCP tools |
| mcp.call | mcp | mcp | Invoke a Rovo MCP tool |
| bitbucket.pr | http-rest | bitbucket | Get pull request |
| bitbucket.diff | http-rest | bitbucket | Get PR diff |
| bitbucket.comments | http-rest | bitbucket | Get PR comments |
| bitbucket.commits | http-rest | bitbucket | List commits |
| bitbucket.branches | http-rest | bitbucket | List branches |
| bitbucket.create_pr | http-rest | bitbucket | Create PR |
| bitbucket.pr_by_branch | http-rest | bitbucket | Find PR by branch |
| bitbucket.update_pr | http-rest | bitbucket | Update PR |
| kibana.login | http-rest | kibana | Get ES API key |
| kibana.search | http-rest | kibana | Search logs |
| clockify.workspace | http-rest | clockify | Get workspaces |
| clockify.projects | http-rest | clockify | Get projects |
| clockify.user | http-rest | clockify | Get user |
| clockify.entries | http-rest | clockify | List time entries |
| clockify.today | http-rest | clockify | Today's entries |
| clockify.active | http-rest | clockify | Active timer |
| clockify.add | http-rest | clockify | Add time entry |
| postgres.query | postgres | postgres | Run SELECT |
| postgres.tables | postgres | postgres | List tables |
| postgres.schema | postgres | postgres | Get table schema |
| wireguard.status | local-service | wireguard | Check tunnel |
| wireguard.test | local-service | wireguard | TCP test |

### Acme Workspace (operations.acme.yaml)

| Operation | Connector | Site | Description |
|-----------|-----------|------|-------------|
| jira.issue | http-rest | jira | Get issue details |
| jira.comments | http-rest | jira | Get issue comments |
| jira.search | http-rest | jira | JQL search (scoped to Acme/SUP/OPS) |
| jira.status | http-rest | jira | Transition status (**write**; `transition_id` from jira.transitions, HTTP 204 = ok via `upstream_status`) |
| jira.transitions | http-rest | jira | Get transitions |
| jira.me | http-rest | jira | Get current user |
| jira.edit | http-rest | jira | Edit issue fields (**write**) |
| jira.worklog_report | jira-worklog | jira | Your worklogs for a day/week/month with week and month counters vs the Polish norm (`docs/WORKLOG.md`) |
| jira.worklog_issue | jira-worklog | jira | Hours spent on one issue: estimate, by author, yours, every worklog |
| jira.worklog_add | jira-worklog | jira | Log time on `key` or a mapped `activity` (**write**) |
| jira.worklog_update | jira-worklog | jira | Change one of your worklogs (**write**) |
| jira.worklog_delete | jira-worklog | jira | Delete one of your worklogs (**write**) |
| jira.worklog_activities | jira-worklog | jira | Activity → issue map for non-ticket work |
| jira.worklog_activity_set / _remove | jira-worklog | jira | Change the activity map (**write**) |
| confluence.search | http-rest | confluence | CQL search |
| confluence.page | http-rest | confluence | Get page (body.storage) |
| confluence.comments | http-rest | confluence | Get page comments |
| confluence.me | http-rest | confluence | Get current user |
| confluence.edit | http-rest | confluence | Update page (**write**) |
| confluence.export | http-rest | confluence | Export page as rendered HTML |
| mcp.tools | mcp | mcp | List Atlassian Rovo MCP tools (JSON-RPC `tools/list`) |
| mcp.call | mcp | mcp | Invoke a Rovo MCP tool (`tools/call`). Read-only: `tool` is an enum of `getContentFormatGuide`, `getTeamworkGraphContext`, `getTeamworkGraphObject`; a write tool such as `addTeamworkGraphContext` (or any tool not listed) is refused 403 `rule:"validation"` before Rovo is called. A new Rovo tool needs a YAML line and a deploy (EG0075) |
| gitlab.mr | http-rest | gitlab | Get merge request — **metadata only** (no diff); dates `created_at`, `updated_at`, `merged_at` (null until merged) |
| gitlab.mr_changes | http-rest | gitlab | Get MR **diff**: changed files + unified diff (the code). Use this, not `gitlab.mr`, when you need the changes. |
| gitlab.mr_comments | http-rest | gitlab | MR comments as flat notes: `project_id`, `mr_iid` (int), `per_page` (int, default 100, max 100), `page` (int, 1-based, default 1; a page shorter than `per_page` is the last); returns `id`, `body`, `author.username`, `created_at`. The reply is a JSON array, so it arrives as text in `upstream_body` (EG0121) |
| gitlab.mr_discussions | http-rest | gitlab | MR threads: `project_id`, `mr_iid` (int), `per_page` (int, default 100, max 100), `page` (int, 1-based, default 1; a page shorter than `per_page` is the last); returns `id` and per note `notes[].id`, `body`, `author.username`, `created_at`, `system`, `resolvable`, `resolved`, `position.new_path`, `position.new_line`. The reply is a JSON array, so it arrives as text in `upstream_body` (EG0120) |
| gitlab.mr_update | http-rest | gitlab | Replace an MR's description (**write**) |
| gitlab.mr_create | http-rest | gitlab | Open an MR for a pushed branch: `project_id`, `source_branch`, `target_branch`, `title`, `remove_source_branch` (bool, default true); no description (**write**, 201) |
| gitlab.mr_note | http-rest | gitlab | Reply on an existing MR thread: `project_id`, `mr_iid` (int), `discussion_id` (from `gitlab.mr_discussions`), `body` (**write**, 201) |
| gitlab.mr_note_create | http-rest | gitlab | Post a general MR note (Overview tab, no diff position, not a reply): `project_id`, `mr_iid` (int), `body`; returns `id`, `body`, `author.username`, `created_at`, `noteable_iid`, `resolvable`, `resolved` (**write**, 201) |
| gitlab.mr_note_update | http-rest | gitlab | Edit the body of one MR note: `project_id`, `mr_iid` (int), `note_id` (digits, string; from `gitlab.mr_discussions`), `body`; `precheck: gitlab_own_note`, so only a note written by the token's own user (else 403 `constraint`); returns the same fields as `gitlab.mr_note` (**write**, 200). The agent-side posting guard (user approves the exact text) is the workspace's own hook |
| gitlab.mr_note_awards | http-rest | gitlab | Emoji reactions on one MR note: `project_id`, `mr_iid` (int), `note_id` (digits, string; from `gitlab.mr_discussions`); returns `name`, `user.username` |
| gitlab.mr_note_award | http-rest | gitlab | Award thumbsup to one MR note: `project_id`, `mr_iid` (int), `note_id` (digits, string), `name` (enum `thumbsup`, default); GitLab's reply passes through, so check `gitlab.mr_note_awards` first to skip a duplicate by the same user (**write**) |
| gitlab.mr_discussion_resolve | http-rest | gitlab | Resolve or unresolve a whole MR thread: `project_id`, `mr_iid` (int), `discussion_id` (40-hex), `resolved` (bool) (**write**); returns `id`, `notes[].resolved` |
| gitlab.commits | http-rest | gitlab | List commits |
| gitlab.branches | http-rest | gitlab | List branches |
| gitlab.projects | http-rest | gitlab | List/search projects |
| gitlab.whoami | http-rest | gitlab | Get current user |
| corpjira.attachment_content | http-rest | corpjira | Content of one attachment of an issue in the pinned project: `key`, `id` (from `corpjira.attachments`); images/PDF base64, text as text, 1 MB cap (live workspace only, gitignored; see Jira attachment content; details in `.ai/LOCAL.md`) |
| jenkins.jobs | http-rest | jenkins | List jobs/folders (`env`: dev/staging) |
| jenkins.job | http-rest | jenkins | Get job status + recent builds (+ child jobs for folders) |
| jenkins.build | http-rest | jenkins | Get build result/duration/culprits |
| jenkins.test_report | http-rest | jenkins | JUnit report of one build (404 when none published). Default: counts only; cases on request, e.g. `tree=failCount,suites[name,cases[className,name,status,errorDetails]{0,20}]` (`{0,N}` caps cases per suite; no status filter; `errorStack` allowed) |
| jenkins.console | http-rest | jenkins | Get build console log (plain text) |
| jenkins.build_trigger | http-rest | jenkins | Start a build (**write**) |
| jenkins.build_with_params | http-rest | jenkins | Start a parameterized build (**write**). `PUBLISH` is an enum of only `false` (a build never publishes). The acme develop regression job's `*ContainerImageTag` params (stage `Set versions` of automated-tests `JenkinsfileRegression`) are declared one by one as optional strings, no default, pattern `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$` (Docker tag); an omitted tag is not sent, and Jenkins then starts the build with that tag **empty**: the job's Active Choices default (the latest tag) is computed only in the web form, not for `buildWithParameters` (builds 771/772, 2026-11-16). Pass every tag the run needs. A new tag param needs a YAML line |
| kibana.login | http-rest | kibana | Get ES API key |
| kibana.search | http-rest | kibana | Search logs |
| postgres.query | postgres | postgres | Run SELECT (read-only enforced) |
| postgres.tables | postgres | postgres | List tables |
| postgres.schema | postgres | postgres | Get table schema |
| postgres.exec | postgres | postgres | One DELETE/UPDATE with WHERE on dev/stg (`env_scope`), row cap `max_rows` (default 100, max 1000), `preview` rolls back (**write**; section "postgres.exec") |
| slack.auth_test | http-rest | slack | Slack identity check |
| slack.channels | http-rest | slack | List channels |
| slack.messages | http-rest | slack | Read channel messages (top-level only) |
| slack.replies | http-rest | slack | Read a message's thread replies |
| slack.file | http-rest | slack | Slack file metadata + short preview (`files.info`, by file id `F…`) |
| slack.file_content | http-rest | slack | Content of a Slack file by id (fetches `url_private` on files.slack.com): text as text, images and PDF as base64; cap `slack_file_max_bytes`, default 1 MB; op flag `slack_file_content` (EG0085) |
| slack.send | http-rest | slack | Post a message (**write**) |

### precheck: command
A generic op-level precheck for any connector: the gateway runs an external executable before the op's request
(after validation, constraints, defaults and the env/tunnel checks; dry-run skips it). The gateway knows nothing about
what the command checks.

```yaml
jira.status:
  precheck: command
  precheck_command:
    exe: C:/tools/gate.exe     # absolute path (checked at load; existence is not)
    args: [--flag]             # optional, no shell is involved
    timeout: 30s               # optional Go duration, 1s..120s, default 30s
```

Stdin is one JSON object: `{"workspace":"<ws>","op":"<op id>","env":"<resolved env or empty>","params":{...}}`
(the agent's validated params; no secrets are passed). Stdout and stderr are each capped at 64 KB.

| Outcome | Result |
|---------|--------|
| exit 0 | the op's request is sent |
| exit 1 | 403 `constraint`; detail is the first stdout line (max 500 chars) or `denied by precheck command` |
| any other exit, timeout, start error | 403 `constraint`, `precheck command failed: <reason>`; stderr is never echoed (fail closed) |

Load errors: `precheck: command` without `precheck_command`, a missing or relative `exe`, a `timeout` outside
1s..120s, or `precheck_command` without `precheck: command`.

Security: the command runs as the gateway's service account (LocalSystem), so `exe` and any script it runs must not be
writable by non-admins.
