# Quick deploy: rebuild egw.exe, check that it can load each workspace's config/ops, then copy all of
# them and restart services.
param(
    [string]$InstallDir = "C:\Program Files\external_gateway",
    [string]$GoExe      = "C:\Program Files\Go\bin\go.exe"
)
$ErrorActionPreference = "Stop"
$BuildDir = Split-Path -Parent $PSScriptRoot
. "$PSScriptRoot\workspaces.ps1"
. "$PSScriptRoot\deploylib.ps1"

$ws = Get-EgwWorkspaces -BuildDir $BuildDir
$names = ($ws | ForEach-Object { $_.X }) -join ', '

# Build before stopping anything, so a compile error leaves the running gateways alone.
Write-Host "Building egw.exe..."
& $GoExe -C $BuildDir build -o egw.exe ./cmd/egw/
if ($LASTEXITCODE -ne 0) { throw "go build egw failed; nothing deployed" }

# The stage folder holds exactly the files deployed below.
$stage = Join-Path ([IO.Path]::GetTempPath()) "egw-deploy-$([guid]::NewGuid().ToString('N'))"
try {
    # The new egw.exe must accept every workspace's files before anything is stopped: one naming a
    # connector or op key the exe lacks would leave its gateway down (EG0114).
    Write-Host "Checking configs against the new egw.exe..."
    Copy-EgwDeployStage -Exe "$BuildDir\egw.exe" -Workspaces $ws -StageDir $stage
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

        Copy-EgwFileWithRetry -Source "$stage\egw.exe" -Destination "$InstallDir\egw.exe"
        foreach ($w in $ws) {
            $dir = Join-Path $InstallDir $w.X
            if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
            Copy-Item "$stage\$($w.X)\config.yaml"     "$dir\config.yaml"     -Force
            Copy-Item "$stage\$($w.X)\operations.yaml" "$dir\operations.yaml" -Force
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
