param(
    [string]$Version = "",
    [string]$Output = "unified2api.exe",
    [ValidateSet("dev", "production")][string]$Channel = "production"
)

$ErrorActionPreference = "Stop"
$repoRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($Version)) {
    $gitCmd = Get-Command git -ErrorAction SilentlyContinue
    if ($null -ne $gitCmd) {
        $resolvedTag = (& $gitCmd.Source -C $repoRoot describe --tags --abbrev=0 2>$null | Select-Object -First 1)
        if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($resolvedTag)) {
            $Version = $resolvedTag.Trim()
        }
    }
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $Version = "dev"
    }
}
Write-Host "[build] Version=$Version Channel=$Channel Output=$Output"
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
