# Pitfalls & Known Issues

## Critical bugs we've fixed

### `{param|urlencode}` path template not resolved (fixed 2026-07-09)

**Location**: `internal/server/server.go`, `executeHttpConnector()` function

**Symptom**: All GitLab operations using `{project_id|urlencode}` in their path (`gitlab.branches`, `gitlab.mr`, `gitlab.commits`, `gitlab.mr_comments`) returned 404 for every project — even public ones.

**Root cause**: The path template replacement loop iterated over `params` keys (e.g., `project_id`), checked if the key had `|urlencode` suffix (it never does — params are plain names), then replaced `{project_id}` in the path. But the template contained `{project_id|urlencode}`, not `{project_id}`, so the replacement was a no-op. The literal string `{project_id|urlencode}` was sent as the project name to GitLab.

**Fix**: Added a check before the standard replacement that looks for `{key|urlencode}` in the path template, URL-encodes the value, and replaces the full template placeholder.

### Query parameters never appended to GET URLs (fixed 2026-07-09)

**Location**: `internal/server/server.go`, `executeHttpConnector()` function

**Symptom**: `gitlab.projects` ignored `membership=true` and `per_page` parameters. The gateway built `baseURL + path` but never appended query string parameters from the `params` map.

**Root cause**: After path template replacement, params like `membership`, `per_page`, `search` existed in the params map but were never converted to URL query parameters.

**Fix**: After path replacement, scan all params that weren't consumed by path templates (excluding `env`/`cluster` routing params), build `url.Values`, and append to the URL.

### Secret empty check was a compile error (fixed 2026-07-09)

**Location**: `internal/secrets/resolver.go`, `checkEmpty()` and its call site

**Symptom**: Build failed with `assignment mismatch: 1 variable but checkEmpty returns 2 values`.

**Root cause**: `checkEmpty()` was defined as `func(secret []byte) ([]byte, error)` but called as `if err := checkEmpty(secret)` — discarding the first return value.

**Fix**: Changed call site to `if _, err := checkEmpty(secret)`.

### `len <= 1` empty detection (fixed 2026-07-09)

The resolver now treats `len(secret) <= 1` as "secret not set". This catches both empty strings and single-null-byte secrets that result from incomplete admin API writes.

### Old Go type assertion on concrete type (fixed 2026-07-09)

**Location**: `internal/redact/hook.go`, `getNestedValue()`

**Symptom**: Build failed with `invalid operation: current (variable of type map[string]interface{}) is not an interface` on Go <1.18.

**Root cause**: `current` was declared as `map[string]interface{}` then passed to `current.(map[string]interface{})` — a type assertion on a concrete type.

**Fix**: Changed `current := data` to `var current interface{} = data` so the type assertion works.

### Response shaper collapsed `field[].sub` to the first array element (fixed 2026-07-10)

**Location**: `internal/redact/hook.go`, `ResponseShaper`

**Symptom**: Any operation whose `response.allow_fields` used the `[]` marker returned only the **first** array element — `jira.search` one issue, `kibana.search` one hit, `slack.channels`/`slack.messages` one item — regardless of `limit`.

**Root cause**: `splitPath` discarded the `[]` marker, so `channels[].id` parsed identically to `channels.id`. `getNestedValue` then walked into the array and returned the *first* element's field; `setNestedValue` wrote a single object.

**Fix**: `splitPath` now preserves `[]` as a segment; a recursive `project` maps the remaining path over every array element (index-aligned) and `deepMerge` collects multiple `allow_fields` onto the same elements. Covered by `internal/redact/hook_test.go`. Numeric indices (`[0]`) remain unsupported (no operation uses them).

### `allow_fields` ignored for top-level array responses (fixed 2026-10-15)

**Location**: `internal/server/server.go`, `shapeResponse()`

**Symptom**: List endpoints (`gitlab.projects`, any GitLab `/merge_requests` or `/discussions` list) returned every upstream field despite `allow_fields`.

**Root cause**: `shapeResponse` unmarshalled only into `map[string]interface{}`; an array body failed that and passed through unshaped.

**Fix**: arrays are now shaped element by element (covered by `shape_response_test.go`). The envelope is unchanged: a non-object body is still returned as a string in `upstream_body`, which callers must parse.

## Design gotchas

### `env` and `cluster` params are routing-only

