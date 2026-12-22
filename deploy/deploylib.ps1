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
# are checked are the files that get deployed. $Workspaces is Get-EgwWorkspaces output.
function Copy-EgwDeployStage {
    param(
        [Parameter(Mandatory)] [string]$Exe,
        [Parameter(Mandatory)] [object[]]$Workspaces,
        [Parameter(Mandatory)] [string]$StageDir
    )
    New-Item -ItemType Directory -Path $StageDir -Force | Out-Null
    Copy-Item -LiteralPath $Exe -Destination (Join-Path $StageDir 'egw.exe') -ErrorAction Stop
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
