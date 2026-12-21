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