The `env` param selects which environment from a site's configuration to use (base_url, auth, proxy, etc.). It is NOT sent upstream. Same for `cluster` (used in Globex Kibana). Guard against accidentally using these as upstream parameters.

### Token SHAs must match config exactly

The config stores `token_sha256` (SHA256 hex digest). If a token is regenerated, the SHA must be recomputed and the config updated. The deploy script must NOT patch SHAs — config is the source of truth.

### Credential Manager: per-SYSTEM, not per-user

Secrets are stored under `egw/<workspace>/<name>` in the SYSTEM account's Windows Credential Manager (the service runs as LocalSystem). Setting secrets via `egw-admin.exe` POSTs to the gateway's admin API, which writes to the SYSTEM store. Direct `cmdkey` or per-user vault operations won't affect the gateway.

### Admin API auth is fail-closed

`authenticateAdmin()` accepts a Bearer token whose SHA-256 equals `config.admin_token_sha256`, or one equal to the machine token file (`internal/admintoken`, readable by Administrators and SYSTEM only). With neither configured, or with no token sent, every `/admin/*` call is `401`. There is no unauthenticated mode (an earlier version bypassed auth when the field was unset). Details: `.ai/SECRETS.md` "Admin API authentication".

### Cross-tenant isolation checks against workspace name, not site name

`ResolveWithWorkspaceCheck(wsName, secretName, workspace)` compares the secret reference's workspace prefix (e.g. `acme` in `secret://acme/gitlab`) against the request's workspace name (the `:workspace` URL segment). If they don't match, resolution fails. The third argument must be the workspace name string, not `ws.Site`.

### Config hot-reload replaces in-memory state atomically

`POST /admin/reload` loads config and ops from disk, validates both and their fit (`CheckConfigOps`), then swaps one `s.state` (`atomic.Pointer[runtimeState]`, config and registry together). If a load or the fit check fails, the running state is unchanged. Reads go through `s.cfg()` and `s.registry()`, which call `s.state.Load()`.

### Empty base_url now returns a clear error at request time

Before, an unset `base_url` silently caused the upstream URL to be malformed (e.g. just `/path`). Now `executeHttpConnector` checks both `baseURL == ""` and `baseURL == "-"` and returns a descriptive error mentioning the environment name.

### Response shaping is now wired

`op.Response.AllowFields` is no longer a no-op. After receiving the upstream JSON response, the gateway unmarshals, applies `ResponseShaper.Shape()` to keep only allowed fields, and re-marshals. Non-JSON responses pass through unchanged.

### Windows service restart requires Admin

`Restart-Service`, `Stop-Service`, `Start-Service` all require Administrator privileges. The gateway processes run as LocalSystem. Deployment scripts must be run elevated.

### PowerShell 5.1 UTF-8 corruption

JSON config files must stay valid UTF-8. The PowerShell 5.1 encoding rule itself is the global core rule "Windows PowerShell 5.1 corrupts UTF-8".

### Jira API version: search needs /rest/api/3/

Jira Cloud removed `/rest/api/2/search`; search uses `/rest/api/3/search/jql`. v2 is still used on purpose in the example ops for issue create (`/rest/api/2/issue`, wiki-markup description) and issue links (`/rest/api/2/issueLink`), and by the gateway itself for the link precheck and the attachment list (`jira_attachment.go`).

### GitLab project ID encoding

GitLab API requires URL-encoded project paths: `group/project` → `group%2Fproject`. The `{project_id|urlencode}` template handle is the correct way — don't pre-encode values in params.

### PostgreSQL SQL guard parses to an AST

The read guard in `postgres/connector.go` (`validateQueryAST`) parses the SQL with `github.com/pgplex/pgparser` and accepts only `SELECT` (and `EXPLAIN` of one); the query then runs in a `READ ONLY` transaction. With `pg_allowed_tables` set, `walk.go` checks every table reference and a function deny-list. The one write path is `postgres.exec` (`exec.go`, EG0081). An earlier version used a keyword regex.

### Shared rule files are hard links into the kit

