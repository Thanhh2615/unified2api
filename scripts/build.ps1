param(
    [string]$Version = "dev",
    [string]$Output = "unified2api.exe",
    [ValidateSet("dev", "production")][string]$Channel = "dev"
)

$ErrorActionPreference = "Stop"
$repoRoot = Split-Path -Parent $PSScriptRoot
$webPkg = Join-Path $repoRoot "web\package.json"
if (Test-Path $webPkg) {
    $npmCmd = Get-Command npm -ErrorAction SilentlyContinue
    if ($null -eq $npmCmd) {
        Write-Error "web/package.json exists, but 'npm' is not available in PATH."
        exit 1
    }
    Push-Location (Join-Path $repoRoot "web")
    try {
        & $npmCmd.Source run build
        if ($LASTEXITCODE -ne 0) {
            exit $LASTEXITCODE
        }
    } finally {
        Pop-Location
    }
}

$ldflags = "-s -w -X unified2api/internal/buildinfo.Version=$Version -X unified2api/internal/buildinfo.Channel=$Channel"
$goCmd = Get-Command go -ErrorAction SilentlyContinue
if ($null -ne $goCmd) {
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $env:CGO_ENABLED = "0"
    Push-Location $repoRoot
    try {
        & $goCmd.Source build -trimpath -ldflags $ldflags -o $Output ./cmd/unified2api
        exit $LASTEXITCODE
    } finally {
        Pop-Location
    }
}

$dockerCmd = Get-Command docker -ErrorAction SilentlyContinue
if ($null -eq $dockerCmd) {
    Write-Error "Neither 'go' nor 'docker' is available in PATH."
    exit 1
}

$repoRootDocker = $repoRoot -replace '\\', '/'
& $dockerCmd.Source run --rm `
    -v "${repoRootDocker}:/src" `
    -v unified2api-gomod:/go/pkg/mod `
    -v unified2api-gobuild:/root/.cache/go-build `
    -w /src `
    -e GOOS=windows `
    -e GOARCH=amd64 `
    -e CGO_ENABLED=0 `
    golang:1.25-alpine go build -trimpath -ldflags $ldflags -o $Output ./cmd/unified2api
exit $LASTEXITCODE
