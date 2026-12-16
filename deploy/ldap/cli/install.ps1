# Install the administrator-published LDAP CLI. No login or daemon changes.
# Save this script locally, then run:
# .\install.ps1 -BaseUrl https://multica.example.com/cli-downloads
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$BaseUrl,
    [string]$Version = "",
    [switch]$AllowHttp
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Assert-LdapDownloadUrl {
    param([string]$Value, [switch]$AllowHttp)
    $uri = $null
    if (-not [Uri]::TryCreate($Value, [UriKind]::Absolute, [ref]$uri) -or
        ($uri.Scheme -ne "https" -and -not ($AllowHttp -and $uri.Scheme -eq "http")) -or -not $uri.Host -or $uri.UserInfo -or
        $uri.Query -or $uri.Fragment -or $Value -match '[\s\\]' -or
        $uri.AbsolutePath.TrimEnd('/') -notmatch '/cli-downloads$') {
        throw "BaseUrl must be an HTTPS cli-downloads URL without credentials, query or fragment. For trusted internal HTTP testing only, use -AllowHttp."
    }
    return $Value.TrimEnd('/')
}

function Assert-LdapRelease {
    param([string]$Value)
    if ($Value -notmatch '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-ldap\.[0-9]{8}\.[1-9][0-9]*$') {
        throw "Invalid LDAP release: expected a version such as 0.4.37-ldap.20260910.1."
    }
    return $Value
}

function Get-LdapWindowsArchitecture {
    # PROCESSOR_ARCHITEW6432 identifies the native OS when PowerShell is x86.
    $native = $env:PROCESSOR_ARCHITEW6432
    if (-not $native) { $native = $env:PROCESSOR_ARCHITECTURE }
    switch ($native) {
        "AMD64" { return "amd64" }
        "ARM64" { return "arm64" }
        default { throw "Unsupported Windows architecture: $native. Use x64 or ARM64 Windows." }
    }
}

function Receive-LdapArtifact {
    param([string]$Uri, [string]$Destination)
    # An administrator must publish artifacts at this exact origin/path.
    # Redirects are rejected rather than forwarding downloads elsewhere.
    Invoke-WebRequest -Uri $Uri -OutFile $Destination -UseBasicParsing -MaximumRedirection 0 -TimeoutSec 120 | Out-Null
}

function Install-LdapCli {
    param([string]$DownloadBase, [string]$Release, [string]$Architecture, [string]$InstallDirectory, [switch]$AllowHttp)
    $DownloadBase = Assert-LdapDownloadUrl $DownloadBase -AllowHttp:$AllowHttp
    if ($Architecture -notin @("amd64", "arm64")) { throw "Unsupported CLI architecture." }
    if ($Release) { $Release = Assert-LdapRelease $Release }
    if (-not [IO.Path]::IsPathRooted($InstallDirectory)) { throw "Install directory must be absolute." }

    [IO.Directory]::CreateDirectory($InstallDirectory) | Out-Null
    # Stage on the destination filesystem so replacement is atomic.
    $stage = Join-Path $InstallDirectory (".install-" + [Guid]::NewGuid().ToString("N"))
    [IO.Directory]::CreateDirectory($stage) | Out-Null
    try {
        if (-not $Release) {
            $latest = Join-Path $stage "latest.txt"
            Receive-LdapArtifact "$DownloadBase/latest.txt" $latest
            $Release = Assert-LdapRelease ([IO.File]::ReadAllText($latest).Trim())
        }
        $artifactBase = "$DownloadBase/$Release/windows-$Architecture"
        $candidate = Join-Path $stage "multica.exe"
        $checksums = Join-Path $stage "SHA256SUMS"
        $buildInfo = Join-Path $stage "build-info.txt"
        Receive-LdapArtifact "$artifactBase/build-info.txt" $buildInfo
        $metadata = [IO.File]::ReadAllLines($buildInfo)
        foreach ($required in @("release_version=$Release", "target=windows/$Architecture", "capability=ldap-execution-lease-v1", "source_state=clean")) {
            if ($metadata -cnotcontains $required) { throw "Build metadata missing or mismatched: $required" }
        }
        Receive-LdapArtifact "$artifactBase/SHA256SUMS" $checksums
        Receive-LdapArtifact "$artifactBase/multica.exe" $candidate

        $checksumLines = @([IO.File]::ReadAllLines($checksums) | Where-Object { $_ -match '^[0-9a-fA-F]{64} [ *]multica\.exe$' })
        if ($checksumLines.Count -ne 1) { throw "SHA256SUMS must contain exactly one checksum for multica.exe." }
        $expected = $checksumLines[0].Substring(0, 64)
        $actual = (Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash
        if ($actual -ine $expected) { throw "CLI SHA256 mismatch; existing installation was not replaced." }

        $target = Join-Path $InstallDirectory "multica.exe"
        if ([IO.File]::Exists($target)) {
            # A running Windows executable may be locked: replacement fails
            # without terminating the daemon or deleting the existing file.
            [IO.File]::Replace($candidate, $target, (Join-Path $stage "previous.exe"))
        } else {
            [IO.File]::Move($candidate, $target)
        }
        Write-Host "Installed LDAP CLI $Release ($Architecture): $target"
        Write-Host "Use this exact executable path to avoid an official CLI already on PATH."
        Write-Host "For PATH use, add '$InstallDirectory' before other Multica directories in your Windows user Path, then open a new terminal."
        Write-Host "No login, profile or running daemon was changed. Follow the LDAP runtime setup guide."
    } finally {
        if ([IO.Directory]::Exists($stage)) { [IO.Directory]::Delete($stage, $true) }
    }
}

# Dot-sourcing loads functions for isolated tests without installing anything.
if ($MyInvocation.InvocationName -ne '.') {
    if ($env:OS -ne "Windows_NT" -or -not $env:LOCALAPPDATA) {
        throw "This installer requires Windows with LOCALAPPDATA configured."
    }
    Install-LdapCli -DownloadBase $BaseUrl -Release $Version `
        -Architecture (Get-LdapWindowsArchitecture) `
        -InstallDirectory (Join-Path $env:LOCALAPPDATA "MulticaLDAP\bin") -AllowHttp:$AllowHttp
}
