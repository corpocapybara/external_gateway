# EG0123 design: a deploy refuses config hunks nobody claimed

## Decisions in brief

- D1: `config.<x>.yaml` and `operations.<x>.yaml` are gitignored, so git cannot say which hunk belongs to which todo.
  The deployer names the hunks of the change by id; every other hunk stops the deploy and is printed (D1).
- D2: hunks come from the normalised staged text against the normalised installed text; an id covers the file, the place
  in the installed file and the changed lines, so a hunk edited or fused after it was listed is refused. A comparison
  that cannot run refuses the deploy (D2).
- D3: the check runs before any service stops; `-ListHunks` prints the hunks without administrator rights, build or deploy (D3).
- D4: `-File <x>/operations.yaml` deploys one config file with the installed `egw.exe`: the case of the incident, which
  had only hand-written copy scripts until now (D4).
- D5: the owner's own Re-deploy click in egw-desktop passes `-AllHunks` and keeps deploying everything; the two scripts
  that call `update.ps1` claim only their own hunk or pass on the caller's claims (D5).

## Acceptance

The six items of the todo, in short:

1. An unclaimed hunk in a config or operations file stops the deploy before anything changes and is printed with file, id
   and text; with every hunk claimed, or `-AllHunks`, it deploys.
2. Claims fail closed: unknown or outdated id, `-Hunks` with `-AllHunks`, a comparison that cannot run.
3. `-File` deploys one file, checked with the installed exe, and restarts one gateway.
4. `-ListHunks` prints every pending hunk and changes nothing.
5. The three callers: egw-desktop claims all, `set-gitlab-token.ps1` its own line only, `Provision-Slack.ps1` passes `-Hunks` on.
6. `.ai/DEVELOPMENT.md` and `AGENTS.md` describe the four parameters.

## Anchors

- `deploy/update.ps1`; `deploy/deploylib.ps1`: `Copy-EgwDeployStage`, `Assert-EgwConfigs`, `Invoke-EgwWithServiceRestore`.
- `deploy/workspaces.ps1`: `Get-EgwWorkspaces`.
- `deploy/update_windows_test.go`: `runUpdateServices`, `assertNothingDeployed`; `deploy/deploylib_windows_test.go`: `runPS`,
  `TestUpdateScriptWiring`.
- `cmd/egw-desktop/elevate.go`: `doHelper`; `cmd/egw-desktop/gateway.go`: `normalizedEqual`;
  `cmd/egw-desktop/elevate_test.go`: `TestDeployRechecksAfterFailure`.
- `deploy/set-gitlab-token.ps1`; `tools/slack-provision/Provision-Slack.ps1`: `Assert-Admin`, the `$Deploy` block.
- `.ai/DEVELOPMENT.md` "Deploying"; `AGENTS.md` "Build & Deploy"; `tools/slack-provision/README.md`.
- New in `deploy/deploylib.ps1`: `Get-EgwPendingHunks`, `Assert-EgwHunks`, `Select-EgwOwnHunk`.

## Decisions

**D1 - claimed by id.** `update.ps1 -Hunks <id>[,<id>...]` names the hunks that belong to the change being deployed. Each
value is split on commas, since `powershell -File` hands over `a,b` as one string; ids start with a letter, since an
unquoted `00123456` would arrive as a number. One pending hunk without a claim refuses the deploy: every such hunk is
printed with file, id and text, then `hunks not claimed: <file> <id>, ...; nothing deployed`. A claimed id that matches no
pending hunk refuses too (a typo, or the text changed since it was listed). No pending hunk needs no claim. `-AllHunks`
claims everything; with `-Hunks` it is an error.
Rejected: a patch file as the claim (the deployer would write it from the same diff, with more to get wrong); committing
the live config files (they are gitignored on purpose); deploying only the claimed hunks (the result is a text nobody
has, and acceptance asks for a stop). To deploy while a foreign hunk is pending in the same file, run the script with
`-File` from a checkout whose copy of the file is the installed one plus the own hunk.

**D2 - what a hunk is.** `Get-EgwPendingHunks` in `deploylib.ps1` writes both texts normalised to temp files: BOM,
trailing blanks per line and blank lines at the end removed, every line break (CRLF, a lone CR) a line feed, one final
line feed. A file that is not UTF-8 is read byte by byte under a line saying so, so it equals no UTF-8 file. So these are no difference. It
runs `git -c core.autocrlf=false -c core.safecrlf=false diff --no-index --text -U0` (no line-end warning) on them with every option a user's git config
could change pinned (`--no-ext-diff --no-textconv --no-color --diff-algorithm=myers --indent-heuristic
--inter-hunk-context=0 --src-prefix=a/ --dst-prefix=b/`), and `--output` to a file that is read as UTF-8, so the
console code page changes neither text nor id. A missing installed file is compared as an empty one: one hunk. Exit code
0 means equal and 1 different; any other code, no git, or 1 without a parsed hunk refuses the deploy. The id is `h` and
the first 8 hex digits of the SHA-256 over `<x>/<file>` in lower case, the hunk's place in the installed file and its `-`/`+` lines:
two equal hunks in one file get two ids, and a hunk elsewhere in the source file does not change an id. The printed text
is the config text of a hunk; secrets are `secret://` references there, and token hashes are not tokens.

