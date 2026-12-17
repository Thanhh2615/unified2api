#Requires -Version 5.1
<#
.SYNOPSIS
    Checks (and optionally applies) upstream changes for the embedded
    zexadev/gemini-web2api-go engine that powers internal/providers/gemini.

.DESCRIPTION
    The engine under internal/providers/gemini/engine is a port of upstream
    internal/app: `package app` becomes `package engine`, and a handful of files
    were adapted for unified2api's lifecycle (SQLite-only, no os.Exit, tokenizer
    library, clean shutdown, embedded facade).

    This script reports:
      1. Upstream changes committed after the embedded commit (git diff), and
      2. Local drift of non-protected files against the upstream checkout.

    Files listed in -ProtectedFiles are NEVER overwritten: they contain the
    adaptations and must be merged by hand.

    -CheckOnly is the default (no writes). Use -Apply to copy the non-protected
    upstream files into the engine directory.

.PARAMETER UpstreamDir
    Path to a local clone of zexadev/gemini-web2api-go. Defaults to
    $env:GEMINI_UPSTREAM_DIR when set, otherwise a sibling ..\gemini-web2api-go
    directory next to this repository root.

.PARAMETER Remote
    Git remote name in -UpstreamDir to fetch/verify (default: origin).

.PARAMETER Branch
    Optional upstream branch name to compare against (for example "main").
    When omitted, the script compares against the upstream checkout's HEAD
    and also checks if <Remote>/HEAD is ahead.

.PARAMETER NoFetch
    Skip `git fetch <Remote>` and compare against the local upstream checkout only.

.EXAMPLE
    .\scripts\sync-gemini-upstream.ps1 -UpstreamDir ..\gemini-web2api-go
    .\scripts\sync-gemini-upstream.ps1 -UpstreamDir C:\path\to\gemini-web2api-go -Branch main
    .\scripts\sync-gemini-upstream.ps1 -UpstreamDir ..\gemini-web2api-go -Apply
#>
[CmdletBinding()]
param(
    [string]$UpstreamDir = "",
    [string]$Remote = "origin",
    [string]$Branch = "",
    [switch]$CheckOnly,
    [switch]$Apply,
    [switch]$NoFetch,
    [string]$EmbeddedCommit = "5403f8acefb9413930d49c1d9e6affdba3fc916d",
    [string[]]$ProtectedFiles = @(
        "embedded.go",
        "db.go",
        "dbdialect.go",
        "tokenizer.go",
        "scheduler.go",
        "main_test.go",
        "client.go",
        "config.go",
        "runtime.go",
        "gemini.go",
        "conversation.go",
        "server.go",
        "proxy.go",
        "admin.go",
        "cookie_pool.go",
        "ratelimit.go",
        "rotate.go",
        "strict_model.go",
        "webchannel.go",
        "tier.go",
        "media.go",
        "thinking_param.go",
        "image_fallback.go"
    )
)

$ErrorActionPreference = "Stop"

if ($Apply -and $CheckOnly) {
    throw "Use either -CheckOnly (default) or -Apply, not both."
}

function Test-ExcludedName {
    param([string]$Name)
    if ($Name -eq "app.go") { return $true }
    if ($Name -eq "admin_ui.go" -or $Name -like "admin_ui_*") { return $true }
    return $false
}

# Upstream and local copies differ only by the package clause and formatting
# that the port normalized (gofmt collapses the blank line after `package`).
# Both sides are canonicalized before comparison so the report shows real drift.
function ConvertTo-CompareForm {
    param([string]$Text)
    if ($null -eq $Text) { return "" }
    $normalized = $Text -replace "`r`n", "`n"
    $normalized = $normalized -replace "(?m)^package app$", "package engine"
    $normalized = $normalized -replace "(?m)^(package engine)\n+", "`$1`n"
    return $normalized.TrimEnd()
}

function Invoke-GitQuiet {
    param(
        [string]$RepoDir,
        [string[]]$GitArgs
    )
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $stdout = & git -C $RepoDir @GitArgs 2>$null
        $code = $LASTEXITCODE
        return [pscustomobject]@{
            ExitCode = $code
            Lines    = @($stdout | Where-Object { $null -ne $_ })
        }
    } finally {
        $ErrorActionPreference = $prev
    }
}

