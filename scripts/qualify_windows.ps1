$ErrorActionPreference = "Stop"

Write-Host "=== RawGo Native Windows Runtime Qualification ==="
Write-Host "OS: $([System.Environment]::OSVersion.VersionString)"
go version

$env:CGO_ENABLED = "0"
$env:GOWORK = "off"
$env:GOPROXY = "off"
$env:GOSUMDB = "off"

$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")

$Primitives = @(
    "config", "dotenv", "console", "pm", "deploy", "unified", "bridge",
    "sqlite", "sql", "http", "tcp", "udp", "quic", "storage",
    "acme", "auth", "jwt", "ai", "mail", "payment"
)

foreach ($p in $Primitives) {
    Write-Host "--> [Windows go test -race] primitives/$p"
    Push-Location (Join-Path $RepoRoot "primitives/$p")
    try {
        go test -race -count=1 ./...
        if ($LASTEXITCODE -ne 0) { throw "go test failed in primitives/$p" }
    } finally {
        Pop-Location
    }
}

foreach ($mod in @("mvc", "examples/rawx-ops", "examples/rawcommerce", "examples/rawcloud")) {
    Write-Host "--> [Windows go test -race] $mod"
    Push-Location (Join-Path $RepoRoot $mod)
    try {
        go test -race -count=1 ./...
        if ($LASTEXITCODE -ne 0) { throw "go test failed in $mod" }
    } finally {
        Pop-Location
    }
}

Write-Host "SUCCESS: Native Windows runtime qualification passed with CGO_ENABLED=0."
