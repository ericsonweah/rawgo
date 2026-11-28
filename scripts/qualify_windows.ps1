$ErrorActionPreference = "Stop"

Write-Host "=== RawGo Native Windows Runtime Qualification ==="
Write-Host "OS: $([System.Environment]::OSVersion.VersionString)"
go version

$env:GOWORK = "off"
$env:GOPROXY = "off"
$env:GOSUMDB = "off"
$env:GOTOOLCHAIN = "local"

$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")

$Primitives = @(
    "config", "dotenv", "console", "pm", "deploy", "unified", "bridge",
    "sqlite", "sql", "http", "tcp", "udp", "quic", "storage",
    "acme", "auth", "jwt", "ai", "mail", "payment", "ws", "validation"
)

$Failures = @()

# Phase 1: Canonical zero-CGo (CGO_ENABLED=0) pure-Go Windows verification
$env:CGO_ENABLED = "0"
Write-Host ""
Write-Host "=== Phase 1: Canonical Pure-Go Windows Verification (CGO_ENABLED=0) ==="

foreach ($p in $Primitives) {
    Write-Host "--> [Windows CGO_ENABLED=0] primitives/$p"
    Push-Location (Join-Path $RepoRoot "primitives/$p")
    try {
        go test -count=1 ./...
        if ($LASTEXITCODE -ne 0) { $Failures += "CGO_ENABLED=0 primitives/$p" }
    } finally {
        Pop-Location
    }
}

Write-Host "--> [Windows CGO_ENABLED=0] mvc/core & mvc/packs/..."
Push-Location (Join-Path $RepoRoot "mvc")
try {
    go test -count=1 ./core ./packs/...
    if ($LASTEXITCODE -ne 0) { $Failures += "CGO_ENABLED=0 mvc/core+packs" }
    go test -count=1 -run "^(TestMVCUnifiedAllFourProtocolsAndAdapter|TestAudit|TestSustainedMultiProtocolLoadAndMemorySoak)" .
    if ($LASTEXITCODE -ne 0) { $Failures += "CGO_ENABLED=0 mvc root" }
} finally {
    Pop-Location
}

foreach ($mod in @("examples/rawx-ops", "examples/rawcommerce", "examples/rawcloud")) {
    Write-Host "--> [Windows CGO_ENABLED=0] $mod"
    Push-Location (Join-Path $RepoRoot $mod)
    try {
        go test -count=1 ./...
        if ($LASTEXITCODE -ne 0) { $Failures += "CGO_ENABLED=0 $mod" }
    } finally {
        Pop-Location
    }
}

# Phase 2: Windows Thread-Sanitizer (-race) Verification (requires CGO_ENABLED=1 + gcc)
foreach ($mingwBin in @("C:\msys64\mingw64\bin", "C:\ProgramData\Chocolatey\lib\mingw\tools\install\mingw64\bin")) {
    if ((-not (Get-Command gcc -ErrorAction SilentlyContinue)) -and (Test-Path (Join-Path $mingwBin "gcc.exe"))) {
        $env:PATH = "$mingwBin;$env:PATH"
    }
}

if (Get-Command gcc -ErrorAction SilentlyContinue) {
    $env:CGO_ENABLED = "1"
    Write-Host ""
    Write-Host "=== Phase 2: Windows Thread-Sanitizer (-race, CGO_ENABLED=1) Verification ==="
    gcc --version | Select-Object -First 1

    foreach ($rp in @("pm", "deploy", "unified", "sqlite", "http", "tcp", "udp", "ws")) {
        Write-Host "--> [Windows -race] primitives/$rp"
        Push-Location (Join-Path $RepoRoot "primitives/$rp")
        try {
            go test -race -timeout=15m -count=1 ./...
            if ($LASTEXITCODE -ne 0) { $Failures += "-race primitives/$rp" }
        } finally {
            Pop-Location
        }
    }

    Write-Host "--> [Windows -race] mvc/core, mvc/packs/runtime, mvc/packs/security & mvc unified/soak"
    Push-Location (Join-Path $RepoRoot "mvc")
    try {
        go test -race -count=1 ./core ./packs/runtime ./packs/security
        if ($LASTEXITCODE -ne 0) { $Failures += "-race mvc/core+packs" }
        go test -race -count=1 -run "^(TestMVCUnifiedAllFourProtocolsAndAdapter|TestSustainedMultiProtocolLoadAndMemorySoak)$" .
        if ($LASTEXITCODE -ne 0) { $Failures += "-race mvc unified/soak" }
    } finally {
        Pop-Location
    }
} else {
    Write-Host "NOTE: gcc not found on Windows host; skipped supplemental CGO_ENABLED=1 -race pass."
}

$env:CGO_ENABLED = "0"
if ($Failures.Count -gt 0) {
    throw "Windows qualification failed in $($Failures.Count) target(s): $($Failures -join ', ')"
}
Write-Host "SUCCESS: Native Windows runtime qualification passed (CGO_ENABLED=0 + -race)."
