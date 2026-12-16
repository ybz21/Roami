<#
.SYNOPSIS
Build the canonical complete Windows bundle (roami.exe + roami-term.exe + standalone Python + offline wheels + start.ps1/start.cmd)
and package it as backend/dist/roami-windows-amd64.zip (+ .sha256).
#>
param(
    [string]$Version = $(if ($env:ROAMI_BUILD_VERSION) { $env:ROAMI_BUILD_VERSION } else { "dev" }),
    [string]$Arch = "amd64",
    [string]$OutDir = "",
    [string]$StageOut = "",
    [switch]$SkipFrontend
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
Set-Location $Root

if (-not $OutDir) { $OutDir = Join-Path $Root "backend\dist" }
$Target = "windows-$Arch"
$Asset = "roami-$Target"
$PythonVersion = "3.12.13"
$Channel = if ($env:ROAMI_BUILD_CHANNEL) { $env:ROAMI_BUILD_CHANNEL } else { "release" }

$WebUIDist = Join-Path $Root "internal\webui\site"
$FrontendDist = Join-Path $Root "frontend\dist"

function Restore-WebUIPlaceholder {
    if (Test-Path $WebUIDist) { Remove-Item -Recurse -Force $WebUIDist }
    New-Item -ItemType Directory -Path $WebUIDist -Force | Out-Null
    Set-Content -Path (Join-Path $WebUIDist ".gitkeep") -Value "keep" -Encoding Ascii
}

$Work = Join-Path ([System.IO.Path]::GetTempPath()) ("roami-win-bundle-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $Work -Force | Out-Null

try {
    if (-not $SkipFrontend -and $env:SKIP_FRONTEND -ne "1") {
        Push-Location (Join-Path $Root "frontend")
        try {
            npm ci
            npm run build
        } finally {
            Pop-Location
        }
    }
    if (-not (Test-Path (Join-Path $FrontendDist "index.html"))) {
        throw "frontend/dist is not built"
    }

    if (Test-Path $WebUIDist) { Remove-Item -Recurse -Force $WebUIDist }
    New-Item -ItemType Directory -Path $WebUIDist -Force | Out-Null
    Copy-Item -Path (Join-Path $FrontendDist "*") -Destination $WebUIDist -Recurse -Force

    $PackageDir = Join-Path $Work "package"
    $BinDir = Join-Path $PackageDir "bin"
    $RuntimeDir = Join-Path $PackageDir "runtime"
    $WheelsDir = Join-Path $RuntimeDir "wheels"
    New-Item -ItemType Directory -Path $BinDir, $WheelsDir, $OutDir -Force | Out-Null

    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = $Arch
    $LdFlags = "-X main.version=$Version -X main.buildChannel=$Channel"
    go build -ldflags $LdFlags -o (Join-Path $BinDir "roami.exe") ./cmd/roami
    if ($LASTEXITCODE -ne 0) { throw "go build ./cmd/roami failed" }
    go build -o (Join-Path $BinDir "roami-term.exe") ./cmd/roami-term
    if ($LASTEXITCODE -ne 0) { throw "go build ./cmd/roami-term failed" }

    $PythonStore = if ($env:UV_PYTHON_INSTALL_DIR) { $env:UV_PYTHON_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "roami-build\python" }
    uv python install $PythonVersion --install-dir $PythonStore --no-bin
    if ($LASTEXITCODE -ne 0) { throw "uv python install failed" }
    $env:UV_PYTHON_INSTALL_DIR = $PythonStore
    $PythonExe = (uv python find --managed-python --no-python-downloads $PythonVersion).Trim()
    if (-not $PythonExe -or -not (Test-Path $PythonExe)) { throw "Failed to locate managed Python $PythonVersion" }

    $env:ROAMI_AGENT_PRODUCT_BUNDLE = "1"
    uv build --wheel --out-dir $WheelsDir agent-runtime
    if ($LASTEXITCODE -ne 0) { throw "uv build agent-runtime failed" }

    $ReqLock = Join-Path $RuntimeDir "requirements.lock.txt"
    uv export --project agent-runtime --frozen --no-dev --no-emit-project --format requirements.txt --output-file $ReqLock | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "uv export failed" }

    uv run --no-project --python $PythonExe --with pip==25.3 python -m pip wheel `
        --require-hashes --no-cache-dir --only-binary=:all: `
        --wheel-dir $WheelsDir -r $ReqLock
    if ($LASTEXITCODE -ne 0) { throw "pip wheel failed" }

    Copy-Item -Path (Join-Path $Root "agent-runtime\pyproject.toml") -Destination (Join-Path $RuntimeDir "pyproject.toml") -Force
    Copy-Item -Path (Join-Path $Root "packaging\portable\start.ps1") -Destination (Join-Path $PackageDir "start.ps1") -Force
    Copy-Item -Path (Join-Path $Root "packaging\portable\start.cmd") -Destination (Join-Path $PackageDir "start.cmd") -Force

    $Commit = (git rev-parse HEAD 2>$null)
    if (-not $Commit) { $Commit = "unknown" }

    uv run --no-project --python $PythonExe python (Join-Path $Root "scripts\build\agent-bundle-manifest.py") `
        $PackageDir $PythonExe $Version $Target $Commit.Trim()
    if ($LASTEXITCODE -ne 0) { throw "agent-bundle-manifest.py failed" }

    if ($StageOut) {
        if (Test-Path $StageOut) { Remove-Item -Recurse -Force $StageOut }
        New-Item -ItemType Directory -Path (Split-Path -Parent $StageOut) -Force | Out-Null
        Copy-Item -Path $PackageDir -Destination $StageOut -Recurse -Force
    }

    $ZipPath = Join-Path $OutDir "$Asset.zip"
    if (Test-Path $ZipPath) { Remove-Item -Force $ZipPath }
    Compress-Archive -Path (Join-Path $PackageDir "*") -DestinationPath $ZipPath -CompressionLevel Optimal
    $Hash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLower()
    Set-Content -Path "$ZipPath.sha256" -Value "$Hash  $Asset.zip" -Encoding Ascii
    Write-Host "built $ZipPath"
} finally {
    Restore-WebUIPlaceholder
    if (Test-Path $Work) { Remove-Item -Recurse -Force $Work -ErrorAction SilentlyContinue }
}
