#requires -Version 7.0
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$Version,
  [switch]$Verify,
  [switch]$DryRun,
  [switch]$Replace
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$tag = if ($Version.StartsWith('v')) { $Version } else { "v$Version" }
$notesPath = Join-Path $root "docs/release/$tag.md"

if (-not (Test-Path -LiteralPath $notesPath)) {
  throw "Release notes not found: $notesPath"
}

$dirty = git -C $root status --porcelain
if ($dirty) {
  throw "Working tree is not clean. Commit or stash changes before releasing:`n$($dirty -join "`n")"
}

if (-not $DryRun) {
  if (-not (Get-Command gh -ErrorAction SilentlyContinue)) {
    throw 'gh CLI not found. Install GitHub CLI to publish releases.'
  }
  & gh auth status *> $null
  if ($LASTEXITCODE -ne 0) {
    throw 'gh CLI is not authenticated. Run `gh auth login` first.'
  }
}

$binRoot = Join-Path $root 'bin'
$chkRoot = Join-Path $root 'checksums'
if (Test-Path -LiteralPath $binRoot) { Remove-Item -LiteralPath $binRoot -Recurse -Force }
if (Test-Path -LiteralPath $chkRoot) { Remove-Item -LiteralPath $chkRoot -Recurse -Force }

$env:MSP_VERSION = $tag
try {
  $buildArgs = @('-NoProfile', '-File', (Join-Path $PSScriptRoot 'build.ps1'), '-P', 'release')
  if (-not $Verify) { $buildArgs += @('-T', '-L') }
  & pwsh @buildArgs
  if ($LASTEXITCODE -ne 0) {
    throw "Local release build failed (exit $LASTEXITCODE)."
  }
}
finally {
  Remove-Item Env:MSP_VERSION -ErrorAction SilentlyContinue
}

$expectedArtifacts = @(
  @{ Bin = 'linux/amd64/msp-linux-amd64';         Chk = 'msp-linux-amd64.sha256' },
  @{ Bin = 'linux/arm64/msp-linux-arm64';         Chk = 'msp-linux-arm64.sha256' },
  @{ Bin = 'darwin/arm64/msp-darwin-arm64';       Chk = 'msp-darwin-arm64.sha256' },
  @{ Bin = 'windows/amd64/msp-windows-amd64.exe'; Chk = 'msp-windows-amd64.exe.sha256' }
)

$assetPaths = @()
foreach ($entry in $expectedArtifacts) {
  $binPath = Join-Path $binRoot $entry.Bin
  $chkPath = Join-Path $chkRoot $entry.Chk
  if (-not (Test-Path -LiteralPath $binPath)) { throw "Missing binary artifact: $binPath" }
  if (-not (Test-Path -LiteralPath $chkPath)) { throw "Missing checksum artifact: $chkPath" }
  $assetPaths += $binPath
  $assetPaths += $chkPath
}

Write-Host "`nVerified $($assetPaths.Count) release artifact(s) for ${tag}:" -ForegroundColor Green
foreach ($p in $assetPaths) {
  $item = Get-Item -LiteralPath $p
  Write-Host ("  {0,-32} {1,12:N0} bytes" -f $item.Name, $item.Length)
}

if ($DryRun) {
  Write-Host "`n[DryRun] Skipping tag, push, and GitHub Release creation." -ForegroundColor Yellow
  exit 0
}

$headSha = (git -C $root rev-parse HEAD).Trim()
$existingTagSha = (git -C $root rev-list -n 1 $tag 2>$null)
if ($LASTEXITCODE -eq 0 -and $existingTagSha) {
  $existingTagSha = $existingTagSha.Trim()
  if ($existingTagSha -ne $headSha) {
    throw "Tag $tag already exists at $existingTagSha (HEAD is $headSha). Bump version or move the tag explicitly."
  }
}
else {
  & git -C $root tag -a $tag -m "Release $tag"
  if ($LASTEXITCODE -ne 0) { throw "Failed to create tag $tag" }
}

$refsToPush = @()
$originMainSha = (git -C $root rev-parse origin/main 2>$null)
if ($LASTEXITCODE -ne 0 -or $originMainSha.Trim() -ne $headSha) {
  $refsToPush += 'main'
}
$remoteTagLine = (git -C $root ls-remote --tags origin "refs/tags/$tag" "refs/tags/$tag^{}" 2>$null)
if (-not ($remoteTagLine -match [regex]::Escape($headSha))) {
  $refsToPush += $tag
}
if ($refsToPush.Count -gt 0) {
  & git -C $root push origin @refsToPush
  if ($LASTEXITCODE -ne 0) { throw "Failed to push refs: $($refsToPush -join ', ')" }
}

& gh release view $tag *> $null
$releaseExists = ($LASTEXITCODE -eq 0)

if ($releaseExists) {
  if (-not $Replace) {
    throw "GitHub Release $tag already exists. Re-run with -Replace to overwrite assets."
  }
  & gh release upload $tag @assetPaths --clobber
  if ($LASTEXITCODE -ne 0) { throw "Failed to upload assets to $tag" }
  & gh release edit $tag --title $tag --notes-file $notesPath
  if ($LASTEXITCODE -ne 0) { throw "Failed to update release notes for $tag" }
}
else {
  & gh release create $tag @assetPaths --title $tag --notes-file $notesPath --verify-tag
  if ($LASTEXITCODE -ne 0) { throw "Failed to create GitHub Release $tag" }
}

& gh release view $tag --json tagName,isDraft,isPrerelease,url,assets --jq '{tagName,isDraft,isPrerelease,url,assetCount:(.assets|length)}'
if ($LASTEXITCODE -ne 0) { throw "Failed to verify published release $tag" }

Write-Host "`nPublished GitHub Release $tag successfully." -ForegroundColor Green
