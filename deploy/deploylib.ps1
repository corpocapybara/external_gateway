# Helpers for deploy\update.ps1. Dot-source this file. They take no real service or path of their
# own, so deploy\deploylib_windows_test.go can run them without stopping any gateway.

# Names of the services whose Status is Running, in input order. $Services holds objects with Name
# and Status (Get-Service output); $null entries (a service that is not installed) are skipped.
function Select-EgwRunningServices {
    param([object[]]$Services)
    @($Services | Where-Object { $_ -and "$($_.Status)" -eq 'Running' } | ForEach-Object { $_.Name })
}

# Copy-Item that waits out a locked destination: the SCM can report a service Stopped before its
# process has released egw.exe. Retries only an IOException that is not a missing file or folder,
# printing one line per retry, until $TimeoutSeconds have passed; then it throws, destination unchanged.
function Copy-EgwFileWithRetry {
    param(
        [Parameter(Mandatory)] [string]$Source,
        [Parameter(Mandatory)] [string]$Destination,
        [int]$TimeoutSeconds = 30,
        [int]$IntervalMilliseconds = 1000
    )
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ($true) {
        try {
            Copy-Item -LiteralPath $Source -Destination $Destination -Force -ErrorAction Stop
            return
        } catch [System.IO.FileNotFoundException], [System.IO.DirectoryNotFoundException] {
            throw
        } catch [System.IO.IOException] {
            if ((Get-Date) -ge $deadline) {
                throw "copy to $Destination still failing after $TimeoutSeconds s: $($_.Exception.Message)"
            }
            Write-Host "  $Destination locked, retrying..." -ForegroundColor Yellow
            Start-Sleep -Milliseconds $IntervalMilliseconds
        }
    }
}

# Copies the built egw.exe and each workspace's config and operations (trailing whitespace trimmed:
# Go's yaml.v3 parser rejects it) into $StageDir, laid out like the install dir, so the files that
# are checked are the files that get deployed. $Workspaces is Get-EgwWorkspaces output; with no $Exe
# only the config files are staged.
function Copy-EgwDeployStage {
    param(
        [string]$Exe,
        [Parameter(Mandatory)] [object[]]$Workspaces,
        [Parameter(Mandatory)] [string]$StageDir
    )
    New-Item -ItemType Directory -Path $StageDir -Force | Out-Null
    if ($Exe) { Copy-Item -LiteralPath $Exe -Destination (Join-Path $StageDir 'egw.exe') -ErrorAction Stop }
    foreach ($w in $Workspaces) {
        $dir = Join-Path $StageDir $w.X
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        foreach ($f in @(@($w.ConfigFile, 'config.yaml'), @($w.OpsFile, 'operations.yaml'))) {
            $txt = Get-Content -LiteralPath $f[0] -Raw -Encoding UTF8 -ErrorAction Stop
            $txt = $txt -replace '(?m)[\t ]+\r?$', ''
            [IO.File]::WriteAllText((Join-Path $dir $f[1]), $txt, [Text.UTF8Encoding]::new($false))
        }
    }
}

