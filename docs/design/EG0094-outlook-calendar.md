# EG0094 design: Outlook.com calendar connector (Microsoft Graph)

## Decisions in brief
- D1: new connector `outlook-calendar`; executor `executeOutlookCalendar` in `internal/server/outlook_calendar.go`; dispatch `pickEnv: true, shape: true`; the action is `op.Path` (`calendars`, `event_create`, `event_delete`), a fixed table; an unknown action fails ops loading (§D1).
- D2: `graphClient.do`: on 401 `refreshOAuthToken`, re-resolve the secret, retry once; a second 401 starts the cooldown with `res.gen` (§D2).
- D3: pagination follows `@odata.nextLink` only when it starts with `base_url` + `/` (same scheme, host, path prefix), else error; cap 10 pages (§D3).
- D4: idempotency = key lookup by extended property `String {f844ddb7-fb76-48ce-a530-a450b2ce4221} Name egwKey`, then create, inside a per workspace+calendar+key in-process lock; POST also carries a derived `transactionId` (§D4).
- D5: lock table `Server.calendarLocks` (mutex + map of refcounted `*sync.Mutex`, entry dropped at refcount 0); test seam `Server.calendarLockHook func(key string)` called just before blocking (§D5).
- D6: calendar selection: exactly one of `calendar_id` / `calendar_name`; name matched exactly against the full (paged) list, unique; lock key uses the resolved id (§D6).
- D7: params validated by the ops file (patterns, maxlen) and again in the executor (mode, date parsing, end after start) before any Graph call; time zone is passed to Graph unchecked beyond its pattern (§D7).
- D8: replies `{"calendars":[...]}`, `{"created":bool,"event":{...}}`, `{"deleted":bool,"count":n}`; upstream errors are `error`s with at most 300 bytes of Graph's reply, never a header (§D8).
- D9: config: normal env (`base_url`, `auth.type: bearer`, `secret_ref`, `oauth` with `token_url`, `client_id`, `refresh_secret_ref`, no client secret); docs/OUTLOOK_CALENDAR.md; <ws> grants on the bot role (§D9).
- D10: e2e on the branch build deployed to the workspace service (egw-<ws>) after the owner's device-code sign-in, as EG0077 D10 (§D10).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. Registration in `knownConnectors` and `connectorDispatches`; `TestLoadKnownConnectors`, `TestConnectorDispatch*`.
2. `TestOutlookCalendars`: two pages, page cap, foreign `nextLink` refused, no Bearer to the foreign host.
3. `TestOutlookEventCreateIdempotent`: one POST over two calls, property and exact `$filter` asserted.
4. `TestOutlookGraphErrors`: reply-lost retry, lookup error sends no POST.
5. `TestOutlookEventCreateConcurrent` (`-race`, no sleeps): same key one POST; different keys in flight together.
6. `TestOutlookCalendarSelect`: name exact and unique; both/neither refused.
7. `TestOutlookEventCreateValidation`: param limits and time rules, key with `'` refused.
8. `TestOutlookEventDelete`: key lookup in that calendar, DELETE by found id, unknown key no DELETE, several deleted with count.
9. `TestOutlookCalendarOAuthRefresh`: 401 on any request refreshes and retries once; second 401 cooldown; refresh failure error; no token in errors, logs, replies.
10. `TestOutlookCalendarGates`: dry-run makes no upstream call; disabled site denied; audit has `key`.
11. Examples load (`TestExampleOpsLoad`).
12. Docs.
13. Live e2e before merge.