$scriptDir = Split-Path -Parent $PSCommandPath
$repoRoot = (Resolve-Path (Join-Path $scriptDir "..")).Path
$engineDir = (Resolve-Path (Join-Path $repoRoot "internal\providers\gemini\engine")).Path

if ([string]::IsNullOrWhiteSpace($UpstreamDir)) {
    if (-not [string]::IsNullOrWhiteSpace($env:GEMINI_UPSTREAM_DIR)) {
        $UpstreamDir = $env:GEMINI_UPSTREAM_DIR
    } else {
        $UpstreamDir = Join-Path (Split-Path -Parent $repoRoot) "gemini-web2api-go"
    }
}

if (-not (Test-Path -LiteralPath $UpstreamDir -PathType Container)) {
    throw ("Upstream directory not found: '{0}'. Clone https://github.com/zexadev/gemini-web2api-go and pass -UpstreamDir <path> (or set GEMINI_UPSTREAM_DIR)." -f $UpstreamDir)
}

$UpstreamDir = (Resolve-Path -LiteralPath $UpstreamDir).Path
$upstreamApp = Join-Path $UpstreamDir "internal\app"

if (-not (Test-Path -LiteralPath $upstreamApp -PathType Container)) {
    throw ("Upstream internal/app not found under '{0}'. Ensure -UpstreamDir points to a valid zexadev/gemini-web2api-go checkout." -f $UpstreamDir)
}

$hasGit = Test-Path -LiteralPath (Join-Path $UpstreamDir ".git")
$upstreamHead = ""
$upstreamBranch = ""
$compareRef = ""
$remoteUrl = ""

