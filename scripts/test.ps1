param(
    [string]$Packages = "./..."
)

$ErrorActionPreference = "Stop"
$repoRoot = Split-Path -Parent $PSScriptRoot
$pkgList = @($Packages -split '\s+' | Where-Object { $_ -ne '' })
if ($pkgList.Count -eq 0) {
    $pkgList = @("./...")
}

$goCmd = Get-Command go -ErrorAction SilentlyContinue
if ($null -ne $goCmd) {
    $env:CGO_ENABLED = "0"
    Push-Location $repoRoot
    try {
        & $goCmd.Source test @pkgList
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
    -e CGO_ENABLED=0 `
    golang:1.25-alpine go test @pkgList
exit $LASTEXITCODE
