# EG0114 design: the deploy checks config and ops against the new egw.exe before it stops anything

## Decisions in brief

- New mode `egw.exe --check-config --config <file> --ops <file>`: loads both files with the loaders the service uses and runs the same config-against-ops check, prints the result, exits 0 or 1; no service, port, log, audit or secret is touched (D1).
- The mode also refuses an op with a key this exe does not know (an op block from newer code), which a normal start ignores silently. Service start and `/admin/reload` stay as they are (D2).
- Unknown keys in the config file are not refused: `config.Load` accepts retired keys on purpose and live configs carry some (D2).
- `deploy\update.ps1` stages the built exe and every workspace's trimmed config and ops in a temp folder, checks them there, and deploys those same staged files (D3).
- One bad workspace refuses the whole deploy, before any service is stopped, because all workspaces share one `egw.exe` (D3).
- Any non-zero exit refuses, so an exe too old to know the flag (exit 2) refuses as well (D3).
- Proof: the real `update.ps1` runs in a temp checkout with service cmdlets replaced by recorders and an `egw.exe` built without `teleport` (D4).

## Acceptance

1. With an `egw.exe` whose connector list lacks `teleport`, a workspace whose ops name connector `teleport` makes `deploy\update.ps1` exit non-zero naming the workspace, the op and the connector; no service is stopped or started, and the installed `egw.exe`, `config.yaml` and `operations.yaml` keep their bytes.
2. The same run with an `egw.exe` that has the connector deploys the exe, config and ops.
3. `egw.exe --check-config` exits non-zero for an op with an unknown key (naming the key), for a config that does not load and for a pair a start refuses, and 0 for a valid pair.

## Anchors

- `cmd/egw/main.go` `main`, `resolveConfig`
- `internal/config/config.go` `Load`
- `internal/policy/registry.go` `NewRegistry`, `loadFromFile`, `OperationsConfig`; `internal/policy/connectors.go` `knownConnectors`
- `internal/server/teleport_app.go` `checkTeleportAppOps`; `New` and the `reload` case in `internal/server/server.go`, which run it
- `deploy/update.ps1`; `deploy/deploylib.ps1` `Copy-EgwFileWithRetry`, `Invoke-EgwWithServiceRestore`; `deploy/workspaces.ps1` `Get-EgwWorkspaces`
- `deploy/deploylib_windows_test.go` `TestUpdateScriptWiring`
- `.ai/DEVELOPMENT.md` "Deploying"

## Which deploy path is covered

The outage of 2026-12-21 began at 13:32 (first service start timeout at 13:32:20). How that exe was deployed is unknown. A second deploy at about 15:33:34, during the outage, matches `deploy\update.ps1`: the installed `egw.exe` had the size and time of the one in the repo root (`Copy-Item` keeps the time), the deployed config and ops were hash-equal to the main checkout's files, and the deployed config's own time was one second later, as the script's trim leaves it. It again put an exe without `teleport` beside ops naming it. This todo closes that path, the repo's one deploy script; a hand-written script that copies files itself is covered only if it runs `--check-config` (Not changed).

## Decisions

### D1. The check mode
Handled in `main` right after `flag.Parse`, before the log file is opened. `--config` and `--ops` are both required (no fallback to `config.example`). It runs `config.Load`, `policy.CheckOpsFile` (D2) and `server.CheckConfigOps`, the config-against-ops check that `server.New` and `/admin/reload` now call under that one name. An empty `audit.dir` is refused, since a start cannot create it. Whether a set folder can be created and the port is free depends on the machine and is not checked. The result goes to stdout as `config check: ok` or `config check failed: <error>`: Windows PowerShell 5.1 turns redirected native stderr into errors, so stdout is the safe channel.

### D2. What is refused
`policy.CheckOpsFile(path)` calls `NewRegistry` (unknown connector, unknown constraint type, bad shape), then decodes the file again into `OperationsConfig` with yaml.v3 `KnownFields(true)`. An older exe otherwise drops a newer op block without a word, which can drop a restriction with it. Making the normal load strict was rejected: a stray key would then stop a running gateway from starting, the outage this todo prevents. Measured 2026-12-22: the example ops and the two live ops files outside the fence decode strictly without error; two live configs do not (`server.listen_addr`, role `description`), so config stays non-strict. The third live ops file is fenced and was not measured: a stray key there refuses the deploy with its line and name, and the gateways keep running. An empty ops file passes, as at a start.

### D3. The deploy
After the build, `update.ps1` makes a temp stage folder holding `egw.exe` and `<x>\config.yaml`, `<x>\operations.yaml` with trailing whitespace trimmed (the trim moves here from after the copy). `Assert-EgwConfigs` in `deploylib.ps1` runs the staged exe on each pair, prints each failure, and throws `config check failed for <x>, ...; nothing deployed` when any exit code is not 0. Only then are services stopped and the staged files copied, so the checked bytes are the deployed bytes even if the checkout changes meanwhile. The stage folder has a random name and is removed in a `finally`, errors ignored. A missing config or ops file fails in the staging, also before any stop.

### D4. Test method
A Go test copies `deploy\*.ps1` to a temp checkout with one uniquely named workspace and a temp install dir holding old files. `-GoExe` is a stub that copies a prebuilt exe. The exe without the connector is built from the real source with `go build -overlay`, `teleport` removed from `knownConnectors`. `Get-Service`, `Stop-Service` and `Start-Service` are PowerShell functions that record their calls; the workspace name matches no installed service, so nothing real can be hit. Two workspaces run, the good one first, so a refusal proves that every workspace is checked.

## Test plan

- Acceptance 1: `TestUpdateRefusesUnknownConnector` (`deploy`)
- Acceptance 2: `TestUpdateDeploysCheckedConfig` (`deploy`), also asserting the deployed text is trimmed and the stage folder is gone
- Acceptance 3: `TestCheckConfig` (`cmd/egw`), `TestCheckOpsFile` (`internal/policy`)
- D3: `TestAssertConfigs` (`deploy`): every failing workspace is named; exit code 2 refuses
- D3, a missing ops file: `TestUpdateRefusesMissingOps` (`deploy`)
- Wiring: `TestUpdateScriptWiring` extended: the check stands before the restore wrapper

## Not changed

- `deploy\provision.ps1`: it generates the agent tokens after copying the configs, so a fresh config does not load before that step and cannot be checked up front. On existing workspaces it also swaps the exe unchecked; it is the (re)install script, not the deploy.
- egw-desktop "publish" (copies config and ops next to the installed exe, no exe swap): the same check with the installed exe is a follow-up todo in another bucket.
- Hand-written elevated deploy scripts: they can call `egw.exe --check-config` themselves; `.ai/DEVELOPMENT.md` says so.
- `update.ps1` still prints "Deploy done" and exits 0 when a gateway does not come up after the swap. Failing there would abort `set-gitlab-token.ps1` and `Provision-Slack.ps1` before they store their secret, so it needs its own todo (code review round 1).
