<#
.SYNOPSIS
Roami portable launcher for Windows (self-contained release bundle).

.EXAMPLE
.\start.ps1           # Start Roami in background
.\start.ps1 fg        # Run in foreground
.\start.ps1 status    # Check running state and URLs
.\start.ps1 stop      # Stop background instance
.\start.ps1 restart   # Restart background instance
.\start.ps1 logs      # Follow log file
#>
param(
    [Parameter(Position = 0)]
    [ValidateSet("start", "fg", "stop", "restart", "status", "logs", "help")]
    [string]$Action = "start",
    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$ExtraArgs
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
$RoamiBin = Join-Path $Root "bin\roami.exe"
$RuntimeDir = Join-Path $Root "runtime"

if (-not (Test-Path $RoamiBin)) {
    throw "Missing executable: $RoamiBin"
}
if (-not (Test-Path $RuntimeDir)) {
    throw "Missing runtime directory: $RuntimeDir"
}

$env:PATH = "$(Join-Path $Root 'bin');$env:PATH"
$env:ROAMI_AGENT_RUNTIME = $RuntimeDir

$StateRoot = if ($env:ROAMI_DATA) { $env:ROAMI_DATA } elseif ($env:ROAMI_HOME) { $env:ROAMI_HOME } else { Join-Path $env:USERPROFILE ".roami" }
$RunDir = Join-Path $StateRoot "run"
$PidFile = Join-Path $RunDir "roami-portable.pid"
$LogFile = Join-Path $RunDir "roami-portable.log"
$ErrLogFile = Join-Path $RunDir "roami-portable.err.log"

function Get-RunningPid {
    if (-not (Test-Path $PidFile)) { return $null }
    $raw = (Get-Content -Path $PidFile -ErrorAction SilentlyContinue | Select-Object -First 1)
    if (-not $raw -or $raw -notmatch '^\d+$') { return $null }
    $proc = Get-Process -Id ([int]$raw) -ErrorAction SilentlyContinue
    if ($null -eq $proc) { return $null }
    return $proc.Id
}

function Ensure-Runtime {
    $req = Join-Path $RuntimeDir "requirements.txt"
    if (Test-Path $req) {
        Write-Host "==> Preparing bundled Python runtime..."
        & $RoamiBin agent setup --runtime-dir $RuntimeDir
        if ($LASTEXITCODE -ne 0) {
            throw "Bundled Python setup failed (exit $LASTEXITCODE)"
        }
    }
}

function Show-Urls {
    $bind = if ($env:ROAMI_WEB_BIND) { $env:ROAMI_WEB_BIND } else { "0.0.0.0:13579" }
    $port = ($bind -split ":")[-1]
    $tls = if ($env:ROAMI_WEB_TLS) { $env:ROAMI_WEB_TLS.ToLower() } else { "1" }
    $scheme = if ($tls -in @("0", "off", "false", "no")) { "http" } else { "https" }
    Write-Host "  Local : ${scheme}://127.0.0.1:${port}"
    Write-Host "  Logs  : $LogFile"
}

function Stop-Roami {
    $pidVal = Get-RunningPid
    if ($null -eq $pidVal) {
        Remove-Item -Path $PidFile -Force -ErrorAction SilentlyContinue
        Write-Host "Roami is not running."
        return
    }
    Write-Host "==> Stopping Roami (pid $pidVal)..."
    Stop-Process -Id $pidVal -ErrorAction SilentlyContinue
    for ($i = 0; $i -lt 15; $i++) {
        if ($null -eq (Get-Process -Id $pidVal -ErrorAction SilentlyContinue)) { break }
        Start-Sleep -Seconds 1
    }
    if ($null -ne (Get-Process -Id $pidVal -ErrorAction SilentlyContinue)) {
        Stop-Process -Id $pidVal -Force -ErrorAction SilentlyContinue
    }
    Remove-Item -Path $PidFile -Force -ErrorAction SilentlyContinue
    Write-Host "Roami stopped."
}

switch ($Action) {
    "help" {
        Get-Help $MyInvocation.MyCommand.Path
    }
    "status" {
        $pidVal = Get-RunningPid
        if ($null -ne $pidVal) {
            Write-Host "Roami is running (pid $pidVal)"
            Show-Urls
            exit 0
        }
        Write-Host "Roami is not running."
        exit 1
    }
    "stop" {
        Stop-Roami
    }
    "restart" {
        Stop-Roami
        & $MyInvocation.MyCommand.Path start @ExtraArgs
    }
    "logs" {
        New-Item -ItemType Directory -Path $RunDir -Force | Out-Null
        if (-not (Test-Path $LogFile)) { New-Item -ItemType File -Path $LogFile | Out-Null }
        Get-Content -Path $LogFile -Tail 100 -Wait
    }
    "fg" {
        Ensure-Runtime
        & $RoamiBin @ExtraArgs
        exit $LASTEXITCODE
    }
    "start" {
        $existing = Get-RunningPid
        if ($null -ne $existing) {
            Write-Host "Roami is already running (pid $existing)."
            Show-Urls
            exit 0
        }
        Ensure-Runtime
        New-Item -ItemType Directory -Path $RunDir -Force | Out-Null
        Write-Host "==> Starting Roami..."
        $argList = if ($ExtraArgs) { $ExtraArgs } else { @() }
        $proc = Start-Process -FilePath $RoamiBin -ArgumentList $argList -WorkingDirectory $Root `
            -WindowStyle Hidden -RedirectStandardOutput $LogFile -RedirectStandardError $ErrLogFile -PassThru
        Set-Content -Path $PidFile -Value $proc.Id -Encoding Ascii
        $waitSecs = if ($env:ROAMI_START_WAIT_SECONDS) { [int]$env:ROAMI_START_WAIT_SECONDS } else { 45 }
        $ready = $false
        for ($i = 0; $i -lt $waitSecs; $i++) {
            if ($proc.HasExited) {
                Write-Error "Roami exited unexpectedly (exit $($proc.ExitCode)). Check $ErrLogFile"
                exit 1
            }
            & $RoamiBin agent installed-status *> $null
            if ($LASTEXITCODE -eq 0) {
                $ready = $true
                break
            }
            Start-Sleep -Seconds 1
        }
        if ($ready) {
            Write-Host "Roami is ready (pid $($proc.Id))."
        } else {
            Write-Host "Roami started (pid $($proc.Id)), still warming up."
        }
        Show-Urls
    }
}
