# Quick deploy: rebuild egw.exe, check that it can load each workspace's config/ops, then copy all of
# them and restart services.
# A config or operations hunk that differs from the installed file is deployed only when it is claimed;
# any other one stops the deploy and is printed (EG0123):
#   -ListHunks            print the pending hunks with their ids; no build, no deploy, no administrator rights
#   -Hunks <id>[,<id>]    the hunks that belong to the change being deployed
#   -AllHunks             claim every pending hunk
#   -File <x>/operations.yaml (or <x>/config.yaml)   deploy that file only, with the installed egw.exe
# A misspelled parameter or a stray argument is an error, not a full deploy.
[CmdletBinding(PositionalBinding = $false)]
param(
    [string[]]$Hunks,
    [switch]$AllHunks,
    [switch]$ListHunks,
    [string]$File,
    [string]$InstallDir = "C:\Program Files\external_gateway",
    [string]$GoExe      = "C:\Program Files\Go\bin\go.exe"
)
$ErrorActionPreference = "Stop"
$BuildDir = Split-Path -Parent $PSScriptRoot
. "$PSScriptRoot\workspaces.ps1"
. "$PSScriptRoot\deploylib.ps1"

$ws = Get-EgwWorkspaces -BuildDir $BuildDir
$fileNames = 'config.yaml', 'operations.yaml'
$oneFile = $PSBoundParameters.ContainsKey('File') # so an empty -File is refused, not read as "all"
if ($oneFile) {
    if ($File -notmatch '^([^\\/]+)[\\/](config|operations)\.yaml$') {
        throw "-File is '$File', want <workspace>/config.yaml or <workspace>/operations.yaml; nothing deployed"
    }
    $x = $Matches[1]
    $leaf = "$($Matches[2]).yaml".ToLowerInvariant()
    $fileNames = @($leaf)
    $ws = @($ws | Where-Object { $_.X -eq $x })
    if (-not $ws) { throw "-File names the workspace '$x', which has no config.$x.yaml in $BuildDir; nothing deployed" }
    # The named file is checked next to the installed other one, the pair the gateway will start on.
    if ($leaf -eq 'config.yaml') { $ws[0].OpsFile = "$InstallDir\$($ws[0].X)\operations.yaml" }
    else { $ws[0].ConfigFile = "$InstallDir\$($ws[0].X)\config.yaml" }
    if (-not $ListHunks -and -not (Test-Path -LiteralPath "$InstallDir\egw.exe")) {
        throw "-File deploys onto the installed egw.exe, and $InstallDir has none; nothing deployed"
    }
}
$names = if ($oneFile) { "$($ws[0].X)/$leaf" } else { ($ws | ForEach-Object { $_.X }) -join ', ' }

$exe = if ($oneFile) { "$InstallDir\egw.exe" } else { "$BuildDir\egw.exe" }
if (-not $oneFile -and -not $ListHunks) {
    # Build before stopping anything, so a compile error leaves the running gateways alone.
    Write-Host "Building egw.exe..."
    & $GoExe -C $BuildDir build -o egw.exe ./cmd/egw/
    if ($LASTEXITCODE -ne 0) { throw "go build egw failed; nothing deployed" }
}

# The stage folder holds exactly the files deployed below.
$stage = Join-Path ([IO.Path]::GetTempPath()) "egw-deploy-$([guid]::NewGuid().ToString('N'))"
$files = @(foreach ($w in $ws) {
    foreach ($f in $fileNames) {
        [pscustomobject]@{ Name = "$($w.X)/$f"; Staged = "$stage\$($w.X)\$f"; Installed = "$InstallDir\$($w.X)\$f" }
    }
})
try {
    if ($ListHunks) { $exe = '' }
    Copy-EgwDeployStage -Exe $exe -Workspaces $ws -StageDir $stage
    $pending = @(foreach ($f in $files) { Get-EgwPendingHunks -Name $f.Name -Installed $f.Installed -Staged $f.Staged })
    if ($ListHunks) {
        foreach ($h in $pending) { Write-EgwHunk $h }
        Write-Host "$($pending.Count) pending hunks in $names; nothing deployed"
        return
    }
    Assert-EgwHunks -Pending $pending -Claimed $Hunks -All:$AllHunks

    # The new egw.exe must accept every workspace's files before anything is stopped: one naming a
    # connector or op key the exe lacks would leave its gateway down (EG0114).
    Write-Host "Checking configs against $exe..."
    Assert-EgwConfigs -StageDir $stage -Names @($ws | ForEach-Object { $_.X })

    # A failure from here to the start loop (stop timeout, egw.exe still locked, a config copy) starts the
    # gateways that were running again before the script throws, so a failed deploy never leaves them down.
    $running = Select-EgwRunningServices @($ws | ForEach-Object { Get-Service $_.Service -ErrorAction SilentlyContinue })
    Invoke-EgwWithServiceRestore -Services $running -Action {
        foreach ($w in $ws) {
            Stop-Service $w.Service -ErrorAction SilentlyContinue
            $svc = Get-Service $w.Service -ErrorAction SilentlyContinue
            if ($svc -and $svc.Status -ne 'Stopped') {
                Write-Host "Waiting for $($w.Service) to stop..."
                $svc.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(15))
            }
        }

        if (-not $oneFile) { Copy-EgwFileWithRetry -Source "$stage\egw.exe" -Destination "$InstallDir\egw.exe" }
        foreach ($f in $files) {
            $dir = Split-Path -Parent $f.Installed
            if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
            Copy-Item $f.Staged $f.Installed -Force
        }
    }
} finally {
    Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
}

$failed = @()
foreach ($w in $ws) {
    $svc = Get-Service $w.Service -ErrorAction SilentlyContinue
    if ($svc) {
        Start-Service $w.Service -ErrorAction SilentlyContinue
        Start-Sleep -Seconds 1
        $svc = Get-Service $w.Service -ErrorAction SilentlyContinue
        if ($svc -and $svc.Status -eq 'Running') {
            Write-Host "  $($w.Service) started" -ForegroundColor Green
        } else {
            Write-Host "  $($w.Service) failed to start" -ForegroundColor Red
            $failed += $w.Service
        }
    } else {
        Write-Host "  $($w.Service) not installed, skipping" -ForegroundColor Yellow
    }
}

if ($failed) {
    # exit, not throw: a script that calls this one with & goes on and finds 1 in $LASTEXITCODE (EG0119).
    Write-Host "Deploy failed: files copied, but not running: $($failed -join ', ')" -ForegroundColor Red
    exit 1
}
Write-Host "Deploy done: $names" -ForegroundColor Green
