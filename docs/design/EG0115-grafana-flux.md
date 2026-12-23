# EG0115 design: grafana.query: read-only Flux queries on listed Flux datasources

## Decisions in brief
- D1: `ds_query` gets an optional second list, `flux_datasource_uids`; a uid's list picks its guard, so the InfluxQL guard stays as it is (§D1).
- D2: enabled because the Flux datasource's token is read-only: same token as the InfluxQL datasource, created with a read-bucket scope only (§D2).
- D3: a Flux query may carry only known keys, exact case; `options` is refused because Grafana splices its values into the text unescaped (§D3).
- D4: the guard tokenizes the text like Flux's scanner and refuses what it cannot classify; `$` in a string, `\/` and quotes in a regex are refused rather than parsed (§D4).
- D5: `to`, `wideTo` and `cardinality` are refused as identifiers wherever they stand, a leading `_` ignored, except as an argument or record label; `from` only as `from(bucket: "...")` or `array.from(`, `buckets` only as `buckets()`; a string naming one of the five behind a `_` is refused, since `x["_from"]` is member access (§D5).
- D6: imports come from a fixed list of packages without I/O; `option`, `builtin`, `package`, `testcase` are refused (§D6).
- D7: Grafana's text macros are allowed only as `v.timeRangeStart`, `v.timeRangeStop`, `v.windowPeriod`, each standing alone (§D7).
- D8: the op docs, `docs/TELEPORT.md` and the sample describe the list and its guard; the live operations file lists the Flux datasource (§D8).

## Acceptance
Restated from the todo, whose list is authoritative: (1) load rules of `flux_datasource_uids`; (2) allowed Flux reads forwarded unchanged; (3) write, outbound and hiding forms refused with no request, also on `?dry_run=true`; (4) InfluxQL uids keep today's guard, `datasourceId` and nested datasources are refused for both kinds; (5) `.ai/OPERATIONS.md` "ds_query", `docs/TELEPORT.md` and the operations sample describe the list and its guard, and the workspace's live operations file lists the Flux datasource; (6) live: a Flux read returns a frame with a row, a write form is refused under `?dry_run=true`.

## Anchors
- `internal/policy/dsquery.go`: `DsQuerySpec`, `checkDsQuery`.
- `internal/server/ds_query.go`: `buildDsQuery`, `dsQueryRefusal`, `readOnlyInfluxQL`.
- `internal/server/server.go`: the `op.DsQuery` branches in `handleDryRun` and `executeHttpConnector` (both call `buildDsQuery`, so neither changes).
- `docs/design/EG0110-grafana-query.md`: D3, D4.

## Decisions
**D1 Config.** `ds_query: {datasource_uids: [...], flux_datasource_uids: [...]}`. `datasource_uids` stays required. Load refuses an empty uid in either list and a uid in both. `Allows` covers both lists; `IsFlux(uid)` picks the guard. Rejected: guessing the language from the text (the datasource decides how the text runs). Load cannot see a datasource's language: an InfluxQL uid listed here by mistake would get the Flux guard, which does not stop InfluxQL writes, so the docs say which list a uid belongs in.

**D2 Read-only token.** The Grafana provisioning repo renders one variable into both the InfluxQL and the Flux datasource of the metrics bucket: the InfluxDB token described `grafana`, created by `influx auth create` with `--read-bucket` for that bucket and no write scope (read 2026-12-22). The owner confirmed that credential read-only on 2026-12-21. Nothing was probed with a write. Residual: the live token's permissions were not read (`influx auth list`), and datasources are `editable` in Grafana, so a hand edit could differ from the repo. The guard is the second layer, and the only one against Flux that sends data out (`http`, `sql`, `from(host:)`), which a read-only token does not stop.

**D3 Query keys.** Grafana decodes `options: {bucket, defaultBucket, organization}` from the query and pastes the values, quoted but not escaped, over `v.bucket` and the like (grafana v11.0.0 `pkg/tsdb/influxdb/flux/macros.go`, `query_models.go`), so Flux could sit outside `query`. A Flux query may hold only `refId`, `datasource`, `query`, `rawQuery`, `intervalMs`, `maxDataPoints`, `resultFormat`, `hide`, exact case (Go decodes keys case-insensitively). `rawQuery` must be `true`, `query` a string.

**D4 Tokenizer.** Follows `libflux/flux-core/src/scanner/scanner.rl` and the parser's `peek_with_regex`, called only where an operand is expected. Per token:
- Strings: escapes `\n \r \t \\ \"` only; any `$` and an unterminated string are refused. `${` interpolates, and the scanner takes `$\` as one unit, so `"$\\"` is still open for Flux (critic round 1). Without `$` the string ends where Flux ends it and its content is never code.
- `/` after an operand (identifier, number, string, `)`, `]`) divides; after an operator, comma, colon, opening bracket or an expression keyword it opens a regex. After `}`, `<-`, `.`, an import path or at the start it is refused, since either reading is possible there. A regex body holding `"`, `\/` or a newline, or with no end, is refused.
- `//` between tokens is a comment up to the newline, in both scanner modes (a regex body cannot be empty). Refusing comments would refuse 91 of the 161 Flux queries in the provisioned dashboards (checked 2026-12-22).
- Numbers, durations and times are matched whole and may not touch a following letter, digit or `_`: Flux reads `5mto(` as `5m`, `to(`.
- Any other character outside strings and regexes (non-ASCII, `@`, `?`, `$`, `;`, backslash) is refused.

