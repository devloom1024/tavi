$ErrorActionPreference = 'Stop'

# Ensure TLS 1.2 is enabled on Windows PowerShell 5.1.
try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
} catch {
}

$Repo = if ($env:TAVI_REPO) { $env:TAVI_REPO } else { 'devloom1024/tavi' }
$GitHubBaseUrl = if ($env:TAVI_GITHUB_BASE_URL) { $env:TAVI_GITHUB_BASE_URL.TrimEnd('/') } else { 'https://github.com' }
$GitHubApiUrl = if ($env:TAVI_GITHUB_API_URL) { $env:TAVI_GITHUB_API_URL.TrimEnd('/') } else { 'https://api.github.com' }
$Token = if ($env:GH_TOKEN) { $env:GH_TOKEN } elseif ($env:GITHUB_TOKEN) { $env:GITHUB_TOKEN } else { '' }
$Version = if ($env:TAVI_VERSION) { $env:TAVI_VERSION } else { 'latest' }
$NoModifyPath = ($env:TAVI_NO_MODIFY_PATH -eq '1')

$InstallDir = $env:TAVI_INSTALL_DIR
if (-not $InstallDir) {
    $InstallDir = $env:INSTALL_DIR
}
if (-not $InstallDir) {
    if (-not $env:USERPROFILE) {
        throw 'USERPROFILE is unavailable. Set TAVI_INSTALL_DIR to choose an installation directory.'
    }
    $InstallDir = Join-Path $env:USERPROFILE '.local\bin'
}

function Get-TargetArch {
    try {
        $arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
        switch ($arch) {
            'x64'   { return 'amd64' }
            'arm64' { return 'arm64' }
        }
    } catch {
    }
    switch ($env:PROCESSOR_ARCHITECTURE.ToUpperInvariant()) {
        'AMD64' { return 'amd64' }
        'ARM64' { return 'arm64' }
        default { throw "Unsupported Windows architecture: $env:PROCESSOR_ARCHITECTURE" }
    }
}

function Resolve-LatestTag {
    param([string]$BaseUrl, [string]$Repository)
    $latestUrl = "$BaseUrl/$Repository/releases/latest"
    try {
        $request = [System.Net.HttpWebRequest]::Create($latestUrl)
        $request.Method = 'HEAD'
        $request.AllowAutoRedirect = $false
        $request.UserAgent = 'tavi-installer'
        $response = $request.GetResponse()
        try {
            $location = $response.Headers['Location']
        } finally {
            $response.Close()
        }
        if ($location -and $location -match '/releases/tag/([^/?#]+)$') {
            return $Matches[1]
        }
    } catch [System.Net.WebException] {
        $resp = $_.Exception.Response
        if ($resp) {
            try {
                $location = $resp.Headers['Location']
                if ($location -and $location -match '/releases/tag/([^/?#]+)$') {
                    return $Matches[1]
                }
            } finally {
                $resp.Close()
            }
        }
    }
    return $null
}

function Download-File {
    param(
        [string]$Url,
        [string]$Destination,
        [string]$AuthToken = '',
        [switch]$OctetStream
    )
    $headers = @{ 'User-Agent' = 'tavi-installer' }
    if ($AuthToken) {
        $headers['Authorization'] = "Bearer $AuthToken"
    }
    if ($OctetStream) {
        $headers['Accept'] = 'application/octet-stream'
    }
    $params = @{
        Uri     = $Url
        OutFile = $Destination
        Headers = $headers
    }
    if ($PSVersionTable.PSVersion.Major -lt 6) {
        $params['UseBasicParsing'] = $true
    }
    Invoke-WebRequest @params
}