if ($hasGit) {
    if (-not (Get-Command git -ErrorAction SilentlyContinue)) {
        throw "git executable was not found in PATH while inspecting a git checkout at '$UpstreamDir'."
    }

    $remoteRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("remote", "get-url", $Remote)
    if ($remoteRes.ExitCode -ne 0 -or $remoteRes.Lines.Count -eq 0 -or [string]::IsNullOrWhiteSpace($remoteRes.Lines[0])) {
        if (-not $NoFetch) {
            throw ("Git remote '{0}' is not configured in '{1}'. Pass -Remote <name> or -NoFetch." -f $Remote, $UpstreamDir)
        }
        Write-Warning ("Git remote '{0}' is not configured in '{1}'; continuing with local checkout only." -f $Remote, $UpstreamDir)
    } else {
        $remoteUrl = $remoteRes.Lines[0].Trim()
        if ($remoteUrl -notmatch "gemini-web2api-go") {
            Write-Warning ("Remote '{0}' URL ({1}) does not look like zexadev/gemini-web2api-go; verify -UpstreamDir before applying changes." -f $Remote, $remoteUrl)
        }
        if (-not $NoFetch) {
            $fetchRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("fetch", "--quiet", $Remote)
            if ($fetchRes.ExitCode -ne 0) {
                throw ("git fetch failed for remote '{0}' in '{1}'. Re-run with -NoFetch to compare offline against the local checkout." -f $Remote, $UpstreamDir)
            }
        }
    }

    $headRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("rev-parse", "--verify", "HEAD")
    if ($headRes.ExitCode -eq 0 -and $headRes.Lines.Count -gt 0 -and -not [string]::IsNullOrWhiteSpace($headRes.Lines[0])) {
        $upstreamHead = $headRes.Lines[0].Trim()
    } else {
        throw "Unable to resolve HEAD in upstream git repository '$UpstreamDir'."
    }

    $branchRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("symbolic-ref", "--short", "-q", "HEAD")
    if ($branchRes.ExitCode -eq 0 -and $branchRes.Lines.Count -gt 0 -and -not [string]::IsNullOrWhiteSpace($branchRes.Lines[0])) {
        $upstreamBranch = $branchRes.Lines[0].Trim()
    }

    if (-not [string]::IsNullOrWhiteSpace($Branch)) {
        $targetRef = "$Remote/$Branch"
        $refRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("rev-parse", "--verify", $targetRef)
        if ($refRes.ExitCode -ne 0) {
            $refRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("rev-parse", "--verify", $Branch)
            if ($refRes.ExitCode -ne 0) {
                throw ("Requested branch '{0}' (or '{1}') was not found in '{2}'." -f $Branch, $targetRef, $UpstreamDir)
            }
            $targetRef = $Branch
        }
        $compareRef = $refRes.Lines[0].Trim()
        if ($Apply -and $compareRef -ne $upstreamHead) {
            throw ("Upstream checkout HEAD ({0}) does not match requested branch '{1}' ({2}). Checkout/pull that branch in '{3}' before running -Apply." -f $upstreamHead, $targetRef, $compareRef, $UpstreamDir)
        }
    } else {
        $compareRef = $upstreamHead
        if ($remoteUrl -ne "") {
            $remoteHeadRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("rev-parse", "--verify", "$Remote/HEAD")
            if ($remoteHeadRes.ExitCode -eq 0 -and $remoteHeadRes.Lines.Count -gt 0 -and -not [string]::IsNullOrWhiteSpace($remoteHeadRes.Lines[0])) {
                $remoteHeadSha = $remoteHeadRes.Lines[0].Trim()
                if ($remoteHeadSha -ne $upstreamHead) {
                    Write-Warning ("Local upstream HEAD ({0}) differs from {1}/HEAD ({2}). Run `git -C `"{3}`" pull` if you want the latest fetched commits." -f $upstreamHead.Substring(0, 12), $Remote, $remoteHeadSha.Substring(0, 12), $UpstreamDir)
                }
            }
        }
    }

    $dirtyRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("status", "--porcelain", "--", "internal/app")
    if ($dirtyRes.ExitCode -eq 0 -and $dirtyRes.Lines.Count -gt 0) {
        if ($Apply) {
            throw "Upstream checkout has uncommitted changes under internal/app in '$UpstreamDir'. Clean or commit them before running -Apply."
        }
        Write-Warning "Upstream checkout has uncommitted local changes under internal/app; drift report reflects the working tree."
    }
}

Write-Host "Engine dir : $engineDir"
Write-Host "Upstream   : $upstreamApp"
if ($upstreamHead -ne "") {
    $branchLabel = if ($upstreamBranch -ne "") { " (branch: $upstreamBranch)" } else { " (detached HEAD)" }
    Write-Host "Upstream   : $upstreamHead$branchLabel"
    if ($compareRef -ne "" -and $compareRef -ne $upstreamHead) {
        Write-Host "Compare ref: $compareRef"
    }
    if ($remoteUrl -ne "") {
        Write-Host "Remote     : $Remote ($remoteUrl)"
    }
} else {
    Write-Warning "Upstream is not a git checkout; commit comparison is unavailable."
}
Write-Host ""

# Section 1: files upstream changed after the embedded commit.
$upstreamChanges = New-Object System.Collections.Generic.List[object]
$commitExists = $false
if ($hasGit -and $compareRef -ne "") {
    $catRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("cat-file", "-e", "$EmbeddedCommit^{commit}")
    $commitExists = ($catRes.ExitCode -eq 0)

    if (-not $commitExists) {
        Write-Warning "Embedded commit $EmbeddedCommit is not present in the upstream clone; cannot list upstream changes."
    } elseif ($compareRef -ne $EmbeddedCommit) {
        $diffRes = Invoke-GitQuiet -RepoDir $UpstreamDir -GitArgs @("diff", "--name-status", "$EmbeddedCommit..$compareRef", "--", "internal/app")
        if ($diffRes.ExitCode -ne 0) {
            throw "git diff failed between $EmbeddedCommit and $compareRef in '$UpstreamDir'."
        }
        foreach ($line in $diffRes.Lines) {
            $parts = $line -split "`t"
            if ($parts.Count -lt 2) { continue }
            $name = Split-Path -Leaf $parts[-1]
            if (Test-ExcludedName $name) { continue }
            $statusCode = $parts[0].Substring(0, 1)
            switch ($statusCode) {
                "A" { $status = "new" }
                "D" { $status = "removed" }
                default { $status = "changed" }
            }
            $upstreamChanges.Add([pscustomobject]@{
                Status    = $status
                File      = $name
                Protected = ($ProtectedFiles -contains $name)
            })
        }
    }
}

# Section 2: local drift of non-protected files against the upstream checkout.
$drift = New-Object System.Collections.Generic.List[object]
$upstreamFiles = Get-ChildItem -LiteralPath $upstreamApp -Filter *.go -File | Sort-Object Name
$presentLocally = @{}

foreach ($file in $upstreamFiles) {
    if (Test-ExcludedName $file.Name) { continue }

    $destPath = Join-Path $engineDir $file.Name
    $presentLocally[$file.Name] = $true

    $upstreamForm = ConvertTo-CompareForm ([System.IO.File]::ReadAllText($file.FullName))
    if (-not (Test-Path -LiteralPath $destPath)) {
        $drift.Add([pscustomobject]@{ Status = "new"; File = $file.Name; Protected = ($ProtectedFiles -contains $file.Name) })
        continue
    }
    $localForm = ConvertTo-CompareForm ([System.IO.File]::ReadAllText($destPath))
    if ($upstreamForm -eq $localForm) { continue }
    if ($ProtectedFiles -contains $file.Name) { continue }
    $drift.Add([pscustomobject]@{ Status = "update"; File = $file.Name; Protected = $false })
}

$localOnly = @()
foreach ($localFile in Get-ChildItem -LiteralPath $engineDir -Filter *.go -File | Sort-Object Name) {
    if (-not $presentLocally.ContainsKey($localFile.Name) -and -not (Test-ExcludedName $localFile.Name)) {
        $localOnly += $localFile.Name
    }
}

# Report.
$found = 0
if ($upstreamChanges.Count -gt 0) {
    Write-Host ("Upstream changes since {0}:" -f $EmbeddedCommit)
    foreach ($entry in $upstreamChanges) {
        $label = if ($entry.Protected) { "protected" } else { $entry.Status }
        Write-Host ("  [{0,-9}] {1}" -f $label, $entry.File)
    }
    $found += $upstreamChanges.Count
}

if ($drift.Count -gt 0) {
    Write-Host ""
    Write-Host "Local drift of non-protected files (upstream working tree is the reference):"
    foreach ($entry in $drift) {
        Write-Host ("  [{0,-9}] {1}" -f $entry.Status, $entry.File)
    }
    $found += $drift.Count
}

if ($localOnly.Count -gt 0) {
    Write-Host ""
    Write-Host "Local-only files (never synced from upstream):"
    foreach ($name in $localOnly) { Write-Host "  [local]    $name" }
}

if ($found -eq 0) {
    Write-Host "No upstream engine changes detected."
}

if ($Apply) {
    Write-Host ""
    $copied = 0
    $targets = @{}
    foreach ($entry in $upstreamChanges) {
        if ($entry.Status -ne "removed") { $targets[$entry.File] = $true }
    }
    foreach ($entry in $drift) { $targets[$entry.File] = $true }

    foreach ($name in ($targets.Keys | Sort-Object)) {
        if ($ProtectedFiles -contains $name) {
            Write-Host ("  [skip]     {0} (protected adaptation)" -f $name)
            continue
        }
        $sourcePath = Join-Path $upstreamApp $name
        if (-not (Test-Path -LiteralPath $sourcePath)) {
            Write-Host ("  [skip]     {0} (removed upstream; delete by hand if unused)" -f $name)
            continue
        }
        $destPath = Join-Path $engineDir $name
        $adapted = ConvertTo-CompareForm ([System.IO.File]::ReadAllText($sourcePath)) + "`n"
        [System.IO.File]::WriteAllText($destPath, $adapted, (New-Object System.Text.UTF8Encoding($false)))
        $copied++
        Write-Host ("  [write]    {0}" -f $name)
    }

    # Keep the upstream testdata fixtures in sync as well.
    $upstreamTestdata = Join-Path $upstreamApp "testdata"
    if (Test-Path -LiteralPath $upstreamTestdata -PathType Container) {
        $destTestdata = Join-Path $engineDir "testdata"
        if (-not (Test-Path -LiteralPath $destTestdata -PathType Container)) {
            New-Item -ItemType Directory -Path $destTestdata | Out-Null
        }
        Copy-Item -Path (Join-Path $upstreamTestdata "*") -Destination $destTestdata -Recurse -Force
        Write-Host "  [sync]     testdata\"
    }

    Write-Host ""
    Write-Host ("Apply complete: {0} file(s) written. Protected files were skipped." -f $copied)
    Write-Host "Next: go vet ./... and go test -count=1 ./internal/providers/gemini/..."
} else {
    Write-Host ""
    Write-Host "Check-only: no files were written. Re-run with -Apply to sync the non-protected files."
}