`.ai/shared/rules/*.md` in the main checkout are hard links into `C:/dev/shared/claude-shared/ai/rules/`, shared by many repos. While linked, a kit edit shows up here at once as uncommitted changes, and a rule sync just commits that text. Observed when delivering EG0087 (2026-12-07):
- `git merge --no-ff` was refused ("local changes would be overwritten") because the main checkout already had the kit text as edits, even though the content was identical. The merge was then built without touching the working tree: `git merge-tree --write-tree master <branch>`, then `git commit-tree <tree> -p master -p <branch>`, `git update-ref refs/heads/master`, and `git reset -q`.
- After delivery, both `todo.md` and `review-lanes.md` had a link count of 1, so their links were broken. **The refused `git merge` broke them.** It aborts, but it still replaces the file with a new inode and link count 1, whether or not the file was staged first. This was observed on Windows with git 2.52.0.windows.1. It matches the shared rule (TD0293): any merge, checkout or editor save that rewrites the file breaks its link.
- Evidence, from a scratch-repo replay of the delivery (a file hard-linked to an outside "kit" file): the link count went from 2 to 1 at the refused merge. That happened both with this machine's default `core.autocrlf true` (from the Program Files gitconfig) and with `core.autocrlf false`. With the merge skipped, the count stayed at 2 through the plumbing route, a later commit (as `todo done` makes), `git worktree remove` and `git branch -d`.

So to deliver a rule sync, skip `git merge` and go straight to the plumbing route above; it keeps the links.

Check after every delivery that touches these files: `fsutil hardlink list <repo>\.ai\shared\rules\todo.md` (and `review-lanes.md`, `core.md`) should list many repos, not one. To fix, confirm the content matches the kit byte for byte (`cmp`). Then delete the repo copy and re-link it with `New-Item -ItemType HardLink -Path <repo file> -Target C:\dev\shared\claude-shared\ai\rules\<file>`. Git shows no change, because the content is identical.

## Stalled / incomplete features

- **Postgres through Teleport**: not implemented. `proxy_host`/`proxy_port` replace the host and port of a postgres env; `teleport_app` tunnels are http-rest only
- **No rate limiting**
- **form-session** (CodiMD) is wired through `executeHttpConnector` (EG0042) but proven against httptest only; CodiMD's real login responses (cookie, 302 target, re-login signal) are unverified
- **Response shaping array paths**: wildcard `[]` now projects across all elements (fixed 2026-07-10); numeric indices (`[0]`) are still unsupported
- **Hotmail/Outlook OAuth2**: Removed from the affected workspace (2026-07-16) because consumer Outlook accounts require XOAUTH2 for both IMAP and SMTP (go-imap `Login()` and net/smtp `PlainAuth` are rejected). XOAUTH2 is supported since EG0039: `auth.type: oauth2` on the email site, setup in [docs/HOTMAIL.md](../docs/HOTMAIL.md).

## YAML content issues (2026-07-16)

### Trailing whitespace breaks YAML parsing

A `config.<ws>.yaml` failed with `"line <N>: did not find expected key"` after edits that left trailing spaces on certain lines. Go's `yaml.v3` parser is strict about trailing whitespace. Fix: trim all trailing spaces before saving.

### `@` in YAML values must be quoted

Field names like `@microsoft.graph.downloadUrl` in `response.allow_fields` need quoting (`"@microsoft.graph.downloadUrl"`). `@` is a reserved YAML directive character and causes `"found character that cannot start any token"`.

## Session pitfalls (2026-07-16)

### Email dispatch: ops named `gmail.search`, not `email.search`

Operations are named `<site>.<action>` (e.g. `gmail.list_mailboxes`, `hotmail.read`). The email dispatch used `switch op.ID` with exact strings like `case "email.list_mailboxes":`. Since `op.ID` is `gmail.list_mailboxes` or `hotmail.list_mailboxes`, all email ops hit the `default:` case returning `"unknown email operation"`. Fix: extract the action suffix (everything after first `.`) and switch on that instead.

### SMTP on port 587: STARTTLS, not direct TLS

Port 587 uses plain TCP + `STARTTLS` command. Port 465 uses direct TLS (`tls.Dial`). Using `tls.Dial("tcp", "host:587", tlsCfg)` produces `"tls: first record does not look like a TLS handshake"`. Fix: `net.Dial` + `StartTLS(...)`.

### `buildBody` leaves unreplaced literals for optional params

When a `body_template` includes `{{optional_param}}` and the param is not in the request, the literal `{{optional_param}}` stays in the body. Clockify rejects `"projectId":"{{project_id}}"` as an invalid project ID. Fix: post-loop sanitization that strips remaining `{{...}}` placeholders.