function Get-ReleaseApiMetadata {
    param([string]$TagSpec)
    $endpoint = if ($TagSpec -eq 'latest') {
        "$GitHubApiUrl/repos/$Repo/releases/latest"
    } else {
        "$GitHubApiUrl/repos/$Repo/releases/tags/$TagSpec"
    }
    $headers = @{
        'User-Agent' = 'tavi-installer'
        'Accept'     = 'application/vnd.github+json'
    }
    if ($Token) {
        $headers['Authorization'] = "Bearer $Token"
    }
    $params = @{
        Uri     = $endpoint
        Headers = $headers
    }
    if ($PSVersionTable.PSVersion.Major -lt 6) {
        $params['UseBasicParsing'] = $true
    }
    return Invoke-RestMethod @params
}

function Get-ChecksumFromFile {
    param([string]$Path, [string]$AssetName)
    foreach ($line in Get-Content -Path $Path) {
        $trimmed = $line.Trim()
        if (-not $trimmed -or $trimmed.StartsWith('#')) {
            continue
        }
        if ($trimmed -match '^([0-9a-fA-F]{64})\s+\*?\.?/?(.+)$') {
            $hash = $Matches[1].ToLowerInvariant()
            $name = $Matches[2].Trim()
            if ($name -eq $AssetName) {
                return $hash
            }
        }
    }
    return $null
}

