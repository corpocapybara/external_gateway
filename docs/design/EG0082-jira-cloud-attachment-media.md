# EG0082 design: jira: fetch attachments and images (comment and description media)

## Decisions in brief
- Owner 2026-12-01: per-op cap; corpjira keeps 1 MB, the live workspace's Jira Cloud op gets 10 MB (D2).
- Owner 2026-12-01: the op also takes `filename` (a media node's `alt`): key + id OR key + filename; several
  matches are refused with their ids (D4).
- Jira Cloud is selected per op by `jira_attachment_api: cloud` (default `server`), not by sniffing the host (D1).
- Cloud download: `base_url + "/rest/api/3/attachment/content/" + id + "?redirect=false"` (200 with the bytes per
  Atlassian's OpenAPI spec); the issue lookup stays `/rest/api/2/issue/{key}?fields=attachment`; redirects are still
  not followed, so any 3xx is an error (D3).
- Fields are decoded raw and checked in `checkJiraAttachmentContent`, so a bad value fails loading naming the op:
  api `*string`, max bytes `interface{}` (only a YAML int in range) into `JiraAttachmentMaxBytes int64` (D1, D2).
- Load rule: `key` required; without a declared `filename` today's `id` rule and messages stay; with `filename`
  declared, `id` may be absent, and when both are declared neither may be required (D5).
- Call rule: empty string = absent; exactly one of id/filename; id ^[0-9]+$ checked in the handler (ops give `id`
  no pattern); an upstream id is checked the same way before it enters a URL (D4, D6, D8).
- The issue JSON keeps its own 1 MB cap (`jiraIssueMaxBytes`); the op cap covers listed size and download body (D2).
- The filename usability check runs only in server mode, where the name enters the URL (D3).
- Content-Type class check unchanged for cloud (a missing header is accepted); the e2e run proves Cloud's header (D7).
- Live-workspace wiring and grants are gitignored files edited and deployed by the session before merge (D8).
- Docs: OPERATIONS.md section, cap line, ops table and a PowerShell save recipe; an example cloud op (D9).

## Acceptance
Restated from the todo (frozen at `designed`): op fields `jira_attachment_api` / `jira_attachment_max_bytes` with
load refusals; param load rule; call param rule; Cloud download path and 3xx/refusal/type cases; server default
unchanged; filename lookup (exact, case-sensitive, duplicates listed, upstream id checked); per-op cap matrix with
the issue JSON at 1 MB; docs + example op with its test; live e2e on the issue comment named in the todo (a media
alt fetched by filename).

## Anchors
- `internal/policy/registry.go`: `Operation` (new fields next to `JiraAttachmentContent`), `checkJiraAttachmentContent`,
  `ValidateParams`.
- `internal/server/jira_attachment.go`: `executeJiraAttachmentContent`, `jiraAttachmentMaxBytes`,
  `jiraAttachmentIDPattern`, `jiraIssueAttachments`.
- `internal/server/dispatch.go`: `connectorDispatches` (unchanged dispatch).
- `internal/server/jira_attachment_test.go`: `attOps`, `newMockJira`, `newAttHarness`, `attCall`, `wantRequests`,
  `wantRefusal`, `wantError`.
- `internal/policy/jira_attachment_load_test.go`: `TestJiraAttachmentContentLoad`.
- `internal/server/example_jira_ops_test.go`; `config.example/operations.yaml`; `.ai/OPERATIONS.md` section
  "Jira attachment content".

## Decisions
**D1 API selector.** New `Operation` field `JiraAttachmentAPI *string` (`yaml:"jira_attachment_api"`). nil (unset or
an explicit YAML `null`) means server. Allowed values exactly `server` and `cloud`; anything else, the empty string
included, is a load error `operation X: jira_attachment_api must be server or cloud, got "..."`. Set on an op
without `jira_attachment_content`: `operation X: jira_attachment_api needs jira_attachment_content`. Rejected: host
detection (`.atlassian.net`): Cloud tenants can sit behind custom domains and the corpjira site would silently
change behaviour if its host moved; explicit config is visible in the ops file.

**D2 Per-op cap.** New field `JiraAttachmentMaxBytesRaw interface{}` (`yaml:"jira_attachment_max_bytes"`) and the
resolved `JiraAttachmentMaxBytes int64` (`yaml:"-"`), set by `checkJiraAttachmentContent`. yaml.v3 decodes a plain
integer into `interface{}` as Go `int`; only that case with 1..10485760 is stored. nil (unset or `null`) leaves 0 and
the handler uses 1048576. Every other dynamic type (string, quoted "5", float such as 1.5 or 5.0, bool, uint64 or
float64 from an integer beyond int range) and 0, negative or over-limit ints fail with
`operation X: jira_attachment_max_bytes must be an integer from 1 to 10485760`. Set without
`jira_attachment_content`: `operation X: jira_attachment_max_bytes needs jira_attachment_content`. The handler's cap
`max := op.JiraAttachmentMaxBytes; if max == 0 { max = jiraAttachmentMaxBytes }` replaces the constant in the
listed-size check and the download `MaxBodyBytes` (the op's cap, never `max(op, default)`); the issue request uses a
new constant `jiraIssueMaxBytes = 1 << 20`. A 10 MB body becomes ~13.4 MB base64; `json.Marshal` and
`writeRedactedJSON` copy it a few times (tens of MB per call, released after the reply). That is accepted for a
single-user gateway; there is no reply cap and the request-side `maxOpBodyBytes` does not apply.

**D3 Cloud download.** After the issue lookup and the shared checks (type class, listed size), the URL is
`base + "/rest/api/3/attachment/content/" + att.ID + "?redirect=false"` for cloud, else today's
`base + "/secure/attachment/" + att.ID + "/" + url.PathEscape(att.Filename)`. The filename usability check (empty,
`.`, `..`) runs only in server mode, where the name is part of the URL; cloud serves such an attachment by id. Both
requests keep the Authorization header, `Credentials`, `Insecure` and no redirect following (httprest `noRedirect`),
so 302/303/307 are status errors and no request reaches the Location host. Rejected: following the default 303 to
the media host (another host receiving the request and an extra code path); Atlassian documents `redirect=false` for
clients that do not follow redirects.

**D4 Filename lookup.** The handler reads `id` and `filename` (`params[..].(string)`, empty = absent). Exactly one
must be present, else the error `give exactly one of id or filename`. With `id`: the pattern check before any
request, then match by id (today's path). With `filename`: after the issue lookup, collect attachments whose
`Filename == filename` (byte equality, so case-sensitive). None: `ConstraintDenied` `no attachment named "X" on issue
K`. Two or more: `ConstraintDenied` `N attachments named "X" on issue K (ids "a", "b"); call with id`, ids quoted
with `%q` in issue order (they are upstream data). One: that attachment continues through the shared checks. The
filename echoed in details and audit is bounded by the op's `maxlen` (D8, D9 set 255).

**D5 Param load rule.** In `checkJiraAttachmentContent`: `key` declared and required (unchanged message, also when
`filename` is declared). If `filename` is not declared: `id` declared and required (unchanged messages). If
`filename` is declared and `id` is not: allowed, `filename` required or optional. If both are declared and either is
required: `operation X: jira_attachment_content with both id and filename needs both optional`. `jira_key_scope`
constraints on `key` load as on any op.

**D6 Upstream id check.** Before the download URL is built, `att.ID` must match `jiraAttachmentIDPattern`
(`^[0-9]+$`); otherwise the error `attachment id "..." from Jira is not numeric`, no download. In the id path this
already holds by the exact match; in the filename path the id comes from upstream JSON. It runs in both modes.

**D7 Content type.** The existing check (download Content-Type class must equal the listed type's class; a missing
header is accepted) stays for cloud. If the live e2e shows Cloud answering a png with another type, the todo goes
back to design before any relaxing; no speculative allow-list now.

**D8 Live wiring (not in the diff).** The live `operations.<ws>.yaml` gains `jira.attachment_content`: site `jira`,
`jira_attachment_content: true`, `jira_attachment_api: cloud`, `jira_attachment_max_bytes: 10485760`, constraint
`jira_key_scope` with `projects: $workspace.jira_projects` and `issue_keys: [key]`, params `key` (required), `id`
(no pattern, since `ValidateParams` would refuse `id: ""` before the handler; the handler checks it) and `filename`
(maxlen 255); no `env` param, so the site's `default_env` (Cloud) is used. The live `config.<ws>.yaml` grants it to
the agents that hold `corpjira.attachment_content`. The session builds egw.exe from the branch and deploys binary +
both files with one elevated run (owner UAC prompt), then runs the e2e (Test plan).

**D9 Docs and example.** `.ai/OPERATIONS.md` section "Jira attachment content": the two fields with their values and
defaults, the `filename` param and its two refusals, the cloud download path, the cap line made per-op, the ops-table
row for the new example op, and a PowerShell recipe: `Invoke-RestMethod` the op into `$r`, then
`[IO.File]::WriteAllBytes($path, [Convert]::FromBase64String($r.content))`, never printing `$r`.
`config.example/operations.yaml` gains `jira.attachment_content` (site jira, cloud, `jira_attachment_max_bytes:
10485760`, `jira_key_scope` on `key` with an example project list, params key required, id, filename maxlen 255).

## Test plan
Harness changes (`jira_attachment_test.go`): `attOpsWith(fields, params string)` builds the op text (existing
`attOps` = `attOpsWith("", keyID required)`), `newAttHarnessOps(t, env, ops)`, and `attCallBody(t, h, map[string]
interface{})` sending a raw body, so `id: ""` and absent params can be sent. Existing tests stay as they are.
- Op fields: `TestJiraAttachmentContentLoad` cases: api cloud, server, `null` load; api `Cloud`, `v3`, `""` refused;
  max 1 and 10485760 load; 0, -1, 10485761, `"x"`, `"5"`, 1.5, 5.0, true, 99999999999999999999 refused; api alone and
  max alone without `jira_attachment_content` refused.
- Param load rule (same test): filename only required loads; filename only optional loads; both optional loads;
  both with id required and filename optional refused; both with filename required and id optional refused;
  filename declared without key refused (key message); filename + `jira_key_scope` on key loads; existing cases kept.
- Call param rule: `TestJiraAttachmentParamChoice` table (neither; both non-empty; filename "" alone; id "" and
  filename "" ; id with filename "" served by id; id "" with filename served by filename; id `12a`), error cases
  assert the exact text `give exactly one of id or filename` (or the id pattern text) and no upstream request.
- Cloud download: `TestJiraAttachmentCloudRoundTrip` (exact URIs incl. `?redirect=false`, Authorization on both, no
  `/secure/`); `TestJiraAttachmentCloudRedirects` table rows 302, 303, 307, each asserting `wantRequests(t, other)`
  empty; `TestJiraAttachmentCloudShared` table: id not on issue (403, no download), disallowed type (403, no
  download), pdf listed served as image/png (error), download 404 (error), missing Content-Type (served), listed
  size over the cap (403, no download), filename `..` served by id (no filename check in cloud).
- Server default: existing tests unchanged, plus `TestJiraAttachmentServerExplicit` (api `server` downloads
  `/secure/attachment/...`).
- Filename lookup: `TestJiraAttachmentByFilename` table: cloud match (download by its id); no match (403, no
  download); duplicates (detail contains `"11", "12"` in issue order, no download); `A.PNG` vs `a.png` (403 no match,
  no download); server-mode match on `a b ü.png` (URI path-escaped); upstream id `1/../2` matched by filename, in
  cloud and in server mode (error, no download).
- Per-op cap: `TestJiraAttachmentPerOpCap`: op cap 10485760 serves a 2 MB body (decoded bytes equal), refuses listed
  10485761 (403, no download) and errors on a 10485761-byte body under a small listed size (once); op cap 1024
  serves listed and actual 1024, refuses listed 1025, errors on a 1025-byte body; issue JSON of 1048577 bytes under
  the 10 MB op errors. The default 1 MB limit stays proven by the existing "over size" and "download over cap" cases.
- Docs/example: `TestExampleJiraAttachmentOp` in `example_jira_ops_test.go` loads `config.example/operations.yaml`
  and asserts the op's api is cloud, cap 10485760, and a `jira_key_scope` constraint naming `key`.
- Live e2e (before merge, after the owner approves the UAC prompt): call the deployed op with key and filename from
  the todo using the D9 recipe; check the reply has `encoding: base64`, the saved file's first 8 bytes are the PNG
  signature `89 50 4E 47 0D 0A 1A 0A`, and the Read tool shows the image; record test.kind=e2e with the HTTP status
  and the file size. A Content-Type mismatch error sends the todo back to design (D7).

## Not changed
- The corpjira op and its 1 MB cap; the reply shape; the type classes; `jiraAuthHeader`; dispatch order.
- No media UUID mapping (Jira exposes none; the filename is the link).
- egw never writes files; saving is the caller's PowerShell recipe.
