param(
    [string]$ConfigPath = ".\data-test\config.json",
    [string]$BinaryPath = ".\unified2api.exe",
    [string]$GatewayListen = "127.0.0.1:18080",
    [string]$WebListen = "127.0.0.1:18081",
    [string]$MirrorListen = "127.0.0.1:18789",
    [switch]$Background
)

$ErrorActionPreference = "Stop"
$repoRoot = Split-Path -Parent $PSScriptRoot

function Resolve-RepoPath {
    param(
        [Parameter(Mandatory = $true)]
        [string]$PathValue
    )
    if ([System.IO.Path]::IsPathRooted($PathValue)) {
        return [System.IO.Path]::GetFullPath($PathValue)
    }
    return [System.IO.Path]::GetFullPath((Join-Path $repoRoot $PathValue))
}

function Get-PortFromListenAddr {
    param(
        [Parameter(Mandatory = $true)]
        [string]$ListenAddr,
        [Parameter(Mandatory = $true)]
        [string]$FlagName
    )
    $trimmed = $ListenAddr.Trim()
    if ($trimmed -notmatch ':(\d+)$') {
        Write-Error "Invalid listen address for ${FlagName}: '$ListenAddr'. Expected host:port."
        exit 1
    }
    $port = [int]$Matches[1]
    if ($port -lt 1 -or $port -gt 65535) {
        Write-Error "Out-of-range port $port for ${FlagName}: '$ListenAddr'."
        exit 1
    }
    return $port
}

$resolvedBinary = Resolve-RepoPath -PathValue $BinaryPath
if (-not (Test-Path -LiteralPath $resolvedBinary -PathType Leaf)) {
    Write-Error "Binary not found at '$resolvedBinary'. Run '.\scripts\build.ps1' first."
    exit 1
}

$resolvedConfig = Resolve-RepoPath -PathValue $ConfigPath
if (-not (Test-Path -LiteralPath $resolvedConfig -PathType Leaf)) {
    Write-Error "Config file not found at '$resolvedConfig'. Seed an isolated test directory (for example with '-import-only') before running."
    exit 1
}

$gatewayPort = Get-PortFromListenAddr -ListenAddr $GatewayListen -FlagName "-GatewayListen"
$webPort = Get-PortFromListenAddr -ListenAddr $WebListen -FlagName "-WebListen"
$mirrorPort = Get-PortFromListenAddr -ListenAddr $MirrorListen -FlagName "-MirrorListen"

$targetPorts = @($gatewayPort, $webPort, $mirrorPort)
if (($targetPorts | Select-Object -Unique).Count -ne $targetPorts.Count) {
    Write-Error "Gateway ($gatewayPort), WebUI ($webPort), and Mirror ($mirrorPort) ports must all be distinct."
    exit 1
}

# Live PM2 collision guard: never allow binding production ports 8080/8081/8789.
$reservedLivePorts = @(8080, 8081, 8789)
foreach ($port in $targetPorts) {
    if ($reservedLivePorts -contains $port) {
        Write-Error "Refusing to start test instance on reserved live production port $port. Use isolated ports (default 18080, 18081, 18789)."
        exit 1
    }
}

$activeListeners = [System.Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners()
$boundPorts = @($activeListeners | ForEach-Object { $_.Port } | Select-Object -Unique)

foreach ($port in $targetPorts) {
    if ($boundPorts -contains $port) {
        Write-Error "Target test port $port is already bound. Stop the conflicting process or pick another isolated port."
        exit 1
    }
}

$activeLivePorts = @($reservedLivePorts | Where-Object { $boundPorts -contains $_ })
if ($activeLivePorts.Count -gt 0) {
    Write-Host ("Live services detected on ports {0} (untouched). Launching isolated test instance..." -f ($activeLivePorts -join ", "))
}

$launchArgs = @(
    "-config", $resolvedConfig,
    "-gateway-listen", $GatewayListen,
    "-web-listen", $WebListen,
    "-mirror-listen", $MirrorListen
)

if ($Background) {
    $configDir = Split-Path -Parent $resolvedConfig
    $outLog = Join-Path $configDir "test-instance.out.log"
    $errLog = Join-Path $configDir "test-instance.err.log"
    $quotedLaunchArgs = @(
        $launchArgs | ForEach-Object {
            if ($_ -match '[\s"]') {
                '"' + ($_ -replace '"', '\"') + '"'
            } else {
                $_
            }
        }
    )

    $proc = Start-Process `
        -FilePath $resolvedBinary `
        -ArgumentList $quotedLaunchArgs `
        -WorkingDirectory $repoRoot `
        -WindowStyle Hidden `
        -RedirectStandardOutput $outLog `
        -RedirectStandardError $errLog `
        -PassThru

    Start-Sleep -Milliseconds 600
    if ($proc.HasExited) {
        Write-Error "Test instance exited immediately with code $($proc.ExitCode). Inspect '$errLog'."
        if (Test-Path -LiteralPath $errLog) {
            Get-Content -LiteralPath $errLog -Tail 30
        }
        exit 1
    }

    Write-Host "Started isolated unified2api test instance in background:"
    Write-Host "  PID     : $($proc.Id)"
    Write-Host "  Config  : $resolvedConfig"
    Write-Host "  Gateway : http://$GatewayListen"
    Write-Host "  WebUI   : http://$WebListen"
    Write-Host "  Mirror  : http://$MirrorListen"
    Write-Host "  Logs    : $outLog | $errLog"
    Write-Host "  Stop    : Stop-Process -Id $($proc.Id)"
    exit 0
}

Write-Host "Starting isolated unified2api test instance (foreground):"
Write-Host "  Config  : $resolvedConfig"
Write-Host "  Gateway : http://$GatewayListen"
Write-Host "  WebUI   : http://$WebListen"
Write-Host "  Mirror  : http://$MirrorListen"

Push-Location $repoRoot
try {
    & $resolvedBinary @launchArgs
    exit $LASTEXITCODE
} finally {
    Pop-Location
}
