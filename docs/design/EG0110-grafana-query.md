# EG0110 design: grafana.query: read-only /api/ds/query through the Teleport tunnel, datasource allow-list

## Decisions in brief
- D1: `grafana.query` is an http-rest POST op on the EG0109 grafana site (same `teleport_app` tunnel, prod only), fixed path `/api/ds/query` (§D1).
- D2: new op block `ds_query: {datasource_uids: [...]}`; egw builds the body from params `queries` (array of objects, `max_items: 10`), `from`, `to` (strings) with `json.Marshal`; no `body_template` (§D2).
- D3: every query's top-level `datasource` must be an object whose string `uid` is in the allow-list; any `datasourceId` key, and any `datasource` key below the top level, anywhere in the query, refuses the request; `__expr__` only if listed (§D3).
- D4: read-only guard: each query must be raw InfluxQL (`rawQuery: true`, a `query` string) whose `;`-separated statements each start with `SELECT` or `SHOW` and contain no text ending in the word `INTO`; a `|>` in the text or a `rawSql` key is refused too, as is anything else. The listed datasources must also use read-only credentials (checked in the live step) (§D4).
- D5: load check: `ds_query` only on http-rest POST with path `/api/ds/query`, a non-empty uid list, params `queries` (with `max_items` from 1 to 10), `from`, `to` declared, no `body_template`/`multipart`/`msearch`; the three params stay off the query string (§D5).
- D6: numbers in queries pass through as float64 (params are decoded that way): fine for `intervalMs`/`maxDataPoints`; `json.Marshal` escapes `<`, `>`, `&` as `\u003c` etc., which is valid JSON for Grafana (§D6).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. grafana.query posts `/api/ds/query` (queries, from, to) through the tunnel; every `datasource.uid` in the allow-list, missing uid refused; normal limits.
2. Live: deployed; a metrics frame through the running gateway.

## Anchors
- `internal/policy/registry.go`: `Operation`, `ParamDef` (`MaxItems`), `loadFromFile`.
- `internal/server/server.go`: `executeHttpConnector` (the query-string loop, body building, the default Content-Type).
- `docs/design/EG0109-grafana-teleport-tunnel.md`: D1 (`teleport_app`), D6 (`msearch`, the pattern this follows), the Test plan's server seam.

## Decisions
**D1 Op.** `grafana.query`: `connector: http-rest`, `site: grafana` (only `prod`), `method: POST`, `path: /api/ds/query`, params `queries` (array, required, `max_items: 10`), `from` and `to` (string, required, e.g. `now-1h`, `now`), `ds_query: {datasource_uids: [<uid>, ...]}`. Lands after EG0109 (needs `teleport_app` and `msearch`).

**D2 Body.** In `executeHttpConnector`, a `ds_query` op builds `json.Marshal({"queries": queries, "from": from, "to": to})` after the D3/D4 checks; `Content-Type: application/json` (the default). `queries` must hold 1..10 JSON objects (the count by `max_items` at validation, the object type here).

**D3 Allow-list.** Per query: `datasource` must be an object with a string `uid` in `datasource_uids` (else `query <i>: datasource uid not allowed` or `query <i>: datasource uid missing`). A top-level `datasourceId` key is checked first and answers `query <i>: datasourceId is not accepted; use datasource.uid`. A walk over the whole query object refuses any key equal (case-insensitive, `strings.EqualFold`) to `datasourceId`, and any such `datasource` key other than the top-level one (`query <i>: nested datasource reference not allowed`), so Grafana's legacy numeric id or an expression's inner reference cannot name another datasource. `__expr__` is refused unless listed.

**D4 Read-only guard.** `/api/ds/query` runs what the datasource backend accepts, and InfluxQL `SELECT … INTO` or Flux `to()` can write. So each query needs `rawQuery` to be the JSON bool `true` (any other value refused) and a string `query`; the query is split on `;` (empty parts dropped), each statement trimmed must start (case-insensitive) with `SELECT` or `SHOW`, and no statement may contain the word `INTO` (`INTO\b`, case-insensitive, no leading boundary because InfluxQL reads `1INTO` as a number then `INTO`; also inside quotes: a false refusal is acceptable). Builder-mode and Flux queries are refused (`query <i>: only raw InfluxQL SELECT/SHOW is allowed`). Defence in depth: the owner confirms in the live step that the listed datasource's Influx credentials are read-only, recorded in the e2e note. Rejected: trusting the datasource credentials alone (not visible to egw).

Review round 1: `|>` anywhere in the text (also inside an InfluxQL regex or string literal: a false refusal) and a `rawSql` key are refused; owner 2026-12-21 confirmed the InfluxDB datasource user is read-only.

**D5 Load.** `ds_query` with another connector, method or path, an empty uid list, missing params, or a `body_template`/`msearch`/`multipart` is refused at ops load. `queries`, `from`, `to` are skipped when building the query string (as EG0109 D6 does for `msearch`). As built, the load check is stricter: `queries` must be a required array with `max_items` from 1 to 10, `from` and `to` required strings, and a slack site or a file content handler is refused too. Review round 1 added the same guards to `?dry_run=true` (`handleDryRun`), so a refused query is never answered "allow".

**D6 Encoding.** Params are decoded into `interface{}`, so numbers are float64; integers up to 2^53 round-trip exactly, enough for every Grafana query field used here. HTML escaping in `json.Marshal` is valid JSON; no change.

## Test plan
`go run ./cmd/tools/gotest2junit -race -count=1 ./internal/policy/ ./internal/server/`
1. Acceptance 1: `internal/server` `TestGrafanaQueryDatasourceAllowList` (stub upstream behind the EG0109 server seam: an allowed raw `SELECT` is forwarded with the exact body and no params in the URL, `intervalMs: 1000` round-trips; refused with no request: another uid, a missing uid, `datasource` as a string, `datasourceId` at the top or nested, a nested `datasource`, `__expr__` not listed, `queries` not an array, a non-object item, empty or 11 queries, `from` not a string); `TestGrafanaQueryReadOnlyGuard` (`SELECT … INTO`, `select x into y`, `DROP`, `DELETE`, a Flux query, builder mode without `rawQuery`, `rawQuery: "true"` (a string), a `DatasourceID` case variant, `SELECT 1; DROP x` refused; `SHOW MEASUREMENTS` and two SELECTs allowed); `TestGrafanaQueryResponseLimit` (over-limit answer: the existing http-rest error, the reply audited); `internal/policy` `TestLoadDsQuery` (refused on GET, another path, a non-http-rest connector, an empty list, missing params, with a body_template, multipart or msearch).
2. Acceptance 2: live e2e on the branch build deployed to the service: `grafana.query` returns a frame from a listed InfluxDB datasource; the owner confirms that datasource's credentials are read-only; recorded `test.kind=e2e`.

## Not changed
The tunnel (EG0109); other ops. Docs: `.ai/OPERATIONS.md` (`ds_query`), the operations sample (`grafana.query`), `docs/TELEPORT.md` app tunnel section (the op list).
