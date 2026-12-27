# Release entry template for Windows (PowerShell 5.1+ and 7+).
# Publisher tooling pins exact release version and SHA-256 archive digests.
[CmdletBinding()]
param(
  [switch]$Local,
  [switch]$Server,
  [switch]$Connect,
  [string]$Url = '',
  [string]$Transport = '',
  [string]$Domain = '',
  [string]$Listen = '127.0.0.1:7331',
  [switch]$Open,
  [switch]$Start,
  [switch]$Stop,
  [switch]$Status,
  [switch]$Uninstall,
  [switch]$Purge,
  [switch]$Upgrade,
  [switch]$NoAutostart,
  [switch]$NoOpen,
  [switch]$Help
)

$InvokedFromFile = -not [string]::IsNullOrEmpty($PSCommandPath)
& {
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$EntryVersion = '@ENTRY_VERSION@'
$DevelopmentOnly = '@DEVELOPMENT_ONLY@'

function Fail {
  param(
    [Parameter(Mandatory = $true)][string]$Message,
    [int]$Code = 1
  )
  [Console]::Error.WriteLine("Fased: $Message")
  if ($InvokedFromFile) {
    exit $Code
  }
  throw [System.Exception]::new("Fased: $Message")
}

function Show-Usage {
  Write-Output "Usage: install.ps1 [-Local|-Server|-Connect] [-Url URL] [-Transport ssh|tailscale|cloudflare|domain] [-Domain HOST] [-Open|-Start|-Stop|-Status|-Uninstall] [-Purge] [-Upgrade] [-NoAutostart] [-NoOpen] [-Listen 127.0.0.1:PORT]"
}

if ($Help) {
  Show-Usage
  if ($InvokedFromFile) { exit 0 }
  return
}

if (-not ($EntryVersion -match '^[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.-]+)?$') -or ($DevelopmentOnly -notin @('0', '1'))) {
  Fail 'No trusted installer release is published yet.'
}

$selectedProfiles = @(@($Local, $Server, $Connect) | Where-Object { $_ })
if ($selectedProfiles.Count -gt 1) {
  Fail 'Choose at most one of -Local, -Server, or -Connect.'
}
$InstallProfile = if ($Local) { 'local' } elseif ($Server) { 'server' } elseif ($Connect) { 'connect' } else { '' }

$selectedActions = @(@($Open, $Start, $Stop, $Status, $Uninstall) | Where-Object { $_ })
if ($selectedActions.Count -gt 1) {
  Fail 'Choose only one management action.'
}
$Action = if ($Open) { 'open' } elseif ($Start) { 'start' } elseif ($Stop) { 'stop' } elseif ($Status) { 'status' } elseif ($Uninstall) { 'uninstall' } else { 'install' }

if ($InstallProfile -eq 'connect' -and $Action -ne 'install') {
  Fail 'Connect does not manage an installation.'
}
if (-not [string]::IsNullOrWhiteSpace($Url) -and ($InstallProfile -ne 'connect' -or $Action -ne 'install')) {
  Fail '-Url requires -Connect.'
}
if ($Purge -and $Action -ne 'uninstall') {
  Fail '-Purge requires -Uninstall.'
}
if ($Upgrade -and ($Action -ne 'install' -or $InstallProfile -eq 'connect')) {
  Fail '-Upgrade is only supported with -Local or -Server install.'
}
if ($NoOpen -and ($Action -ne 'install' -or ($InstallProfile -in @('server', 'connect')))) {
  Fail '-NoOpen is only supported with -Local install.'
}
if ($Action -eq 'uninstall' -and ($InstallProfile -notin @('local', 'server'))) {
  Fail '-Uninstall requires -Local or -Server.'
}
if (-not [string]::IsNullOrWhiteSpace($Transport) -or -not [string]::IsNullOrWhiteSpace($Domain)) {
  if ($InstallProfile -ne 'server' -or $Action -ne 'install') {
    Fail '-Transport and -Domain require -Server.'
  }
}
if (-not [string]::IsNullOrWhiteSpace($Transport)) {
  $Transport = $Transport.Trim().ToLowerInvariant()
  if ($Transport -notin @('ssh', 'tailscale', 'cloudflare', 'domain')) {
    Fail 'Server transport must be tailscale, cloudflare, domain, or ssh.'
  }
}
if (-not [string]::IsNullOrWhiteSpace($Domain)) {
  $Domain = $Domain.Trim()
  if ($Transport -eq 'ssh') {
    Fail 'SSH tunnel transport does not take -Domain.'
  }
  if ($Domain.Length -gt 253 -or -not ($Domain -match '\.') -or -not ($Domain -match '^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$')) {
    Fail 'Invalid server HTTPS domain.'
  }
}
if (-not ($Listen -match '^127\.0\.0\.1:([0-9]{4,5})$')) {
  Fail 'Use a fixed loopback port (127.0.0.1:PORT).'
}
$ListenPort = [int]$Matches[1]
if ($ListenPort -lt 1024 -or $ListenPort -gt 65535) {
  Fail 'Invalid listener port.'
}

$TargetArch = ''
try {
  $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
  switch ($osArch) {
    'x64'   { $TargetArch = 'amd64' }
    'arm64' { $TargetArch = 'arm64' }
  }
} catch {
}
if ([string]::IsNullOrEmpty($TargetArch)) {
  $procArch = @($env:PROCESSOR_ARCHITEW6432, $env:PROCESSOR_ARCHITECTURE) | Where-Object { -not [string]::IsNullOrWhiteSpace($_) } | Select-Object -First 1
  if ($null -ne $procArch) {
    switch ($procArch.ToUpperInvariant()) {
      'AMD64' { $TargetArch = 'amd64' }
      'ARM64' { $TargetArch = 'arm64' }
    }
  }
}
if ($TargetArch -notin @('amd64', 'arm64')) {
  Fail 'No verified package for this Windows CPU architecture.'
}

$ArchiveUrl = ''
$ArchiveSha256 = ''
@WINDOWS_TARGET_BINDINGS@
if (-not ($ArchiveSha256 -match '^[a-f0-9]{64}$')) {
  Fail 'No authenticated Windows package checksum is pinned.'
}
if ($DevelopmentOnly -eq '0') {
  $ExpectedUrl = "https://github.com/fased-ai/fased-app/releases/download/v$EntryVersion/fased-app-windows-$TargetArch.zip"
  if ($ArchiveUrl -ne $ExpectedUrl) {
    Fail 'Untrusted Windows installer source.'
  }
} elseif ($DevelopmentOnly -eq '1') {
  if (-not ($ArchiveUrl -match '^https://127\.0\.0\.1:[0-9]+/')) {
    Fail 'Invalid controlled Windows fixture.'
  }
} else {
  Fail 'Invalid installer binding.'
}

$tlsProtocols = [System.Net.SecurityProtocolType]::Tls12
if ([System.Enum]::GetNames([System.Net.SecurityProtocolType]) -contains 'Tls13') {
  $tlsProtocols = $tlsProtocols -bor [System.Net.SecurityProtocolType]::Tls13
}
[System.Net.ServicePointManager]::SecurityProtocol = $tlsProtocols

$LocalAppData = $env:LOCALAPPDATA
if ([string]::IsNullOrWhiteSpace($LocalAppData)) {
  $LocalAppData = [Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData)
}
if ([string]::IsNullOrWhiteSpace($LocalAppData)) {
  Fail 'Cannot determine LOCALAPPDATA directory.'
}

$BaseRoot = Join-Path $LocalAppData 'Fased App'
$AppBin = Join-Path (Join-Path $BaseRoot 'app') 'fased-app.exe'
$ServerBin = Join-Path (Join-Path $BaseRoot 'server') 'fased-app.exe'
$UserBinDir = Join-Path $BaseRoot 'bin'

function Ensure-UserPath {
  param([Parameter(Mandatory = $true)][string]$Dir)
  $current = [Environment]::GetEnvironmentVariable('Path', 'User')
  $parts = @()
  if (-not [string]::IsNullOrWhiteSpace($current)) {
    $parts = @($current -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
  }
  $alreadyPresent = $false
  foreach ($part in $parts) {
    if ($part.TrimEnd('\').Equals($Dir.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)) {
      $alreadyPresent = $true
      break
    }
  }
  if (-not $alreadyPresent) {
    $updated = if ([string]::IsNullOrWhiteSpace($current)) { $Dir } else { "$($current.TrimEnd(';'));$Dir" }
    [Environment]::SetEnvironmentVariable('Path', $updated, 'User')
    if (-not (($env:Path -split ';') -contains $Dir)) {
      $env:Path = "$($env:Path.TrimEnd(';'));$Dir"
    }
  }
}

function Remove-UserPath {
  param([Parameter(Mandatory = $true)][string]$Dir)
  $current = [Environment]::GetEnvironmentVariable('Path', 'User')
  if ([string]::IsNullOrWhiteSpace($current)) {
    return
  }
  $kept = @($current -split ';' | Where-Object {
    -not [string]::IsNullOrWhiteSpace($_) -and (-not $_.TrimEnd('\').Equals($Dir.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase))
  })
  $updated = ($kept -join ';')
  if ($updated -ne $current) {
    [Environment]::SetEnvironmentVariable('Path', $updated, 'User')
  }
}

function Cleanup-WindowsUninstallArtifacts {
  if ((-not (Test-Path -LiteralPath $AppBin)) -and (-not (Test-Path -LiteralPath $ServerBin))) {
    $shimPath = Join-Path $UserBinDir 'fased.cmd'
    if (Test-Path -LiteralPath $shimPath) {
      Remove-Item -LiteralPath $shimPath -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -LiteralPath $UserBinDir) {
      Remove-Item -LiteralPath $UserBinDir -Force -ErrorAction SilentlyContinue
    }
    Remove-UserPath -Dir $UserBinDir
  }
}

function Install-FasedCmdShim {
  param([Parameter(Mandatory = $true)][string]$TargetExe)
  if (-not (Test-Path -LiteralPath $TargetExe)) {
    return
  }
  if (-not (Test-Path -LiteralPath $UserBinDir)) {
    New-Item -ItemType Directory -Path $UserBinDir -Force | Out-Null
  }
  $shimPath = Join-Path $UserBinDir 'fased.cmd'
  if (-not (Test-Path -LiteralPath $shimPath)) {
    $shimBody = "@echo off`r`n`"$TargetExe`" %*`r`n"
    Set-Content -LiteralPath $shimPath -Value $shimBody -Encoding Ascii -NoNewline
  }
}

function Invoke-DetachedUninstall {
  param(
    [Parameter(Mandatory = $true)][string]$BinaryPath,
    [Parameter(Mandatory = $true)][string[]]$Arguments
  )
  # Copy the executable to a temporary staging directory before uninstalling so Windows does not lock the target .exe during removal.
  $tmpRoot = if (-not [string]::IsNullOrWhiteSpace($env:TEMP)) { $env:TEMP } else { [System.IO.Path]::GetTempPath() }
  $stageDir = Join-Path $tmpRoot ('fased-uninstall-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $stageDir -Force | Out-Null
  $exitCode = 1
  try {
    $tmpExe = Join-Path $stageDir ([System.IO.Path]::GetFileName($BinaryPath))
    Copy-Item -LiteralPath $BinaryPath -Destination $tmpExe -Force
    & $tmpExe @Arguments
    $exitCode = $LASTEXITCODE
  } finally {
    if (Test-Path -LiteralPath $stageDir) {
      Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
  if ($exitCode -ne 0) {
    Fail "Uninstall exited with code $exitCode." $exitCode
  }
  return $exitCode
}

if ($Action -ne 'install') {
  if ($InstallProfile -eq 'server') {
    if (-not (Test-Path -LiteralPath $ServerBin)) {
      Fail 'No installed Fased server binary was found.'
    }
    if ($Action -eq 'uninstall') {
      $uArgs = @('server', 'uninstall')
      if ($Purge) { $uArgs += '--purge' }
      $null = Invoke-DetachedUninstall -BinaryPath $ServerBin -Arguments $uArgs
      Cleanup-WindowsUninstallArtifacts
      if ($InvokedFromFile) { exit 0 }
      return
    }
    if ($Action -eq 'status') {
      & $ServerBin 'server' 'status'
      if ($LASTEXITCODE -ne 0) { Fail "Fased server status exited with code $LASTEXITCODE." $LASTEXITCODE }
      if ($InvokedFromFile) { exit 0 }
      return
    }
    Fail "Use '$ServerBin server status|uninstall' or Task Scheduler for Windows Server."
  } else {
    if (-not (Test-Path -LiteralPath $AppBin)) {
      if ([string]::IsNullOrEmpty($InstallProfile) -and $Action -eq 'status' -and (Test-Path -LiteralPath $ServerBin)) {
        & $ServerBin 'server' 'status'
        if ($LASTEXITCODE -ne 0) { Fail "Fased server status exited with code $LASTEXITCODE." $LASTEXITCODE }
        if ($InvokedFromFile) { exit 0 }
        return
      }
      Fail 'No installed Fased Local binary was found.'
    }
    switch ($Action) {
      'uninstall' {
        if ($Purge) {
          $null = Invoke-DetachedUninstall -BinaryPath $AppBin -Arguments @('uninstall', '--purge')
        } else {
          $null = Invoke-DetachedUninstall -BinaryPath $AppBin -Arguments @('uninstall')
        }
        Cleanup-WindowsUninstallArtifacts
        if ($InvokedFromFile) { exit 0 }
        return
      }
      'open'   { & $AppBin 'open' }
      'start'  { & $AppBin 'service' 'start' }
      'stop'   { & $AppBin 'service' 'stop' }
      'status' { & $AppBin 'service' 'status' }
    }
    if ($LASTEXITCODE -ne 0) { Fail "Fased $Action exited with code $LASTEXITCODE." $LASTEXITCODE }
    if ($InvokedFromFile) { exit 0 }
    return
  }
}

function Assert-ReleaseWindow {
  $issued = [long]'@ISSUED_AT@'
  $expires = [long]'@EXPIRES_AT@'
  if ($issued -eq 0 -and $expires -eq 0) { return }
  $now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
  if ($now -lt $issued -or $now -ge $expires) {
    Fail 'Installer outside its signed validity interval. Check the clock and download the current installer.'
  }
}
Assert-ReleaseWindow

if ([string]::IsNullOrEmpty($InstallProfile)) {
  $InstallProfile = 'local'
}

if ($InstallProfile -eq 'server') {
  if ([string]::IsNullOrEmpty($Transport)) {
    Write-Host 'Fased Server'
    Write-Host '  ssh        - SSH tunnel (loopback only)'
    Write-Host '  tailscale  - Tailscale private HTTPS'
    Write-Host '  cloudflare - Cloudflare Tunnel HTTPS'
    Write-Host '  domain     - Your own domain (Caddy auto-HTTPS)'
    $choice = (Read-Host 'Transport [ssh/tailscale/cloudflare/domain, default ssh]').Trim().ToLowerInvariant()
    switch ($choice) {
      ''           { $Transport = 'ssh' }
      'ssh'        { $Transport = 'ssh' }
      'tailscale'  { $Transport = 'tailscale' }
      'cloudflare' { $Transport = 'cloudflare' }
      'domain'     { $Transport = 'domain' }
      default      { Fail 'Choose ssh, tailscale, cloudflare, or domain.' }
    }
  }
  if (($Transport -in @('tailscale', 'cloudflare', 'domain')) -and [string]::IsNullOrEmpty($Domain)) {
    $prompt = if ($Transport -eq 'tailscale') { 'Tailscale MagicDNS domain (e.g. box.tailnet.ts.net)' } else { 'HTTPS domain (e.g. fased.example.com)' }
    $Domain = (Read-Host $prompt).Trim()
    if ($Domain.Length -gt 253 -or -not ($Domain -match '\.') -or -not ($Domain -match '^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$')) {
      Fail 'Invalid server HTTPS domain.'
    }
  }
}

if ($InstallProfile -eq 'connect') {
  if ([string]::IsNullOrWhiteSpace($Url)) {
    $Url = (Read-Host 'Fased instance URL (e.g. https://box.tailnet.ts.net)').Trim()
  }
  $Url = $Url.Trim()
  if (-not (($Url -match '^https://\S+$') -or ($Url -match '^http://(127\.0\.0\.1|localhost)(:[0-9]+)?(/.*)?$'))) {
    Fail 'Connect URL must be an https:// address (or loopback http://127.0.0.1).'
  }
}

function Invoke-PinnedDownload {
  param(
    [Parameter(Mandatory = $true)][string]$Uri,
    [Parameter(Mandatory = $true)][string]$OutFile,
    [Parameter(Mandatory = $true)][bool]$IsDevelopmentFixture
  )
  $allowedHosts = @(
    'github.com',
    'objects.githubusercontent.com',
    'release-assets.githubusercontent.com',
    'github-releases.githubusercontent.com'
  )
  $currentUri = [Uri]$Uri
  for ($hop = 0; $hop -le 5; $hop++) {
    if ($currentUri.Scheme -ine 'https') {
      Fail "Refusing non-HTTPS download URL: $($currentUri.AbsoluteUri)"
    }
    $hostLower = $currentUri.Host.ToLowerInvariant()
    if ($IsDevelopmentFixture) {
      if ($hostLower -ne '127.0.0.1') {
        Fail "Refusing unexpected fixture download host: $($currentUri.Host)"
      }
    } else {
      if (-not $currentUri.IsDefaultPort -or ($hostLower -notin $allowedHosts)) {
        Fail "Refusing untrusted download redirect host: $($currentUri.Host)"
      }
    }
    $request = [System.Net.HttpWebRequest]::Create($currentUri)
    $request.Method = 'GET'
    $request.AllowAutoRedirect = $false
    $request.Timeout = 180000
    $request.ReadWriteTimeout = 180000
    $response = $null
    try {
      try {
        $response = [System.Net.HttpWebResponse]$request.GetResponse()
      } catch [System.Net.WebException] {
        if ($null -ne $_.Exception.Response) {
          $response = [System.Net.HttpWebResponse]$_.Exception.Response
        } else {
          throw
        }
      }
      $status = [int]$response.StatusCode
      if ($status -in @(301, 302, 303, 307, 308)) {
        $location = $response.Headers['Location']
        if ([string]::IsNullOrWhiteSpace($location)) {
          Fail 'Download redirect is missing a Location header.'
        }
        $currentUri = [Uri]::new($currentUri, $location)
        continue
      }
      if ($status -lt 200 -or $status -ge 300) {
        Fail "Download failed with HTTP $status."
      }
      $stream = $response.GetResponseStream()
      if ($null -eq $stream) {
        Fail 'Download response stream was empty.'
      }
      try {
        $fs = [System.IO.File]::Open($OutFile, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
        try {
          $buf = New-Object byte[] 65536
          [long]$total = 0
          while (($read = $stream.Read($buf, 0, $buf.Length)) -gt 0) {
            $total += $read
            if ($total -gt 268435456) {
              Fail 'Downloaded Windows archive size exceeds 256 MiB limit.'
            }
            $fs.Write($buf, 0, $read)
          }
        } finally {
          $fs.Dispose()
        }
      } finally {
        $stream.Dispose()
      }
      return
    } finally {
      if ($null -ne $response) {
        $response.Dispose()
      }
    }
  }
  Fail 'Too many download redirects.'
}

$CacheRoot = Join-Path $BaseRoot 'cache'
New-Item -ItemType Directory -Path $CacheRoot -Force | Out-Null
$WorkDir = Join-Path $CacheRoot ('entry-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $WorkDir -Force | Out-Null

try {
  $WizardLocal = ($InstallProfile -eq 'local') -and ($DevelopmentOnly -eq '0') -and ([string]::IsNullOrWhiteSpace($env:CI)) -and ([string]::IsNullOrWhiteSpace($env:GITHUB_ACTIONS))
  if ($WizardLocal) {
    $VerPad = ('v' + $EntryVersion).PadLeft(14)
    Write-Host ''
    Write-Host '+--------------------------------------------------------------+' -ForegroundColor DarkGray
    Write-Host '|   FASED LOCAL WIZARD                          ' -NoNewline -ForegroundColor Red
    Write-Host "$VerPad |" -ForegroundColor Gray
    Write-Host '+--------------------------------------------------------------+' -ForegroundColor DarkGray
    Write-Host ''
  }
  $ZipPath = Join-Path $WorkDir "fased-app-windows-$TargetArch.zip"
  $ExtractDir = Join-Path $WorkDir 'extract'
  if (-not $WizardLocal) {
    Write-Host 'Downloading and verifying Fased for Windows...'
  }
  Invoke-PinnedDownload -Uri $ArchiveUrl -OutFile $ZipPath -IsDevelopmentFixture ($DevelopmentOnly -eq '1')
  $zipInfo = Get-Item -LiteralPath $ZipPath
  if ($zipInfo.Length -le 0 -or $zipInfo.Length -gt 268435456) {
    Fail 'Downloaded Windows archive size is outside safe bounds.'
  }
  $ActualHash = (Get-FileHash -LiteralPath $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($ActualHash -ne $ArchiveSha256) {
    Fail 'Windows archive checksum differs; nothing was executed.'
  }
  if ($WizardLocal) {
    Write-Host "  [1/4] [OK] Verified & downloaded Fased (windows-$TargetArch)" -ForegroundColor Green
  }
  if ($DevelopmentOnly -eq '0' -and ($env:FASED_REQUIRE_ATTESTATION -eq '1')) {
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) {
      Fail 'FASED_REQUIRE_ATTESTATION=1 requires GitHub CLI (gh).'
    }
    & gh attestation verify $ZipPath --repo 'fased-ai/fased-app'
    if ($LASTEXITCODE -ne 0) {
      Fail 'GitHub build provenance attestation verification failed.'
    }
  }
  Assert-ReleaseWindow
  Add-Type -AssemblyName System.IO.Compression.FileSystem
  New-Item -ItemType Directory -Path $ExtractDir -Force | Out-Null
  $extractFull = [System.IO.Path]::GetFullPath($ExtractDir)
  if (-not $extractFull.EndsWith([System.IO.Path]::DirectorySeparatorChar)) {
    $extractFull += [System.IO.Path]::DirectorySeparatorChar
  }
  $zip = [System.IO.Compression.ZipFile]::OpenRead($ZipPath)
  try {
    foreach ($entry in $zip.Entries) {
      $normName = $entry.FullName.Replace('\', '/')
      if ($normName.StartsWith('/') -or $normName -match '(^|/)\.\.(/|$)' -or $normName -match '^[A-Za-z]:') {
        Fail "Unsafe archive entry path rejected: $($entry.FullName)"
      }
      $destPath = [System.IO.Path]::GetFullPath((Join-Path $ExtractDir $entry.FullName))
      if (-not $destPath.StartsWith($extractFull, [System.StringComparison]::OrdinalIgnoreCase)) {
        Fail "Archive entry escapes destination directory: $($entry.FullName)"
      }
      if ([string]::IsNullOrEmpty($entry.Name)) {
        New-Item -ItemType Directory -Path $destPath -Force | Out-Null
      } else {
        $parentDir = Split-Path -Parent $destPath
        if (-not [string]::IsNullOrEmpty($parentDir)) {
          New-Item -ItemType Directory -Path $parentDir -Force | Out-Null
        }
        [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $destPath, $true)
      }
    }
  } finally {
    $zip.Dispose()
  }

  $BundleDir = Join-Path $ExtractDir "fased-app-windows-$TargetArch"
  if (-not (Test-Path -LiteralPath (Join-Path $BundleDir 'bundle.json'))) {
    if (Test-Path -LiteralPath (Join-Path $ExtractDir 'bundle.json')) {
      $BundleDir = $ExtractDir
    } else {
      Fail 'Verified Windows archive is missing bundle.json.'
    }
  }
  $Engine = Join-Path $BundleDir 'fased-app.exe'
  if (-not (Test-Path -LiteralPath $Engine)) {
    Fail 'Verified Windows archive is missing fased-app.exe.'
  }

  switch ($InstallProfile) {
    'local' {
      $installArgs = @('install', '--bundle', $BundleDir, '--listen', $Listen)
      if (-not $NoAutostart) { $installArgs += '--autostart' }
      $existingManifest = Join-Path (Join-Path $BaseRoot 'app') 'install.json'
      if ($Upgrade -or (Test-Path -LiteralPath $existingManifest)) {
        $installArgs += '--upgrade'
      }
      if ($WizardLocal) {
        $installRaw = & $Engine @installArgs 2>&1
        if ($LASTEXITCODE -ne 0) {
          $installRaw | ForEach-Object { Write-Host $_ }
          Fail "Fased install exited with code $LASTEXITCODE." $LASTEXITCODE
        }
        Write-Host '  [2/4] [OK] Installed Fased Core, Isolated Key Vault & CLI' -ForegroundColor Green
      } else {
        & $Engine @installArgs
        if ($LASTEXITCODE -ne 0) { Fail "Fased install exited with code $LASTEXITCODE." $LASTEXITCODE }
      }
      Install-FasedCmdShim -TargetExe $AppBin
      Ensure-UserPath -Dir $UserBinDir
      $openedBrowser = $false
      if ((-not $NoOpen) -and ($DevelopmentOnly -eq '0') -and ([string]::IsNullOrWhiteSpace($env:CI)) -and ([string]::IsNullOrWhiteSpace($env:GITHUB_ACTIONS))) {
        try {
          & $AppBin 'open' | Out-Null
          $openedBrowser = ($LASTEXITCODE -eq 0)
        } catch {
        }
      }
      if ($WizardLocal) {
        Write-Host "  [3/4] [OK] Started background task (http://$Listen)" -ForegroundColor Green
        if ($openedBrowser) {
          Write-Host '  [4/4] [OK] Opened Fased in your browser' -ForegroundColor Green
        } else {
          Write-Host "  [4/4] [OK] Ready to open at http://$Listen" -ForegroundColor Green
        }
        Write-Host ''
        Write-Host '+-- FASED IS READY --------------------------------------------+' -ForegroundColor Red
        Write-Host "  URL:  http://$Listen" -ForegroundColor White
        if (-not $openedBrowser) {
          Write-Host "  Tip:  Run 'fased open' to launch an authenticated local session." -ForegroundColor Gray
        }
        Write-Host ''
        Write-Host '  WHAT HAPPENS NEXT:' -ForegroundColor White
        Write-Host '  1. Open the URL above on this computer only. Return with fased open.'
        Write-Host '  2. Create and confirm your Owner Password (at least 6 characters) in Fased, or skip for now.'
        Write-Host '  3. Manage your password and optional passkey in Settings > Security.'
        Write-Host ''
        Write-Host '  HELPER COMMANDS:' -ForegroundColor White
        Write-Host '  * Open UI:           fased open'
        Write-Host '  * Service status:    fased service status'
        Write-Host '  * Managed restart:    fased service restart'
        Write-Host '  * Full diagnostics:  fased doctor'
        Write-Host '  * Manual update:     fased update self'
        Write-Host '  * Uninstall cleanly: fased uninstall (-Purge deletes state)'
        Write-Host '+--------------------------------------------------------------+' -ForegroundColor Red
        Write-Host ''
      }
    }
    'server' {
      $srvArgs = @('server', 'install', '--transport', $Transport, '--listen', $Listen)
      if (-not [string]::IsNullOrEmpty($Domain)) { $srvArgs += @('--domain', $Domain) }
      & $Engine @srvArgs
      if ($LASTEXITCODE -ne 0) { Fail "Fased server install exited with code $LASTEXITCODE." $LASTEXITCODE }
      Ensure-UserPath -Dir $UserBinDir
    }
    'connect' {
      & $Engine 'connect' '--url' $Url
      if ($LASTEXITCODE -ne 0) { Fail "Fased connect exited with code $LASTEXITCODE." $LASTEXITCODE }
    }
  }
} finally {
  if (Test-Path -LiteralPath $WorkDir) {
    Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
  }
}
}
