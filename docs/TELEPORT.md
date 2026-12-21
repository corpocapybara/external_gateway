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
        tsh_path: C:/tools/tsh.exe     # absolute, required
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
  whose login is not valid, one after another. Each login opens the SSO page in the console user's browser; the owner
  completes it. Returns `{"logins":[{"env","result":"ok|timed_out|failed","browser_opened","url?","detail?"}],
  "clusters":[...]}` once every login finished or timed out (default 180 s each). `url` is there only when the browser
  could not be opened. A second login while one runs is refused.
