# EG0082 design: jira: fetch attachments and images (comment and description media)

## Decisions in brief
- Owner 2026-12-01: per-op cap; corpjira keeps 1 MB, the live workspace's Jira Cloud op gets 10 MB (D2).
- Owner 2026-12-01: the op also takes `filename` (a media node's `alt`): key + id OR key + filename; several
  matches are refused with their ids (D4).
- Jira Cloud is selected per op by `jira_attachment_api: cloud` (default `server`), not by sniffing the host (D1).
- Cloud download: `base_url + "/rest/api/3/attachment/content/" + id + "?redirect=false"` (200 with the bytes per
  Atlassian's OpenAPI spec); the issue lookup stays `/rest/api/2/issue/{key}?fields=attachment`; redirects are still
  not followed, so any 3xx is an error (D3).
- Fields are decoded raw and checked in `checkJiraAttachmentContent`, so every bad value fails loading with an error
  naming the op: api `*string`, max bytes `interface{}` resolved into `JiraAttachmentMaxBytes int64` (D1, D2).
- Load rule: `key` required; without a declared `filename` today's `id` rule and messages stay; with `filename`
  declared, `id` may be absent, and when both are declared neither may be required (D5).
- Call rule: empty string = absent; exactly one of id/filename; id ^[0-9]+$; an id taken from the matched upstream
  attachment is checked against the same pattern before it enters a URL (D4, D6).
- The issue JSON keeps its own 1 MB cap (`jiraIssueMaxBytes`); the op cap covers listed size and download body (D2).
- Content-Type class check unchanged for cloud (a missing header is accepted); the e2e run proves Cloud's header (D7).
- Live-workspace wiring and grants are gitignored files edited and deployed by the session before merge (D8).

## Acceptance
Restated from the todo (frozen at `designed`): op fields `jira_attachment_api` / `jira_attachment_max_bytes` with
load refusals; param load rule; call param rule; Cloud download path and 3xx/refusal/type cases; server default
unchanged; filename lookup (exact, case-sensitive, duplicates listed, upstream id checked); per-op cap matrix with
the issue JSON at 1 MB; docs + example op with its test; live e2e on the issue comment named in the todo (a media alt fetched by filename).

## Anchors
- `internal/policy/registry.go`: `Operation` (new fields next to `JiraAttachmentContent`), `checkJiraAttachmentContent`.
- `internal/server/jira_attachment.go`: `executeJiraAttachmentContent`, `jiraAttachmentMaxBytes`,
  `jiraAttachmentIDPattern`, `jiraIssueAttachments`.
- `internal/server/dispatch.go`: `connectorDispatches["http-rest"]` (unchanged dispatch).
- `internal/server/jira_attachment_test.go`: `newMockJira`, `attCall`, `wantRequests`, `wantRefusal`, `wantError`.
- `internal/policy/jira_attachment_load_test.go`: `TestJiraAttachmentContentLoad`.
- `internal/server/example_jira_ops_test.go`; `config.example/operations.yaml`; `.ai/OPERATIONS.md` section
  "Jira attachment content".

## Decisions
**D1 API selector.** New `Operation` field `JiraAttachmentAPI *string` (`yaml:"jira_attachment_api"`). nil means
server. Allowed values exactly `server` and `cloud`; anything else, the empty string included, is a load error
`operation X: jira_attachment_api must be server or cloud, got "..."`. Set on an op without
`jira_attachment_content`: `operation X: jira_attachment_api needs jira_attachment_content`. Rejected: host
detection (`.atlassian.net`): Cloud tenants can sit behind custom domains and the corpjira site would silently
change behaviour if its host moved; explicit config is visible in the ops file.

**D2 Per-op cap.** New field `JiraAttachmentMaxBytesRaw interface{}` (`yaml:"jira_attachment_max_bytes"`) and the
resolved `JiraAttachmentMaxBytes int64` (`yaml:"-"`), set by `checkJiraAttachmentContent`: a YAML integer (Go `int`)
in 1..10485760 is stored; nil leaves 0 (the handler then uses 1048576); a string, float, bool, 0, negative or
over-limit value is `operation X: jira_attachment_max_bytes must be an integer from 1 to 10485760`. Set without
`jira_attachment_content`: `operation X: jira_attachment_max_bytes needs jira_attachment_content`. The handler's
cap `max := op.JiraAttachmentMaxBytes; if max == 0 { max = jiraAttachmentMaxBytes }` replaces the constant in the
listed-size check and the download `MaxBodyBytes`; the issue request uses a new constant `jiraIssueMaxBytes = 1 << 20`.
A 10 MB body becomes ~13.4 MB base64 in the reply; there is no reply cap (`writeRedactedJSON`), and the httprest
default response cap (20 MB) is not involved since `MaxBodyBytes` is set per request.

**D3 Cloud download.** After the issue lookup and every existing check, the URL is
`base + "/rest/api/3/attachment/content/" + att.ID + "?redirect=false"` for cloud, else today's
`base + "/secure/attachment/" + att.ID + "/" + url.PathEscape(att.Filename)`. Both requests keep the
Authorization header, `Credentials`, `Insecure` and no redirect following (httprest `noRedirect`), so 302/303/307
are status errors and no request reaches the Location host. Rejected: following the default 303 to the media host
(a second host receiving or being sent a token, and an extra code path); Atlassian documents `redirect=false` for
clients that do not follow redirects.

**D4 Filename lookup.** The handler reads `id` and `filename` (`params[..].(string)`, empty = absent). Exactly one
must be present, else the error `give exactly one of id or filename`. With `id`: today's path (pattern check before
any request, then match by id). With `filename`: after the issue lookup, collect attachments whose `Filename ==
filename` (byte equality, so case-sensitive). None: `ConstraintDenied` `no attachment named "X" on issue K`. Two or
more: `ConstraintDenied` `N attachments named "X" on issue K (ids a, b); call with id`. One: that attachment
continues through the shared checks (type class, listed size, filename usability).

**D5 Param load rule.** In `checkJiraAttachmentContent`: `key` declared and required (unchanged message). If
`filename` is not declared: `id` declared and required (unchanged message). If `filename` is declared and `id` is
not: allowed (filename may be required). If both are declared and either is required:
`operation X: jira_attachment_content with both id and filename needs both optional`. `jira_key_scope` constraints
and patterns on these params load as on any op.

**D6 Upstream id check.** Before the download URL is built, `att.ID` must match `jiraAttachmentIDPattern`
(`^[0-9]+$`); otherwise the error `attachment id "..." from Jira is not numeric`, no download. In the id path this
is already true by the exact match; in the filename path the id comes from upstream JSON.

**D7 Content type.** The existing check (download Content-Type class must equal the listed type's class; a missing
header is accepted) stays for cloud. If the live e2e shows Cloud answering a png with another type, the design
goes back to `refined`/design before any relaxing; no speculative allow-list now.

**D8 Live wiring (not in the diff).** the live `operations.<ws>.yaml` gains `jira.attachment_content`: site `jira`,
`jira_attachment_content: true`, `jira_attachment_api: cloud`, `jira_attachment_max_bytes: 10485760`, constraint
`jira_key_scope` with `projects: $workspace.jira_projects` and `issue_keys: [key]`, params `key` (required),
`id` (pattern `^[0-9]+$`), `filename` (maxlen 255); no `env` param, so the site's `default_env: prod` (Cloud) is
used. The live `config.<ws>.yaml` grants it to the agents that hold `corpjira.attachment_content`. The session builds egw.exe
from the branch and deploys binary + both files with one elevated run (owner UAC), then calls the op.

## Test plan
- Op fields: `TestJiraAttachmentContentLoad` new cases: api cloud/server ok; api `Cloud`, `v3`, `""` refused; max
  1 and 10485760 ok; 0, -1, 10485761, `"x"`, `1.5` refused; api or max without `jira_attachment_content` refused.
- Param load rule: same test: filename only (required) ok; both optional ok; both with id required refused; both
  with filename required refused; filename + key scope constraint ok; existing "id missing"/"id optional" unchanged.
- Call param rule: `TestJiraAttachmentParamChoice` table (neither, both, filename "" alone, id + filename "", id
  `12a`), each error case with no upstream request.
- Cloud download: `TestJiraAttachmentCloudRoundTrip` (exact URIs, Authorization on both, no `/secure/`);
  `TestJiraAttachmentCloudRedirects` (302/303/307, Location host gets nothing); `TestJiraAttachmentCloudRefusals`
  (id not on issue, pdf served as image/png, disallowed type).
- Server default: existing tests unchanged.
- Filename lookup: `TestJiraAttachmentByFilename` table (cloud match, no match, duplicate ids listed, `A.PNG` vs
  `a.png`, server-mode name with space and non-ASCII path-escaped, upstream id `1/../2` error with no download).
- Per-op cap: `TestJiraAttachmentPerOpCap` (2 MB served under 10 MB, listed 10485761 refused, body over cap error,
  issue JSON over 1 MB error, default op errors at 1048577).
- Docs/example: `TestExampleJiraAttachmentOp` in `example_jira_ops_test.go`.
- Live: e2e by hand, recorded as test.kind=e2e.

## Not changed
- The corpjira op and its 1 MB cap; the reply shape; the type classes; `jiraAuthHeader`; dispatch order.
- No media UUID mapping (Jira exposes none; the filename is the link).
- egw never writes files; saving is the caller's PowerShell recipe.
