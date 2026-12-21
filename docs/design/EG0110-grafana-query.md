# EG0110 design: grafana.query: read-only /api/ds/query through the Teleport tunnel, datasource allow-list

## Decisions in brief
- D1: `grafana.query` is an http-rest POST op on the EG0109 grafana site (same `teleport_app` tunnel), fixed path `/api/ds/query` (§D1).
- D2: new op block `ds_query: {datasource_uids: [...]}`; the body is built by egw from params `queries` (array of objects, 1..10), `from`, `to` (strings) with `json.Marshal`; no `body_template` (§D2).
- D3: every query must carry `datasource.uid` in the allow-list; a query without one, or with another uid, refuses the request before it is sent (§D3).
- D4: load check: `ds_query` only on http-rest POST with path `/api/ds/query`, a non-empty uid list, params `queries`, `from`, `to` declared; `queries`/`from`/`to` stay off the query string (§D4).
- D5: read-only by construction: `/api/ds/query` only runs queries, and the allow-list keeps it to the listed (read) datasources; the uids are set in the workspace ops file after a read-only `/api/datasources` look during the build (§D5).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. grafana.query posts `/api/ds/query` (queries, from, to) through the tunnel; every `datasource.uid` in the allow-list, missing uid refused; normal limits.
2. Live: deployed; a metrics frame through the running gateway.

## Anchors
- `internal/policy/registry.go`: `Operation`, `loadFromFile`.
- `internal/server/server.go`: `executeHttpConnector` (the query-string loop, body building).
- `docs/design/EG0109-grafana-teleport-tunnel.md`: D1 (`teleport_app`), D6 (`msearch`, the pattern this follows).

## Decisions
**D1 Op.** `grafana.query`: `connector: http-rest`, `site: grafana`, `method: POST`, `path: /api/ds/query`, params `queries` (array, required), `from` and `to` (string, required, e.g. `now-1h`, `now`), `ds_query: {datasource_uids: [<uid>, ...]}`.

**D2 Body.** `json.Marshal({"queries": queries, "from": from, "to": to})`; `Content-Type: application/json` (the default). `queries` must be an array of 1 to 10 JSON objects; anything else is refused.

**D3 Allow-list.** For each query: `datasource` must be an object with a string `uid` in `datasource_uids`; otherwise `query <i>: datasource uid not allowed` (the uid is echoed, nothing else). Grafana's expression datasource (`__expr__`) is refused unless listed.

**D4 Load.** `ds_query` with another connector, method or path, an empty uid list, missing params, or a `body_template`/`msearch`/`multipart` is refused at ops load. The three params are skipped when building the query string (as EG0109 D6 does for `msearch`).

**D5 Scope.** Prod only (the grafana site has only `prod`). The uid list is workspace data (ops file, not committed for the real workspace; the sample uses a placeholder). Response: http-rest's existing size limit, audit and shaping.

## Test plan
`go run ./cmd/tools/gotest2junit -race -count=1 ./internal/policy/ ./internal/server/`
1. Acceptance 1: `internal/server` `TestGrafanaQueryDatasourceAllowList` (stub upstream behind the EG0109 test seam: an allowed uid is forwarded with the exact body and no params in the URL; another uid, a missing uid, a non-object datasource, `queries` not an array, empty or 11 queries refused with no request); `internal/policy` `TestLoadDsQuery` (refused on GET, another path, empty list, missing params, with a body_template).
2. Acceptance 2: live e2e on the branch build deployed to the service: `grafana.query` returns a frame from a listed InfluxDB datasource; recorded `test.kind=e2e`.

## Not changed
The tunnel (EG0109); other ops. Docs: `.ai/OPERATIONS.md` (`ds_query`), the operations sample (`grafana.query`), `docs/TELEPORT.md` app tunnel section (the op list).