# The text of a config file as the hunk check compares it: no BOM, trailing blanks or blank lines at the
# end, one final line feed, and every line break a line feed (a lone CR is one to YAML too). A missing file
# is an empty text. A file that is not UTF-8 is read byte by byte under a line saying so, so it equals no UTF-8 file.
function Get-EgwNormalizedText {
    param([Parameter(Mandatory)] [string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    # Not ReadAllText: after a BOM it replaces bad bytes instead of throwing.
    $bytes = [IO.File]::ReadAllBytes($Path)
    try { $txt = [Text.UTF8Encoding]::new($false, $true).GetString($bytes) -replace '^\uFEFF', '' }
    catch [Text.DecoderFallbackException] { $txt = "# (not UTF-8)`n" + [Text.Encoding]::GetEncoding(28591).GetString($bytes) }
    $txt = $txt -replace "`r`n?", "`n"
    $txt = ($txt -replace '(?m)[\t ]+$', '').TrimEnd("`n")
    if ($txt) { "$txt`n" } else { '' }
}

# The hunks a deploy of $Staged over $Installed would change, each with File ($Name), Id, Lines (the
# -/+ lines) and Text. The id covers the file, the place in the installed file and the changed lines, so
# it changes when the hunk does. Throws when git cannot compare the files: no hunk must mean equal (EG0123).
function Get-EgwPendingHunks {
    param(
        [Parameter(Mandatory)] [string]$Name,
        [Parameter(Mandatory)] [string]$Installed,
        [Parameter(Mandatory)] [string]$Staged,
        [string]$Git = 'git'
    )
    if (-not (Get-Command $Git -CommandType Application -ErrorAction SilentlyContinue)) {
        throw "git not found, so $Name cannot be compared with the installed file; nothing deployed"
    }
    $tmp = Join-Path ([IO.Path]::GetTempPath()) "egw-hunks-$([guid]::NewGuid().ToString('N'))"
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        $utf8 = [Text.UTF8Encoding]::new($false)
        [IO.File]::WriteAllText("$tmp\installed", (Get-EgwNormalizedText $Installed), $utf8)
        [IO.File]::WriteAllText("$tmp\staged", (Get-EgwNormalizedText $Staged), $utf8)
        # Every option a user's git config or environment could change is pinned, so an id is the same in every shell.
        $gitOpts = $env:GIT_DIFF_OPTS
        $env:GIT_DIFF_OPTS = $null
        & $Git -c core.autocrlf=false -c core.safecrlf=false diff --no-index --text -U0 --no-ext-diff --no-textconv `
            --no-color --diff-algorithm=myers --indent-heuristic --inter-hunk-context=0 --src-prefix=a/ --dst-prefix=b/ `
            "--output=$tmp\diff" "$tmp\installed" "$tmp\staged" | Out-Null
        $code = $LASTEXITCODE
        $env:GIT_DIFF_OPTS = $gitOpts
        $global:LASTEXITCODE = 0 # git's 1 for "different" is no failure of the calling script
        if ($code -eq 0) { return }
        $hunks = @()
        if ($code -eq 1 -and (Test-Path -LiteralPath "$tmp\diff")) {
            $at = $null
            foreach ($line in [IO.File]::ReadAllText("$tmp\diff", $utf8).Split("`n")) {
                if ($line -match '^@@ -(\S+) \+\S+ @@') {
                    $at = [pscustomobject]@{ Place = $Matches[1]; Lines = [Collections.Generic.List[string]]::new() }
                    $hunks += $at
                } elseif ($at -and $line -match '^[-+]') { $at.Lines.Add($line) }
            }
        }
        if (-not $hunks) { throw "git diff failed on $Name (exit $code); nothing deployed" }
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
    $sha = [Security.Cryptography.SHA256]::Create()
    foreach ($h in $hunks) {
        $text = $h.Lines -join "`n"
        $hash = $sha.ComputeHash($utf8.GetBytes("$($Name.ToLowerInvariant())`n$($h.Place)`n$text"))
        # A letter first: PowerShell would read an unquoted 00123456 as a number.
        $id = 'h' + (($hash[0..3] | ForEach-Object { $_.ToString('x2') }) -join '')
        [pscustomobject]@{ File = $Name; Id = $id; Lines = $h.Lines.ToArray(); Text = $text }
    }
}

function Write-EgwHunk {
    param([Parameter(Mandatory)] $Hunk)
    Write-Host "$($Hunk.File) $($Hunk.Id)" -ForegroundColor Yellow
    foreach ($l in $Hunk.Lines) { Write-Host "  $l" }
}

# Throws unless every hunk of $Pending is claimed: by its id in $Claimed (each value may hold several,
# comma-separated) or by $All. A claimed id that is not pending throws too: the hunk changed since it was
# listed, or the id is a typo.
function Assert-EgwHunks {
    param([object[]]$Pending, [string[]]$Claimed, [switch]$All)
    $Pending = @($Pending | Where-Object { $_ })
    $ids = @($Claimed | ForEach-Object { "$_".Split(',') } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
    if ($All) {
        if ($ids) { throw "-Hunks and -AllHunks exclude each other; nothing deployed" }
        foreach ($h in $Pending) { Write-EgwHunk $h }
        return
    }
    $foreign = @($Pending | Where-Object { $ids -notcontains $_.Id })
    foreach ($h in $foreign) { Write-EgwHunk $h }
    $unknown = @($ids | Where-Object { @($Pending | ForEach-Object { $_.Id }) -notcontains $_ })
    $problems = @()
    if ($foreign) { $problems += "hunks not claimed: $(($foreign | ForEach-Object { "$($_.File) $($_.Id)" }) -join ', ')" }
    if ($unknown) { $problems += "no pending hunk has the id $($unknown -join ', ')" }
    if ($problems) { throw "$($problems -join '; '); nothing deployed" }
}

# The id of the one hunk of $Pending whose only changed line, blank ones aside, is the added $Line.
# Throws when there is none: another change at that place fused with it.
function Select-EgwOwnHunk {
    param([object[]]$Pending, [Parameter(Mandatory)] [string]$Line)
    foreach ($h in $Pending) {
        $changed = @($h.Lines | Where-Object { $_.Substring(1).Trim() })
        if ($changed.Count -eq 1 -and $changed[0] -ceq "+$Line") { return $h.Id }
    }
    throw "the line '$Line' is no hunk of its own in the pending changes; nothing deployed"
}

# Runs the staged egw.exe in --check-config mode on each staged workspace and throws, naming every
# workspace it refused. Any non-zero exit refuses, so an exe that does not know the flag does too.
function Assert-EgwConfigs {
    param(
        [Parameter(Mandatory)] [string]$StageDir,
        [Parameter(Mandatory)] [string[]]$Names
    )
    $exe = Join-Path $StageDir 'egw.exe'
    $bad = @()
    foreach ($x in $Names) {
        $dir = Join-Path $StageDir $x
        # The exe reports on stdout; its stderr is not redirected (PowerShell 5.1 would make errors of it).
        $lines = & $exe --check-config --config (Join-Path $dir 'config.yaml') --ops (Join-Path $dir 'operations.yaml')
        $code = $LASTEXITCODE
        foreach ($l in $lines) { Write-Host "  ${x}: $l" }
        if ($code -ne 0) { $bad += $x }
    }
    if ($bad) { throw "config check failed for $($bad -join ', '); nothing deployed" }
}

# Runs $Action; when it throws, starts each of $Services again (the gateways that were running before
# the deploy stopped them) and rethrows the original error. A start that fails is a warning, so the
# rest still start. $StartService is injectable for tests.
function Invoke-EgwWithServiceRestore {
    param(
        [string[]]$Services,
        [Parameter(Mandatory)] [scriptblock]$Action,
        [scriptblock]$StartService = { param($Name) Start-Service -Name $Name -ErrorAction Stop }
    )
    try {
        & $Action
    } catch {
        $failure = $_
        Write-Host "Deploy failed: $($failure.Exception.Message)" -ForegroundColor Red
        foreach ($name in $Services) {
            try {
                & $StartService $name
                Write-Host "  $name restarted on the previous files" -ForegroundColor Yellow
            } catch {
                Write-Warning "$name did not start again: $($_.Exception.Message)"
            }
        }
        throw $failure
    }
}
