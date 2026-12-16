#!/usr/bin/env pwsh
# Isolated filesystem and mocked-network tests. No real CLI is executed.
Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
$installer = Join-Path $PSScriptRoot "install.ps1"
$parseErrors = $null
[System.Management.Automation.Language.Parser]::ParseFile($installer, [ref]$null, [ref]$parseErrors) | Out-Null
if ($parseErrors) { throw ($parseErrors | Out-String) }
. $installer -BaseUrl "https://example.test/cli-downloads"

function Expect-Failure {
    param([scriptblock]$Action, [string]$Label)
    $failed = $false
    try { & $Action | Out-Null } catch { $failed = $true }
    if (-not $failed) { throw "Expected failure: $Label" }
}

foreach ($bad in @("http://example.test/cli-downloads", "https://user:secret@example.test/cli-downloads", "https://example.test/cli-downloads?x=1", "https://example.test/cli-downloads#x", "https://example.test/other", "file:///cli-downloads")) {
    Expect-Failure { Assert-LdapDownloadUrl $bad } "URL $bad"
}
foreach ($bad in @("../../escape", "0.4.37", "v0.4.37-ldap.20260910.1", "0.4.37-ldap.20260910.01", "0.4.37-ldap.20260910.1/evil")) {
    Expect-Failure { Assert-LdapRelease $bad } "release $bad"
}
if ((Assert-LdapDownloadUrl "http://example.test/cli-downloads" -AllowHttp) -ne "http://example.test/cli-downloads") { throw "Explicit internal HTTP opt-in failed" }
Expect-Failure { Assert-LdapDownloadUrl "file:///cli-downloads" -AllowHttp } "HTTP opt-in must not allow file URLs"

$testDir = Join-Path ([IO.Path]::GetTempPath()) ("ldap-installer-test-" + [Guid]::NewGuid().ToString("N"))
[IO.Directory]::CreateDirectory($testDir) | Out-Null
$script:release = "0.4.37-ldap.20260910.1"
$script:mode = "good"
$script:downloaded = @()
$fixture = Join-Path $testDir "fixture"
[IO.File]::WriteAllText($fixture, "fake new CLI, never executed")
$script:checksum = (Get-FileHash $fixture -Algorithm SHA256).Hash
function Receive-LdapArtifact {
    param([string]$Uri, [string]$Destination)
    $script:downloaded += $Uri
    if ($script:mode -eq "network-failure") { throw "Simulated download failure" }
    if ($Uri.EndsWith('/latest.txt')) {
        $value = if ($script:mode -eq "invalid-latest") { "../../escape" } else { $script:release }
        [IO.File]::WriteAllText($Destination, $value + "`n")
    } elseif ($Uri.EndsWith('/build-info.txt')) {
        $arch = if ($Uri -match '/windows-arm64/') { "arm64" } else { "amd64" }
        $state = if ($script:mode -eq "dirty-build") { "dirty" } else { "clean" }
        $metadata = "release_version=$script:release`ntarget=windows/$arch`ncapability=ldap-execution-lease-v1`nsource_state=$state`n"
        if ($script:mode -eq "wrong-metadata") { $metadata = "release_version=wrong`n" }
        [IO.File]::WriteAllText($Destination, $metadata)
    } elseif ($Uri.EndsWith('/SHA256SUMS')) {
        $line = "$script:checksum  multica.exe`n"
        if ($script:mode -eq "duplicate") { $line += $line }
        [IO.File]::WriteAllText($Destination, $line)
    } elseif ($Uri.EndsWith('/multica.exe')) {
        $value = if ($script:mode -eq "corrupt") { "corrupt download" } else { "fake new CLI, never executed" }
        [IO.File]::WriteAllText($Destination, $value)
    } else { throw "Unexpected URL: $Uri" }
}

try {
    $installDir = Join-Path $testDir "bin"
    [IO.Directory]::CreateDirectory($installDir) | Out-Null
    $target = Join-Path $installDir "multica.exe"
    foreach ($mode in @("corrupt", "duplicate", "network-failure", "invalid-latest", "dirty-build", "wrong-metadata")) {
        $script:mode = $mode
        [IO.File]::WriteAllText($target, "old CLI")
        Expect-Failure { Install-LdapCli "https://example.test/cli-downloads" "" "amd64" $installDir } $mode
        if ([IO.File]::ReadAllText($target) -ne "old CLI") { throw "Failure replaced existing CLI: $mode" }
        if (@(Get-ChildItem -LiteralPath $installDir -Force).Count -ne 1) { throw "Staging files leaked: $mode" }
    }
    Expect-Failure { Install-LdapCli "https://example.test/cli-downloads" $script:release "x86" $installDir } "architecture"
    $script:mode = "good"
    $script:downloaded = @()
    Install-LdapCli "https://example.test/cli-downloads/" "" "amd64" $installDir
    if ([IO.File]::ReadAllText($target) -ne "fake new CLI, never executed") { throw "Verified replacement failed" }
    if ($script:downloaded -notcontains "https://example.test/cli-downloads/$script:release/windows-amd64/multica.exe") { throw "Wrong artifact URL" }
    $armDir = Join-Path $testDir "arm"
    $script:downloaded = @()
    Install-LdapCli "https://example.test/cli-downloads" $script:release "arm64" $armDir
    if ($script:downloaded -contains "https://example.test/cli-downloads/latest.txt") { throw "Pinned release fetched latest" }
    if (-not [IO.File]::Exists((Join-Path $armDir "multica.exe"))) { throw "Fresh install failed" }
    Write-Host "PASS: LDAP Windows installer validation, atomic replacement and failure preservation"
} finally {
    [IO.Directory]::Delete($testDir, $true)
}
