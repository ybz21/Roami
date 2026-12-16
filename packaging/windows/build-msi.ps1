<#
.SYNOPSIS
Build a Per-User Windows .msi installer using WiX v5 from the canonical Windows bundle,
with an optional Authenticode signtool signing hook.
#>
param(
    [string]$Version = $(if ($env:ROAMI_BUILD_VERSION) { $env:ROAMI_BUILD_VERSION } else { "dev" }),
    [string]$Arch = "amd64",
    [string]$StageDir = "",
    [string]$ZipPath = "",
    [string]$OutDir = ""
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
Set-Location $Root

if (-not $OutDir) { $OutDir = Join-Path $Root "backend\dist" }
if (-not $StageDir -and -not $ZipPath) {
    $ZipPath = Join-Path $Root "backend\dist\roami-windows-$Arch.zip"
}

$Work = Join-Path ([System.IO.Path]::GetTempPath()) ("roami-msi-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $Work, $OutDir -Force | Out-Null

function Invoke-SignFile {
    param([string]$FilePath)
    if (-not $env:WINDOWS_SIGN_CERT_BASE64) { return }
    $signtool = Get-Command signtool.exe -ErrorAction SilentlyContinue
    if (-not $signtool) {
        $kits = Get-ChildItem "C:\Program Files (x86)\Windows Kits\10\bin\*\x64\signtool.exe" -ErrorAction SilentlyContinue | Sort-Object FullName -Descending | Select-Object -First 1
        if ($kits) { $signtool = $kits }
    }
    if (-not $signtool) {
        Write-Warning "WINDOWS_SIGN_CERT_BASE64 is set but signtool.exe was not found; leaving UNSIGNED."
        return
    }
    $pfx = Join-Path $Work "cert.pfx"
    if (-not (Test-Path $pfx)) {
        [System.IO.File]::WriteAllBytes($pfx, [System.Convert]::FromBase64String($env:WINDOWS_SIGN_CERT_BASE64))
    }
    $timestamp = if ($env:WINDOWS_TIMESTAMP_URL) { $env:WINDOWS_TIMESTAMP_URL } else { "http://timestamp.digicert.com" }
    $signArgs = @("sign", "/fd", "SHA256", "/f", $pfx, "/tr", $timestamp, "/td", "SHA256")
    if ($env:WINDOWS_SIGN_CERT_PASSWORD) {
        $signArgs += @("/p", $env:WINDOWS_SIGN_CERT_PASSWORD)
    }
    $signArgs += $FilePath
    & $signtool.FullName @signArgs
    if ($LASTEXITCODE -ne 0) { throw "signtool failed on $FilePath" }
}

try {
    if (-not $StageDir) {
        if (-not (Test-Path $ZipPath)) { throw "Windows bundle zip not found: $ZipPath" }
        $StageDir = Join-Path $Work "stage"
        Expand-Archive -Path $ZipPath -DestinationPath $StageDir -Force
    }
    if (-not (Test-Path (Join-Path $StageDir "bin\roami.exe"))) {
        throw "Stage directory missing bin\roami.exe: $StageDir"
    }
    # Never ship a pre-built venv inside MSI; SetupBundledPython builds it offline on target.
    $VenvInStage = Join-Path $StageDir "runtime\.venv"
    if (Test-Path $VenvInStage) { Remove-Item -Recurse -Force $VenvInStage }

    $RunNum = if ($env:GITHUB_RUN_NUMBER) { $env:GITHUB_RUN_NUMBER } else { "0" }
    $MsiVersion = (python (Join-Path $Root "scripts\build\release-version.py") $Version --field msi --run-number $RunNum).Trim()
    $FileVersion = (python (Join-Path $Root "scripts\build\release-version.py") $Version --field file --run-number $RunNum).Trim()

    if ($env:WINDOWS_SIGN_CERT_BASE64) {
        Invoke-SignFile (Join-Path $StageDir "bin\roami.exe")
        Invoke-SignFile (Join-Path $StageDir "bin\roami-term.exe")
    } else {
        Write-Host "UNSIGNED: WINDOWS_SIGN_CERT_BASE64 not set; skipping Authenticode signature."
    }

    $IconPath = Join-Path $Work "roami.ico"
    $SrcPng = Join-Path $Root "frontend\public\logo-mark-512.png"
    if (Test-Path $SrcPng) {
        $pyIcon = @"
import sys
from pathlib import Path
try:
    from PIL import Image
except ImportError:
    sys.exit(0)
img = Image.open(sys.argv[1]).convert("RGBA")
img.save(sys.argv[2], format="ICO", sizes=[(16,16),(32,32),(48,48),(64,64),(128,128),(256,256)])
"@
        python -c $pyIcon $SrcPng $IconPath 2>$null
    }

    $WixArch = if ($Arch -eq "arm64") { "arm64" } else { "x64" }
    $OutName = "Roami-$FileVersion-windows-$Arch.msi"
    $OutMsi = Join-Path $OutDir $OutName
    if (Test-Path $OutMsi) { Remove-Item -Force $OutMsi }

    $wixArgs = @(
        "build",
        (Join-Path $Root "packaging\windows\Roami.wxs"),
        "-arch", $WixArch,
        "-d", "MsiVersion=$MsiVersion",
        "-d", "StageDir=$StageDir",
        "-o", $OutMsi
    )
    if (Test-Path $IconPath) {
        $wixArgs += @("-d", "IconPath=$IconPath")
    }

    wix @wixArgs
    if ($LASTEXITCODE -ne 0) { throw "wix build failed" }

    if ($env:WINDOWS_SIGN_CERT_BASE64) {
        Invoke-SignFile $OutMsi
    }

    $Hash = (Get-FileHash -Path $OutMsi -Algorithm SHA256).Hash.ToLower()
    Set-Content -Path "$OutMsi.sha256" -Value "$Hash  $OutName" -Encoding Ascii
    Write-Host "built $OutMsi"
} finally {
    if (Test-Path $Work) { Remove-Item -Recurse -Force $Work -ErrorAction SilentlyContinue }
}
