<#
.SYNOPSIS
    Installer for gg (ggrep) on Windows (amd64 / arm64).

.EXAMPLE
    irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex

.EXAMPLE
    $env:GG_VERSION = "v0.4.0"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex

.EXAMPLE
    $env:GG_LINK_RG = "1"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex

.EXAMPLE
    .\install.ps1 -Version v0.4.0 -InstallDir "$env:USERPROFILE\bin" -LinkRg
#>
[CmdletBinding()]
param(
    [string]$Version = $env:GG_VERSION,
    [string]$InstallDir = $env:GG_INSTALL_DIR,
    [switch]$LinkRg,
    [switch]$ForceRg,
    [switch]$NoPathUpdate,
    [switch]$NoVerify
)

$ErrorActionPreference = 'Stop'

# Ensure TLS 1.2+ on Windows PowerShell 5.1
try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
} catch {
}

$Repo = 'ironpark/ggrep'
$BinName = 'gg.exe'

if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    $InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\gg\bin'
}
if ($env:GG_LINK_RG -eq '1') {
    $LinkRg = $true
}
if ($env:GG_FORCE_RG -eq '1') {
    $ForceRg = $true
}
if ($env:GG_NO_PATH_UPDATE -eq '1') {
    $NoPathUpdate = $true
}
if ($env:GG_NO_VERIFY -eq '1') {
    $NoVerify = $true
}

function Get-TargetArch {
    try {
        $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
        switch ($osArch) {
            'x64'   { return 'amd64' }
            'arm64' { return 'arm64' }
        }
    } catch {
    }

    $envArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    switch ($envArch.ToUpperInvariant()) {
        'AMD64' { return 'amd64' }
        'ARM64' { return 'arm64' }
        default { throw "Unsupported Windows architecture: $envArch (supported: amd64, arm64)" }
    }
}

function Resolve-LatestVersion {
    $latestUrl = "https://github.com/$Repo/releases/latest"
    try {
        $req = [System.Net.HttpWebRequest]::Create($latestUrl)
        $req.Method = 'HEAD'
        $req.AllowAutoRedirect = $true
        $req.UserAgent = 'ggrep-installer'
        $resp = $req.GetResponse()
        $finalUri = $resp.ResponseUri.AbsoluteUri
        $resp.Close()
        $tag = ($finalUri -split '/')[-1]
        if ($tag -like 'v*') {
            return $tag
        }
    } catch {
    }

    # Fallback to GitHub Releases API
    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ 'User-Agent' = 'ggrep-installer' }
    if (-not $release.tag_name) {
        throw "Could not determine latest release tag. Specify -Version vX.Y.Z or `$env:GG_VERSION."
    }
    return [string]$release.tag_name
}

function Test-Sha256 {
    param(
        [string]$FilePath,
        [string]$ChecksumsPath,
        [string]$ArchiveName
    )

    $expected = $null
    foreach ($line in Get-Content -Path $ChecksumsPath) {
        if ($line -match '^([0-9a-fA-F]{64})\s+\*?(.+)$') {
            if ($Matches[2].Trim() -eq $ArchiveName) {
                $expected = $Matches[1].ToLowerInvariant()
                break
            }
        }
    }
    if (-not $expected) {
        throw "Checksum entry for $ArchiveName not found in checksums.txt"
    }

    $actual = (Get-FileHash -Path $FilePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $expected) {
        throw "SHA-256 mismatch for ${ArchiveName}: expected $expected, got $actual"
    }
}

$arch = Get-TargetArch
if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = Resolve-LatestVersion
}
if (-not $Version.StartsWith('v')) {
    $Version = "v$Version"
}

$stage = "ggrep_${Version}_windows_${arch}"
$archive = "${stage}.zip"
$baseUrl = "https://github.com/$Repo/releases/download/$Version"

$tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("ggrep-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null

try {
    $archivePath = Join-Path $tmpDir $archive
    Write-Host "Downloading $archive ($Version, windows/$arch)..."
    Invoke-WebRequest -Uri "$baseUrl/$archive" -OutFile $archivePath -UseBasicParsing

    if (-not $NoVerify) {
        $checksumsPath = Join-Path $tmpDir 'checksums.txt'
        Invoke-WebRequest -Uri "$baseUrl/checksums.txt" -OutFile $checksumsPath -UseBasicParsing
        Test-Sha256 -FilePath $archivePath -ChecksumsPath $checksumsPath -ArchiveName $archive
        Write-Host 'Verified SHA-256 checksum.'
    }

    $extractDir = Join-Path $tmpDir 'extracted'
    Expand-Archive -Path $archivePath -DestinationPath $extractDir -Force

    $srcBin = Join-Path (Join-Path $extractDir $stage) $BinName
    if (-not (Test-Path $srcBin)) {
        throw "Extracted archive did not contain $stage\$BinName"
    }

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $destBin = Join-Path $InstallDir $BinName
    Copy-Item -Path $srcBin -Destination $destBin -Force

    Write-Host "Installed $BinName to $destBin"

    if ($LinkRg) {
        if ($ForceRg) {
            & $destBin --link-rg --force-rg
        } else {
            & $destBin --link-rg
        }
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to link rg.exe via '$destBin --link-rg' (exit code $LASTEXITCODE)."
        }
    }

    if (-not $NoPathUpdate) {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $parts = @()
        if ($userPath) {
            $parts = $userPath -split ';' | Where-Object { $_ -ne '' }
        }
        $normalizedTarget = $InstallDir.TrimEnd('\').ToLowerInvariant()
        $alreadyPresent = $false
        foreach ($p in $parts) {
            if ($p.TrimEnd('\').ToLowerInvariant() -eq $normalizedTarget) {
                $alreadyPresent = $true
                break
            }
        }
        if (-not $alreadyPresent) {
            $newUserPath = if ([string]::IsNullOrWhiteSpace($userPath)) { $InstallDir } else { "$userPath;$InstallDir" }
            [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
            Write-Host "Added $InstallDir to User PATH (restart new terminals to pick it up)."
        }

        if (-not (($env:Path -split ';') | Where-Object { $_.TrimEnd('\').ToLowerInvariant() -eq $normalizedTarget })) {
            $env:Path = "$InstallDir;$env:Path"
        }
    }

    & $destBin --version
} finally {
    if (Test-Path $tmpDir) {
        Remove-Item -Path $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
