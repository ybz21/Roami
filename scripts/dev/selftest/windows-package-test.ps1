<#
.SYNOPSIS
End-to-end smoke test on Windows for both the portable .zip bundle and the Per-User .msi installer.
#>
param(
    [Parameter(Mandatory = $true)]
    [string]$ZipPath,
    [string]$MsiPath = ""
)

$ErrorActionPreference = "Stop"

# 1. Portable .zip + start.ps1 smoke test
$Work = Join-Path ([System.IO.Path]::GetTempPath()) ("roami-win-selftest-" + [System.Guid]::NewGuid().ToString("N"))
$AppDir = Join-Path $Work "app"
$HomeDir = Join-Path $Work "home"
New-Item -ItemType Directory -Path $AppDir, $HomeDir -Force | Out-Null

try {
    Expand-Archive -Path $ZipPath -DestinationPath $AppDir -Force
    if (-not (Test-Path (Join-Path $AppDir "start.ps1"))) { throw "Missing start.ps1 in zip" }
    if (-not (Test-Path (Join-Path $AppDir "start.cmd"))) { throw "Missing start.cmd in zip" }
    if (-not (Test-Path (Join-Path $AppDir "bin\roami.exe"))) { throw "Missing bin\roami.exe in zip" }

    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    $port = $listener.LocalEndpoint.Port
    $listener.Stop()

    $cfg = Join-Path $HomeDir "config.yaml"
    Set-Content -Path $cfg -Value "web:`n  bind: `"127.0.0.1:$port`"`n  tls: false`n" -Encoding Ascii
    $env:ROAMI_HOME = $HomeDir
    $env:ROAMI_DATA = $HomeDir
    $env:ROAMI_CONFIG = $cfg
    $env:ROAMI_WEB_BIND = "127.0.0.1:$port"
    $env:ROAMI_WEB_TLS = "0"

    & (Join-Path $AppDir "start.ps1") start
    if ($LASTEXITCODE -ne 0) { throw "portable start.ps1 start failed" }
    & (Join-Path $AppDir "start.ps1") status
    if ($LASTEXITCODE -ne 0) { throw "portable start.ps1 status failed" }
    & (Join-Path $AppDir "bin\roami.exe") agent installed-status
    if ($LASTEXITCODE -ne 0) { throw "portable installed-status failed" }
    & (Join-Path $AppDir "start.ps1") stop
    Write-Host "Portable Windows .zip smoke test passed."
} finally {
    if (Test-Path (Join-Path $AppDir "start.ps1")) {
        & (Join-Path $AppDir "start.ps1") stop *> $null
    }
    Remove-Item Env:ROAMI_HOME, Env:ROAMI_DATA, Env:ROAMI_CONFIG, Env:ROAMI_WEB_BIND, Env:ROAMI_WEB_TLS -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $Work -ErrorAction SilentlyContinue
}

# 2. MSI silent install, probe, and uninstall preserving ~/.roami
if ($MsiPath) {
    $DataDir = Join-Path $env:USERPROFILE ".roami"
    New-Item -ItemType Directory -Path $DataDir -Force | Out-Null
    $Sentinel = Join-Path $DataDir "msi-selftest-sentinel.txt"
    Set-Content -Path $Sentinel -Value "keep" -Encoding Ascii

    $InstallLog = Join-Path ([System.IO.Path]::GetTempPath()) "roami-msi-install.log"
    $p = Start-Process msiexec.exe -ArgumentList @("/i", "`"$MsiPath`"", "/qn", "/l*v", "`"$InstallLog`"") -Wait -PassThru
    if ($p.ExitCode -ne 0) {
        Get-Content $InstallLog -Tail 80 | Out-Host
        throw "msiexec install failed (exit $($p.ExitCode))"
    }

    $InstalledDir = Join-Path $env:LOCALAPPDATA "Programs\Roami"
    $InstalledExe = Join-Path $InstalledDir "bin\roami.exe"
    if (-not (Test-Path $InstalledExe)) { throw "MSI did not install $InstalledExe" }
    & $InstalledExe version
    if ($LASTEXITCODE -ne 0) { throw "installed roami.exe version failed" }
    & $InstalledExe agent install-probe --runtime-dir (Join-Path $InstalledDir "runtime")
    if ($LASTEXITCODE -ne 0) { throw "installed roami.exe install-probe failed" }

    $UninstallLog = Join-Path ([System.IO.Path]::GetTempPath()) "roami-msi-uninstall.log"
    $u = Start-Process msiexec.exe -ArgumentList @("/x", "`"$MsiPath`"", "/qn", "/l*v", "`"$UninstallLog`"") -Wait -PassThru
    if ($u.ExitCode -ne 0) {
        Get-Content $UninstallLog -Tail 80 | Out-Host
        throw "msiexec uninstall failed (exit $($u.ExitCode))"
    }
    if (-not (Test-Path $Sentinel)) { throw "MSI uninstall deleted user ~/.roami data!" }
    Remove-Item -Force $Sentinel -ErrorAction SilentlyContinue
    Write-Host "Windows .msi install/probe/uninstall lifecycle test passed."
}