function Add-ToUserPath {
    param([string]$Dir)
    if ($NoModifyPath) {
        return
    }
    $normalizedTarget = $Dir.TrimEnd('\')
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $entries = @()
    if ($userPath) {
        $entries = $userPath -split ';' | Where-Object { $_ -and $_.Trim() -ne '' }
    }
    $alreadyPresent = $false
    foreach ($entry in $entries) {
        if ($entry.Trim().TrimEnd('\').Equals($normalizedTarget, [System.StringComparison]::OrdinalIgnoreCase)) {
            $alreadyPresent = $true
            break
        }
    }
    if (-not $alreadyPresent) {
        $newUserPath = if ($entries.Count -gt 0) {
            ($entries + $Dir) -join ';'
        } else {
            $Dir
        }
        [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
        Write-Host "Added $Dir to user PATH."
        Write-Host 'Restart your terminal if tavi is not immediately recognized.'
    }

    $sessionEntries = @()
    if ($env:Path) {
        $sessionEntries = $env:Path -split ';' | Where-Object { $_ -and $_.Trim() -ne '' }
    }
    $inSession = $false
    foreach ($entry in $sessionEntries) {
        if ($entry.Trim().TrimEnd('\').Equals($normalizedTarget, [System.StringComparison]::OrdinalIgnoreCase)) {
            $inSession = $true
            break
        }
    }
    if (-not $inSession) {
        $env:Path = "$Dir;$env:Path"
    }
}

$Arch = Get-TargetArch
$UseApi = $false
$ApiAssets = @{}

if ($Version -eq 'latest') {
    $Tag = Resolve-LatestTag -BaseUrl $GitHubBaseUrl -Repository $Repo
    if ($Tag) {
        $DownloadBase = "$GitHubBaseUrl/$Repo/releases/download/$Tag"
    } elseif ($Token) {
        $UseApi = $true
        $ReleaseMeta = Get-ReleaseApiMetadata -TagSpec 'latest'
        $Tag = $ReleaseMeta.tag_name
        foreach ($item in $ReleaseMeta.assets) {
            $ApiAssets[$item.name] = $item.url
        }
    } else {
        $Tag = 'latest'
        $DownloadBase = "$GitHubBaseUrl/$Repo/releases/latest/download"
    }
} else {
    $Tag = if ($Version.StartsWith('v')) { $Version } else { "v$Version" }
    $DownloadBase = "$GitHubBaseUrl/$Repo/releases/download/$Tag"
}

$TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tavi-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $TempDir -Force | Out-Null

try {
    Write-Host "Installing Tavi ($Tag) for windows/$Arch..."
    $ChecksumsPath = Join-Path $TempDir 'checksums.txt'
    if ($UseApi) {
        if (-not $ApiAssets.ContainsKey('checksums.txt')) {
            throw "checksums.txt not found in release $Tag."
        }
        Download-File -Url $ApiAssets['checksums.txt'] -Destination $ChecksumsPath -AuthToken $Token -OctetStream
    } else {
        try {
            Download-File -Url "$DownloadBase/checksums.txt" -Destination $ChecksumsPath
        } catch {
            if (-not $Token) { throw }
            $UseApi = $true
            $ReleaseMeta = Get-ReleaseApiMetadata -TagSpec $Tag
            foreach ($item in $ReleaseMeta.assets) {
                $ApiAssets[$item.name] = $item.url
            }
            if (-not $ApiAssets.ContainsKey('checksums.txt')) {
                throw "checksums.txt not found in release $Tag."
            }
            Download-File -Url $ApiAssets['checksums.txt'] -Destination $ChecksumsPath -AuthToken $Token -OctetStream
        }
    }

    $ZipAsset = "tavi-windows-$Arch.zip"
    $RawAsset = "tavi-windows-$Arch.exe"
    $Asset = $null
    $ExpectedHash = Get-ChecksumFromFile -Path $ChecksumsPath -AssetName $ZipAsset
    if ($ExpectedHash) {
        $Asset = $ZipAsset
    } else {
        $ExpectedHash = Get-ChecksumFromFile -Path $ChecksumsPath -AssetName $RawAsset
        if ($ExpectedHash) {
            $Asset = $RawAsset
        }
    }

    if (-not $Asset -or -not $ExpectedHash) {
        throw "No matching release asset found in checksums.txt for windows/$Arch."
    }

    $AssetPath = Join-Path $TempDir $Asset
    if ($UseApi) {
        if (-not $ApiAssets.ContainsKey($Asset)) {
            throw "Asset $Asset not found in release $Tag."
        }
        Download-File -Url $ApiAssets[$Asset] -Destination $AssetPath -AuthToken $Token -OctetStream
    } else {
        Download-File -Url "$DownloadBase/$Asset" -Destination $AssetPath
    }

    $ActualHash = (Get-FileHash -Path $AssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualHash -ne $ExpectedHash) {
        throw "SHA-256 checksum mismatch for $Asset (expected $ExpectedHash, got $ActualHash)."
    }

    if ($Asset -eq $ZipAsset) {
        $ExtractDir = Join-Path $TempDir 'extract'
        Expand-Archive -Path $AssetPath -DestinationPath $ExtractDir -Force
        $BinarySource = Join-Path $ExtractDir 'tavi.exe'
        if (-not (Test-Path -Path $BinarySource -PathType Leaf)) {
            throw "Archive $Asset does not contain tavi.exe."
        }
    } else {
        $BinarySource = $AssetPath
    }

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $InstallDir = (Resolve-Path -Path $InstallDir).Path
    $TargetPath = Join-Path $InstallDir 'tavi.exe'
    $StagedPath = Join-Path $InstallDir (".tavi.tmp.$PID.exe")
    $BackupPath = "$TargetPath.old"

    Copy-Item -Path $BinarySource -Destination $StagedPath -Force
    if (Test-Path -Path $BackupPath) {
        Remove-Item -Path $BackupPath -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -Path $TargetPath) {
        Move-Item -Path $TargetPath -Destination $BackupPath -Force
    }
    try {
        Move-Item -Path $StagedPath -Destination $TargetPath -Force
    } catch {
        if (Test-Path -Path $BackupPath) {
            Move-Item -Path $BackupPath -Destination $TargetPath -Force -ErrorAction SilentlyContinue
        }
        throw
    }
    if (Test-Path -Path $BackupPath) {
        Remove-Item -Path $BackupPath -Force -ErrorAction SilentlyContinue
    }

    Write-Host "Installed Tavi to $TargetPath"
    try {
        & $TargetPath version
    } catch {
    }

    Add-ToUserPath -Dir $InstallDir
} finally {
    Remove-Item -Path $TempDir -Recurse -Force -ErrorAction SilentlyContinue
}