**D3 - order.** Build, stage, `Assert-EgwHunks`, `Assert-EgwConfigs`, then the unchanged stop, copy and start. The staged
files are the ones compared and the ones deployed, so an edit to the source after the check is not deployed. An installed
file that egw-desktop's Publish changes in the seconds between check and copy is overwritten, as before.
`-ListHunks` stages the config files, prints the hunks and ends: no build, no exe (`Copy-EgwDeployStage` takes `-Exe` as
optional), no service; it wins over `-Hunks` and `-AllHunks`, and with `-File` lists that file only. It only reads the install
dir, so an agent lists the hunks before the owner gets a UAC prompt.

**D4 - one file.** `-File <x>/config.yaml` or `-File <x>/operations.yaml` skips the build and the exe copy, stages the
installed `egw.exe`, that workspace's named source file and the installed copy of the other file, checks that pair, then
stops, copies and starts only `egw-<x>`. An unknown workspace or file name, an empty `-File`, and a missing installed `egw.exe` or other
file, are errors. The other file's pending hunks are not looked at: they are not deployed.

**D5 - callers.** `doHelper` "deploy" adds `-AllHunks`: the button's confirmation says it deploys every workspace config,
and the hunks land in `last-deploy.log`. `set-gitlab-token.ps1` appends one `admin_token_sha256` line; before it writes
anything it runs `Assert-EgwHunks` on that config file with no claim, so a hunk already pending there stops it with
nothing changed. It deploys with `-File <x>/config.yaml`, so other files' hunks neither go live nor stop it. After the write
`Select-EgwOwnHunk` returns the id of the one hunk whose only non-blank changed line is that line, and throws when there
is none (another line at the end of the file fused with it); that id goes to `-Hunks`. With the hash already in the
config the script deploys nothing, so it checks nothing. `Provision-Slack.ps1` changes no
config; it gets `-Hunks` and passes it to `update.ps1` and, comma-joined and only when given, to its own restart in pwsh.

## Test plan

1. `deploy` `TestUpdateRefusesUnclaimedHunk`: with one operations hunk unclaimed, then one config hunk unclaimed, the output
   names its file, id and text and not the claimed ones as unclaimed, no service call, installed files unchanged; with all
   claimed in one comma-joined string it deploys. The existing `update.ps1` tests deploy with `-AllHunks`.
2. `deploy` `TestAssertHunks`: unclaimed, unknown id, `-Hunks` with `-AllHunks`, comma-joined, none pending. `deploy`
   `TestPendingHunks`: line ends, trailing blanks, BOM and blank lines at the end give no hunk; a NUL byte does; equal
   hunks get two ids; an id survives an unrelated hunk above it and changes with its text or when a neighbour fuses with it;
   missing installed file; non-ASCII text; a git that is missing and one that fails both throw; a user git config with
   `diff.noprefix`, `color.ui=always` and `diff.context` changes no id.
3. `deploy` `TestUpdateOneFile`: with another workspace and the other file pending, only the named file changes, `egw.exe`
   is untouched and only that service stops and starts; an unclaimed hunk, a pair the installed exe refuses, an unknown
   workspace, an unknown file name and a missing installed exe deploy nothing.
4. `deploy` `TestUpdateListHunks`: hunks printed, the go stub not run, no service call, installed files unchanged, also
   with `-AllHunks`.
5. `cmd/egw-desktop` `TestDeployClaimsEveryHunk`: the script the helper runs gets `-AllHunks`. `deploy` `TestSelectOwnHunk`:
   the own line alone gives its id; fused with a foreign line at the end of the file it throws. `deploy`
   `TestCallersPassClaims` (parsed, as the scripts need administrator rights): `set-gitlab-token.ps1` asserts before its
   first write and passes the function's result to `-Hunks`; `Provision-Slack.ps1` passes `-Hunks` in both calls.
6. grep of the two docs.

## Not changed

- egw-desktop's Publish: the owner's click on one workspace whose drift the page shows.
- `provision.ps1`: the first install, which has no live file to compare with.
- The restart after a deploy; `POST /admin/reload` is not used by the script.
