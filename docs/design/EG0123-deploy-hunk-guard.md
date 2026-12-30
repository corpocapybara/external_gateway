# EG0123 design: a deploy refuses config hunks nobody claimed

## Decisions in brief

- D1: `config.<x>.yaml` and `operations.<x>.yaml` are gitignored, so git cannot say which hunk belongs to which todo.
  The deployer names the hunks of the change by id; every other hunk stops the deploy and is printed (D1).
- D2: a hunk is compared on the staged text against the installed file; its id covers the file, its place in the
  installed file and its changed lines, so a hunk edited or fused with another one after it was listed is refused (D2).
- D3: the check runs before any service stops; `-ListHunks` prints the hunks without administrator rights, build or deploy (D3).
- D4: `-File <x>/operations.yaml` deploys one config file with the installed `egw.exe`: the case of the incident, which
  had only hand-written copy scripts until now (D4).
- D5: the owner's own Re-deploy click in egw-desktop passes `-AllHunks` and keeps deploying everything; the two scripts
  that call `update.ps1` claim only their own hunk or pass on the caller's claims (D5).

## Acceptance

1. A deploy whose config file differs from the installed file by a hunk that was not claimed stops before any service is
   stopped or file copied, and names the file, id and text of that hunk; with every hunk claimed it deploys.
2. `-File <x>/<config|operations>.yaml` deploys only that file, under the same check, and restarts only that gateway.
3. `-ListHunks` prints every pending hunk and changes nothing.
4. Re-deploy in egw-desktop still deploys every pending change; `set-gitlab-token.ps1` claims only the hunk it wrote.

## Anchors

- `deploy/update.ps1`; `deploy/deploylib.ps1`: `Copy-EgwDeployStage`, `Assert-EgwConfigs`, `Invoke-EgwWithServiceRestore`.
- `deploy/workspaces.ps1`: `Get-EgwWorkspaces`.
- `deploy/update_windows_test.go`: `runUpdateServices`, `assertNothingDeployed`; `deploy/deploylib_windows_test.go`: `runPS`,
  `TestUpdateScriptWiring`.
- `cmd/egw-desktop/elevate.go`: `doHelper`; `cmd/egw-desktop/elevate_test.go`: `TestDeployRechecksAfterFailure`.
- `deploy/set-gitlab-token.ps1`; `tools/slack-provision/Provision-Slack.ps1`: the `$Deploy` block.
- `.ai/DEVELOPMENT.md` "Deploying"; `AGENTS.md` "Build & Deploy"; `tools/slack-provision/README.md`.

## Decisions

**D1 - claimed by id.** `update.ps1 -Hunks <id>[,<id>...]` names the hunks that belong to the change being deployed. One
pending hunk without a claim refuses the deploy: `hunks not claimed: <file> <id>, ...; nothing deployed`, after each such
hunk was printed with its text. A claimed id that matches no pending hunk refuses too (a typo, or the text changed since
it was listed). No pending hunk needs no claim. `-AllHunks` claims everything; with `-Hunks` it is an error.
Rejected: a patch file as the claim (the deployer would write it from the same diff, with more to get wrong); committing
the live config files (they are gitignored on purpose); deploying only the claimed hunks (the result is a text nobody
has, and acceptance asks for a stop). To deploy while a foreign hunk is pending in the same file, run the script with
`-File` from a checkout whose copy of the file is the installed one plus the own hunk.

**D2 - what a hunk is.** `Get-EgwPendingHunks` in `deploylib.ps1` runs `git diff --no-index -U0` from the installed file
to the staged one, with fixed options (`--no-ext-diff --no-textconv --no-color --diff-algorithm=myers
--inter-hunk-context=0 --ignore-space-at-eol`) and its output written to a file that is read as UTF-8, so neither the
user's git config nor the console code page changes an id. Line ends and trailing blanks are not a difference, as in
egw-desktop's `normalizedEqual`. A missing installed file is compared as an empty one: one hunk. git's exit code 0 means
equal, 1 different; any other, or no git, refuses the deploy. The id is the first 8 hex digits of the SHA-256 over
`<x>/<file>`, the hunk's place in the installed file and its `-`/`+` lines: two equal hunks in one file get two ids, and
a hunk elsewhere in the source file does not change it.

**D3 - order.** Build, stage, `Assert-EgwHunks`, `Assert-EgwConfigs`, then the unchanged stop, copy and start. The staged
files are the ones compared and the ones deployed, so an edit to the source after the check is not deployed.
`-ListHunks` stages the config files, prints the hunks and ends: no build, no exe, no service. It reads the install dir
only, so an agent lists the hunks before the owner gets a UAC prompt.

**D4 - one file.** `-File <x>/config.yaml` or `-File <x>/operations.yaml` skips the build and the exe copy, stages the
installed `egw.exe`, that workspace's named source file and the installed copy of the other file, checks that pair, then
stops, copies and starts only `egw-<x>`. An unknown workspace or file name is an error. The other file's pending hunks are not
looked at: they are not deployed.

**D5 - callers.** `doHelper` "deploy" adds `-AllHunks`: the button's confirmation says it deploys every workspace config,
and the hunks land in `last-deploy.log`. `set-gitlab-token.ps1` writes one `admin_token_sha256` line and then claims the
hunk holding that hash; another pending hunk still stops it. `Provision-Slack.ps1` changes no config; it gets `-Hunks`
and passes it on.

## Test plan

1. `deploy` `TestUpdateRefusesUnclaimedHunk`: two pending hunks in one operations file, one claimed: the output names the
   other's file, id and text and not the claimed one as unclaimed, no service call, installed files unchanged; an unknown
   id is refused; with both claimed it deploys.
2. `deploy` `TestUpdateOneFile`: with another workspace and the other file pending, only the named file changes, `egw.exe`
   is untouched and only that service stops and starts; an unclaimed hunk in it is refused; a bad `-File` is an error.
3. `deploy` `TestUpdateListHunks`: hunks printed, no build, no service call, installed files unchanged.
4. `cmd/egw-desktop` `TestDeployClaimsEveryHunk`: the script the helper runs gets `-AllHunks`; `deploy`
   `TestSetGitlabTokenClaimsOwnHunk`: the claim expression of the script returns the id of the hash's hunk only.
5. `deploy` `TestPendingHunks`: line ends and trailing blanks give no hunk; equal hunks get two ids; an id survives an
   unrelated hunk above it; missing installed file; non-ASCII text; a git that fails refuses.

The existing `update.ps1` tests pass `-AllHunks`.

## Not changed

- egw-desktop's Publish: the owner's click on one workspace whose drift the page shows.
- `provision.ps1`: the first install, which has no live file to compare with.
- The restart after a deploy; `POST /admin/reload` is not used by the script.
