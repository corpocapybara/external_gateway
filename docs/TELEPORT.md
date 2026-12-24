# Teleport logins (`teleport` connector)

Lets agents check and start the gateway machine owner's Teleport `tsh` logins (EG0107). tsh keeps its own
credentials in the user's profile; egw stores no secret for it.

## Config

```yaml
sites:
  teleport:
    environments:
      dev:
        host: teleport.example.com     # proxy host
        port: 443                      # default 443
        tsh_path: C:/tools/tsh.exe     # absolute, required, must exist (the login helper is egw.exe itself)
```

One environment per cluster. The gateway must run as LocalSystem: tsh runs as the user logged on at the console.

## Ops

```yaml
  teleport.status:
    connector: teleport
    site: teleport
    method: STATUS
  teleport.login:
    connector: teleport
    site: teleport
    method: LOGIN
    params:
      env: {type: string}
      timeout_seconds: {type: int, min: 30, max: 600}
```

- `teleport.status` `{env?}` → `{"clusters":[{"env","proxy","logged_in","valid","user","valid_until","login_command"}]}`.
  `valid` is `valid_until` after now.
- `teleport.login` `{env?, timeout_seconds?}`: with `env`, logs in that cluster even when valid; without, every cluster
  whose login is not valid, one after another. Each login opens a small login window on the owner's desktop (an Edge
  `--app` window, else a browser tab): user (prefilled), password, OTP code. egw starts its own `egw.exe
  teleport-login` helper as the desktop user; the helper runs `tsh login` under a pseudo console and types the password
  and code into tsh's prompts, so they never reach the gateway service, its logs or the agent. A wrong password or code
  shows tsh's error in the window and the owner can retry; Cancel or closing the window ends that login. Returns
  `{"logins":[{"env","result":"ok|cancelled|timed_out|failed","detail?"}],"clusters":[...]}` once every login finished
  (default 180 s each, 30..600). When the status read after the logins fails, `clusters` is `[]` and `status_error`
  says why; `logins` still reports what ran. A second login while one runs is refused.
- Status runs the first env's `tsh_path` (by env name): one `tsh status` lists every profile of the user.

## App tunnels (`teleport_app`, EG0109)

An `http-rest` environment can reach a Teleport app (e.g. Grafana) through a `tsh proxy app` tunnel the gateway runs:

```yaml
sites:
  grafana:
    environments:
      prod:
        teleport_app: {site: teleport, env: prod, app: prod-grafana}
```

`site` and `env` name a teleport environment (`host`, `tsh_path`) of the same workspace. No `base_url`, `proxy_host`
or token: Teleport identifies the owner to the app. Config load refuses `base_url` or `proxy_host` next to
`teleport_app` (a `secret_ref` is not refused: leave it out); an op of another connector, or a
`jira_attachment_content` or `slack_file_content` op, on such a site fails the start and `/admin/reload`.

- The first op checks the teleport login, runs `tsh apps login <app>`, then `tsh proxy app <app> --port <free port>`
  as the desktop user, in a kill-on-close job. The request goes out once tsh alone listens on `127.0.0.1:<port>` and
  `GET /api/health` answers 200 (15 s limit; a tsh that exits is retried on a new port, 3 tries).
- The tunnel stops 2 minutes after the last request finished, takes no new requests after 30 minutes (and stops once
  idle, at the latest 2 minutes later), and ends on service stop and config reload.
- An invalid login, a failed `apps login` or a redirect to Teleport's web login answers "call teleport.login with env
  <env>". A request that fails because tsh exited
  or the connection was refused, reset or dropped stops the tunnel and answers "tunnel to <app> closed; retry the op";
  a timeout or another error leaves the tunnel up and is reported as the upstream error. No reply carries the port or
  tsh output; why a start failed is in the gateway log.
- While a tunnel is up, tsh listens on `127.0.0.1:<port>` without authentication: any local process (agents
  included) can find the port and use the app with the owner's role, past the gateway's allow-list and audit. It is up
  only from an op until 2 minutes idle, 30 minutes at most (owner accepted 2026-12-21).
- `grafana.es` (`msearch.index_pattern`) limits only the search's target index. The query body is passed as given and
  can reference other indices the Grafana Elasticsearch datasource can read (terms lookup, lookup runtime fields,
  `more_like_this`, `indexed_shape`; owner accepted 2026-12-21).
- A pattern wider than one application's logs (`logs-*`) exposes every dataset of that name the datasource's
  user can read, e.g. database server logs: SQL text, personal data, IP addresses, whatever an application logged by
  mistake; the gateway checks only the requested name, so an alias of that name reads whatever it points at. What a search returns lands in the agent's transcript. Go no wider than the owner accepted (EG0116).
- `grafana.query` (`ds_query`, prod only) posts `/api/ds/query` to the listed datasources only, raw InfluxQL
  `SELECT`/`SHOW` without `INTO`; a `|>` in the text or a `rawSql` key is refused. On a datasource listed in
  `flux_datasource_uids` it takes Flux reads instead, under a guard of their own (EG0115). List only datasources with
  read-only credentials, a Flux one never in `datasource_uids`. Rules: `.ai/OPERATIONS.md` "ds_query".