**D5 Identifiers.** Prelude functions that write or reach another host are `to`, `wideTo`, `from`, `buckets`, `cardinality` (`stdlib/influxdata/influxdb/influxdb.flux`; `stdlib/universe/universe.flux` has none). `to`, `wideTo`, `cardinality` are refused as any identifier token, so `x = to`, `f(to)`, `r.to` fail too. `from` must read exactly `from(bucket: "<string>")` or `array.from(`; `buckets` must read `buckets()`; this shuts out `host:` and `token:`. Leading underscores are ignored, because `schema._from` is `from` under another name (critic round 1); both allowed forms need the exact name `from`, so `schema._from(bucket: "b")` and `array._from(` are refused (`array` may be an alias of `schema`). Flux reads `x["name"]` as member access, so a string whose content is `_`-prefixed and names one of the five without the underscores (`schema["_from"]`) is refused wherever it stands (design critic round 1); `r["to"]` and `"from"` stay allowed, as no allowed package or record has such a member that writes. All five are allowed directly before `:` when the innermost open bracket is `(` or `{` (`date.sub(from: now(), d: 1h)`): a label; in `[to: 1]` the key is a reference and is refused. Unbalanced brackets are refused: a stray closer, an unclosed opener and a closer of another kind.

**D6 Statements.** Imports, aliased or not: `array`, `date`, `experimental/aggregate`, `influxdata/influxdb/schema`, `join`, `math`, `regexp`, `strings`, `timezone`, `types`. Their stdlib sources were read: the only reference to a D5 function is `schema`'s `option _from = from`, covered by D5; none exports a write or network function of its own. The Flux version read was not recorded and the server's is not known: a package member or prelude builtin added in another version is not covered (residual, behind the read-only token of D2). `experimental`, `http`, `sql`, `influxdata/influxdb/monitor` and all others are refused. `option` could replace a package hook such as `schema._from`.

**D7 Macros.** Before Flux sees the text, Grafana replaces `<letters>.<name>` for six names with a plain replace-all, also inside longer words: with `v.bucket` elsewhere, `v.bucketto(` becomes `"..."to(`. So in the raw text, strings included, `.` followed by one of the six names is refused, except `v.timeRangeStart`, `v.timeRangeStop` and `v.windowPeriod` with no letter, digit, `_` or `.` before the `v` and no letter, digit or `_` after the name. `$__interval` is refused by D4 outside a regex.

**D8 Docs.** `.ai/OPERATIONS.md` "ds_query", `docs/TELEPORT.md` and the operations sample gain `flux_datasource_uids`, its guard and which list a uid belongs in; the workspace's live operations file lists the metrics bucket's Flux datasource.

False refusals are accepted: a tag named `to` must be read as `r["to"]`. `experimental/prometheus` (it can scrape a URL) and `influxdata/influxdb/monitor` (it writes) stay refused, which refuses 32 of those 161 queries.

Rejected: a text match on `to(` (misses aliases, `|> to (`, and D3/D7, refuses strings); running Flux's own parser (Rust or cgo, and it would not see Grafana's rewriting).

## Test plan
`go run ./cmd/tools/gotest2junit -race -count=1 -run "DsQuery|GrafanaQuery" ./internal/policy/ ./internal/server/`
1. Acceptance 1: `TestLoadDsQuery` (flux list accepted, empty uid, uid in both lists, flux list alone).
2. Acceptance 2: `TestGrafanaQueryFluxAllowed` (exact body forwarded per case). One case per allowed form: `buckets()`; a string and a comment holding `to(`; the string `"from"`; all eight D3 keys; the escapes `\n \r \t \\ \"`; division after an identifier, a number, a string, `)` and `]`; a regex after an operator, `(`, `,`, `:` and a keyword; comments; `to`/`from` labels in a call and a record; `r["to"]`; `array.from(`; every D6 import, one aliased; the three D7 variables; a mixed InfluxQL and Flux request.
3. Acceptance 3: `TestGrafanaQueryFluxRefused`, one case per refusal rule of D3 to D7, each proving no upstream request and no tunnel start. Among them: `Query`/`Options`, `rawQuery` false and missing, `query` missing and non-string; `/` at the start, after `}`, `<-`, `.` and an import path; a number glued to a letter and to `_`; `?`, a backslash and `$__interval` outside strings; `_to`, `__to`, `schema._from`, `array._from`, `schema["_from"]`; `(1`, `(1]`, `1)`; `x.v.timeRangeStart`, `v.timeRangeStart_`, `v.bucket` inside a string; a refused second query. `TestGrafanaQueryFluxDryRun`: a write refused, a read answered `decision: allow`, no request, no run, no tunnel process.
   Checked once outside the repo, not a suite test: a fuzz run over the guard with flux v0.65.0's pure-Go parser as the oracle (that version lacks `schema`, `array` and `wideTo`).
4. Acceptance 4: `TestGrafanaQueryDatasourceAllowList` and `TestGrafanaQueryReadOnlyGuard` unchanged; in `TestGrafanaQueryFluxRefused` Flux text on an InfluxQL uid, `datasourceId` on a Flux uid, a nested datasource on a Flux uid.
5. Acceptance 5: `TestExampleGrafanaQueryOp` (the sample's Flux uid is allowed and Flux); a grep for `flux_datasource_uids` hits `.ai/OPERATIONS.md`, `docs/TELEPORT.md` and the live operations file.
6. Acceptance 6: live on the branch build, recorded `test.kind=e2e`: a read of the metrics bucket over the last hour with a row in the frame; the same text with a `to` stage refused under `?dry_run=true`.

## Not changed
The InfluxQL guard, the tunnel, the response path.