## Anchors
- `internal/policy/connectors.go`: `knownConnectors`.
- `internal/policy/connector_load_test.go`: `TestLoadKnownConnectors` (hard-coded `want`).
- `internal/policy/registry.go`: `loadFromFile` (per-connector load checks), `ParamDef` (`Pattern`, `MaxLen`).
- `internal/server/dispatch.go`: `connectorDispatches`; `dispatch_shape_test.go` `TestConnectorDispatchShapeFlags`; `dispatch_test.go` `TestConnectorDispatchMatchesPolicy`.
- `internal/server/server.go`: `refreshOAuthToken`, `refreshRetry`, `oauthCooldown.start`, `cooldownKey`, `cooldownWindow`, the http-rest 401 block (~1105-1130) as the model; `resolveEnv`, `parseSecretRef`, `s.httpClient.Execute`, `handleDryRun` (disabled check), `executeOp` (audit).
- `internal/server/jira_worklog.go`: `restClient` (model only; not reused, it has no 401 handling).
- `internal/server/oauth_refresh_test.go`: stub token endpoint style; `jira_move_test.go`: per-path stub style.
- `config.example/config.yaml`, `config.example/operations.yaml`; `internal/policy/constraint_types_test.go` `TestExampleOpsLoad`.

## Decisions

**D1 Own connector.** http-rest runs one templated request; idempotent create needs lookup + create under a lock, name resolution needs the paged list, and delete needs lookup + DELETE by found id. Adding these as http-rest special cases (like `slack_file_content`) would grow `executeHttpConnector`'s switch with three multi-request flows; a connector of its own keeps it apart, as `uonet` and `jira-move` do. The action is `op.Path` (as `jira-worklog`, `uonet`): `calendars`, `event_create`, `event_delete`; `method` in YAML is display only. `loadFromFile` refuses an `outlook-calendar` op whose path is not one of the three (a load error naming the op), so a typo stops loading instead of failing at call time; `event_create` must declare `key` as required with a `pattern`, and `event_delete` must declare `key` and no other event-identifying param beyond the calendar ones (checked: its declared params are a subset of `env`, `calendar_id`, `calendar_name`, `key`). Dispatch entry `"outlook-calendar": {pickEnv: true, shape: true, run: (*Server).executeOutlookCalendar}`.

Alternative rejected: Graph `transactionId` alone with a plain http-rest POST. Microsoft documents it only as a guard against client retries after a timeout, with no stated window; it does not make a repeat call days later idempotent. It is kept as a second guard (D4).

**D2 graphClient with refresh.** `newGraphClient(s, site, siteName, params, workspace)` runs `resolveEnv`, requires `base_url`, `auth.type: bearer`, `secret_ref`, resolves the secret with `secrets.ResolveWithWorkspaceCheck`, and keeps `env` for refresh. `do(method, target string, in, out interface{}) (int, error)`: `target` is a path joined to `base_url`, or an absolute URL already checked by D3. JSON body by `json.Marshal` (no templates, so user text cannot break the body). On 401, when `env.OAuth != nil`: `res := s.refreshOAuthToken(env, workspace, usedToken)`; on `refreshRetry` re-resolve the secret, rebuild `Authorization`, send once more; a second 401 calls `s.oauthCooldown.start(cooldownKey(workspace, env), res.gen, cooldownWindow(env))` and returns an error; `refreshCooling`/`refreshFailed` return an error saying "OAuth token refresh failed" (or "skipped (cooldown)"). Status >= 400 is an error `graph <METHOD> <path without query> returned <status>: <first 300 bytes>`. Logs carry method and path without query string and never headers. Every request (list, lookup, POST, DELETE) goes through `do`, so all get the refresh. A POST retried after a refresh is safe: Graph answered 401, so nothing was stored.

**D3 Pagination.** `listAll(path, cap=10)` follows `@odata.nextLink`. A next link is accepted only when `strings.HasPrefix(link, strings.TrimSuffix(base_url, "/") + "/")` after `url.Parse` succeeds with the same scheme and host as `base_url`; otherwise the call fails with "refusing nextLink outside base_url" and nothing is sent. More than 10 pages is an error ("more than 10 pages"), not a silent truncation. Used for `/me/calendars` (with `$select=id,name,isDefaultCalendar,canEdit&$top=50`) and the key lookups.