### `body_template` params were also sent as query parameters (fixed 2026-10-19)

`executeHttpConnector` used to add every param that is not in the path to the query string, including those the `body_template` already uses. The query copy was JSON-escaped (a newline arrived as a literal `\n`, `<` as `<`), and a long write body (`gitlab.mr_note` body, `gitlab.mr_update` description, `jira.edit` fields) inflated the URL toward a 414. GitLab tolerated it only because Rack's `params` is `GET.merge(POST)`, so the JSON body won. Since 2026-10-19 a param that appears as `{{key}}` in the op's `body_template` is not copied to the query; a param in neither the path nor the body still is (e.g. `kibana.search` `index`, `clockify.projects` `active_only`). No op in `operations.*.yaml` or `config.example/` relied on the copy. Covered by `internal/server/query_params_test.go`, and checked against a mock upstream: `gitlab.mr_note`, `gitlab.mr_update` (20 KB description) and `gitlab.mr_create` arrive with no query string and a valid JSON body.

### `bool` params were not type-checked (fixed 2026-10-19)

`ValidateParams` had no `bool` case, so a string like `"yes"` passed and landed unquoted in a body such as `"remove_source_branch": {{remove_source_branch}}`, giving invalid JSON. A `bool` param now must be a JSON `true`/`false`; anything else is denied `parameter <name> must be a boolean` (`internal/policy/enforcement_test.go`).

### Admin handler: missing `case "reload":` after adding `diag`

When inserting a new `case "diag":` between `secrets` and `reload` in the admin switch, the `case "reload":` label was eaten (it was at the boundary of the replaced string). The reload code ran as dead code inside the diag case body. Symptom: `POST /admin/reload` returned `"unknown admin endpoint"` even though the root help page listed it. Fix: always verify all `case` labels remain after editing switch statements.

### Deploy script overwrites deployed config — set `token_sha256` in source

`update.ps1` copies `config.<x>.yaml` over the deployed `config.yaml`. If `token_sha256` was only set in the deployed copy (not the source), each deploy wipes it and the service fails to start with `"agent has no token_sha256"`. Fix: keep `token_sha256` set in the source `config.<x>.yaml` file.

### `{site.org}` path template not auto-resolved

The path resolver only handled `{site.workspace_id}`, `{site.user_id}`, `{site.workspace}`. `{site.org}` and `{site.group}` were not replaced, leaving literal `{site.org}` in URLs. GitHub operations like `/repos/{site.org}/{repo}/issues` broke. Fix: add `strings.Replace(path, "{site.org}", env.Org, -1)` and `{site.group}`.

### Jenkins CSRF crumb required for POST operations

Jenkins with CSRF protection rejects POST requests without a `Jenkins-Crumb` header. GET ops work fine. Fix: fetch `/crumbIssuer/api/json` with the same auth headers, then include the crumb in the main request header **and send back the session cookie the crumb response set**: since Jenkins 2.176.2 `DefaultCrumbIssuer` hashes the session id into the crumb, so a crumb without its `JSESSIONID.*` cookie still answers 403 "No valid crumb was included in the request" (fixed 2026-10-19, `jenkins_crumb_test.go`). The crumb path only runs for password auth: a Jenkins API token as the secret skips CSRF entirely (`ApiCrumbExclusion`).

### Port conflicts from `deploy/update.ps1`

The deploy script assigns ports alphabetically from a base of 8443. Adding a new workspace config with an explicit `server.port` that collides with another workspace's auto-assigned port creates a conflict. Pin an explicit `server.port` in every config to keep ports stable and conflict-free.

### `clockify.add` missing body_template — empty POST silently fails

Without `body_template`, the POST to Clockify's time entry endpoint had an empty body. Clockify returned HTTP 200 with an empty response (no error, no entry created). Seven attempts with different body formats all produced the same result. Fix: add `body_template` with the JSON payload.

### Hotmail/Outlook consumer accounts require XOAUTH2

Newer consumer Outlook.com accounts reject basic auth for both IMAP (`"AUTHENTICATE failed."`) and SMTP (`"Unrecognized authentication type"` — AUTH PLAIN not supported). Gmail still works with app passwords via both IMAP and SMTP. XOAUTH2 is supported (EG0039): set `auth.type: oauth2` with an `oauth` block and store the access and refresh tokens as described in [docs/HOTMAIL.md](../docs/HOTMAIL.md).