**D4 Idempotency.** Constant `outlookKeyPropID = "String {f844ddb7-fb76-48ce-a530-a450b2ce4221} Name egwKey"`. Lookup path: `/me/calendars/` + `url.PathEscape(calID)` + `/events?$filter=` + `url.QueryEscape("singleValueExtendedProperties/Any(ep: ep/id eq '" + pid + "' and ep/value eq '" + key + "')")` + `&$select=id,subject,start,end,isAllDay,webLink` (paged by D3). The key's pattern (D7) has no `'`, so it cannot leave the OData literal; the executor rechecks the pattern (defence if an ops file omits it). Create: lock (D5), lookup; a hit returns `created:false` with the first hit (ordered as Graph returns them); a miss POSTs `/me/calendars/{id}/events` with `subject`, `body{contentType:"text",content}`, `start`, `end`, `isAllDay`, `location{displayName}` (omitted when empty), `transactionId`, `singleValueExtendedProperties:[{id: pid, value: key}]`, and returns `created:true`. Reply lost (POST error or 5xx): an error, never `created:true`; the caller's retry finds the event by lookup. The extended-property filter is a direct property query, not the search index, so a stored event is found at once (the live e2e confirms it on a personal account). Scope of uniqueness: per calendar.

Delete: lock (same key), lookup; zero hits -> `{"deleted":false,"count":0}`, no DELETE; otherwise DELETE `/me/calendars/{id}/events/{PathEscape(hit.id)}` for each hit (several can exist only if made outside egw or before this lock) and `{"deleted":true,"count":n}`; a DELETE failing midway is an error naming how many were deleted.

**D5 Lock table.** `type keyLocks struct { mu sync.Mutex; m map[string]*keyLock }`, `keyLock{ mu sync.Mutex; refs int }`. `acquire(k)` increments refs under `mu`, calls `s.calendarLockHook(k)` if set, then locks; `release(k)` unlocks, decrements, deletes at 0. Different keys never contend. In-process only: one egw process serves a workspace. Test seam: `calendarLockHook` is nil in production; the concurrency test sets it to signal "second caller about to block" while the stub holds the first POST on a channel, then releases it and asserts one POST. The different-keys test holds both POSTs in the stub until both arrived (barrier, 5 s timeout).

**D6 Calendar selection.** Exactly one of `calendar_id`, `calendar_name` non-empty, else error "pass exactly one of calendar_id or calendar_name". A name lists all calendars (D3) and picks the exact, case-sensitive match; none -> "no calendar named %q"; several -> "%d calendars named %q; use calendar_id". The resolved id keys the lock, so name and id callers of one calendar share it.

**D7 Params and time.** Ops-file params (example and <ws> ops): `key` required, pattern `^[A-Za-z0-9._:-]{1,128}$`; `calendar_id` pattern `^[A-Za-z0-9_=+-]{1,512}$` (Graph ids are base64url-like; `/` excluded since it would split the path; a real id with another character fails loudly and the pattern is widened then); `calendar_name` maxlen 255; `subject` required maxlen 255; `location` maxlen 255; `body` maxlen 8000; `time_zone` pattern `^[A-Za-z_]+(/[A-Za-z0-9_+-]+){0,2}$`, default `Europe/Warsaw`; `start`, `end` pattern `^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$`; `date`, `end_date` pattern `^\d{4}-\d{2}-\d{2}$`. Executor rules: timed = `start` and `end`, no `date`/`end_date`; all-day = `date` (optional `end_date`), no `start`/`end`; anything else is an error. Parsing with `time.Parse` (layouts with and without seconds; dates `2006-01-02`) rejects impossible values; timed `end` must be after `start` compared as wall times; all-day `end_date` must be >= `date`. Timed: `start:{dateTime:"YYYY-MM-DDTHH:MM:SS", timeZone}`, same for end. All-day: `isAllDay:true`, start `date`T00:00:00, end (`end_date` or `date`)+1 day T00:00:00, both in `time_zone`. The zone is not loaded locally (a service may lack tzdata); Graph rejects a bad one with 400, returned as an error. Windows zone names with spaces ("Central European Standard Time") are excluded by the pattern on purpose; IANA names only. Exact patterns: `start`/`end` `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}(:[0-9]{2})?$`, `date`/`end_date` `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`. Param names are provider-neutral for a later Google connector.

**D8 Replies and shaping.** `calendars`: `{"calendars":[{"id","name","isDefaultCalendar","canEdit"}]}`. `event_create`: `{"created":bool,"event":{"id","subject","start","end","isAllDay","webLink"}}`. `event_delete`: `{"deleted":bool,"count":n}`. Built by egw (not Graph's raw body), then `shape: true` applies any `allow_fields` (the example ops set none). Errors go out as `executeOp`'s `status:error` body. Taint redaction runs as for every op.

**D9 Config, secrets, docs, grants.** Site `outlook-calendar` env `prod`: `base_url: https://graph.microsoft.com/v1.0`, `auth.type: bearer`, `secret_ref: secret://<ws>/outlook-calendar`, `oauth: {token_url: https://login.microsoftonline.com/consumers/oauth2/v2.0/token, client_id, refresh_secret_ref: secret://<ws>/outlook-calendar-refresh}`. `/admin/secrets/status` already lists `secret_ref` and `oauth` refs generically. `docs/OUTLOOK_CALENDAR.md`: device-code recipe (HOTMAIL.md's, scope `https://graph.microsoft.com/Calendars.ReadWrite offline_access`, secret names above), config, ops, idempotency, delete scope. `.ai/INDEX.md`, `.ai/CONNECTORS.md` map, `.ai/OPERATIONS.md` table, AGENTS.md architecture list. <ws>: site in `config.<ws>.yaml`, three ops in `operations.<ws>.yaml`, role the bot role gets them (untracked; diff in the closing report, noted in `.ai/LOCAL.md`).

**D10 e2e.** After the owner's sign-in stores both secrets, the branch egw.exe (built in the worktree) is deployed to the workspace service (egw-<ws>) with the edited <ws> config/ops, as EG0077 D10; calls: calendars, create twice (same key), delete twice. Recorded test.kind=e2e. Afterwards master's build is redeployed if the merge does not follow at once.

## Test plan
All in `internal/server/outlook_calendar_test.go` unless named, with an httptest Graph stub (per-path handlers, POST/DELETE counters, an in-memory event store keyed by calendar) and a stub token endpoint (style of `oauth_refresh_test.go`); run `go run ./cmd/tools/gotest2junit -race ./internal/server/ ./internal/policy/`.
1. `TestLoadKnownConnectors` (list gains `outlook-calendar` last), `TestConnectorDispatchMatchesPolicy`, `TestConnectorDispatchShapeFlags`; plus `TestOutlookOpsLoad` in `internal/policy` (unknown action, `event_create` without a patterned required `key`, `event_delete` with an extra param: load errors).
2. `TestOutlookCalendars`.
3. `TestOutlookEventCreateIdempotent`.
4. `TestOutlookGraphErrors`.
5. `TestOutlookEventCreateConcurrent`.
6. `TestOutlookCalendarSelect`.
7. `TestOutlookEventCreateValidation` (table: each param limit through `ValidateParams` with the example ops, each mode/time rule through the executor, zero Graph calls on refusal).
8. `TestOutlookEventDelete`.
9. `TestOutlookCalendarOAuthRefresh` (401 on each of list, lookup, POST, DELETE; second 401; `invalid_grant`; token strings absent from error, captured log and reply).
10. `TestOutlookCalendarGates` (through the HTTP handler: dry-run, disabled site, audit record).
11. `TestExampleOpsLoad`.
12. Docs: no test; review checks.
13. Live e2e (D10).

## Not changed
- `executeHttpConnector` and its 401 block; `restClient` (jira-worklog/jira-move).
- `refreshOAuthToken`, the cooldown, `/admin/secrets` and `/admin/secrets/status` (already generic over `secret_ref`/`oauth`).
- The email connector and the Hotmail site; egw-desktop (reads `connector` generically).
- No event update, recurrence, attendees, Google provider.

## Risks
- Personal-account behaviour of the extended-property filter is unverified until e2e; a failure there sends the todo back to design.
- `calendar_id` pattern may need widening on real ids (seen at e2e).
