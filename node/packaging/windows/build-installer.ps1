# Build the Windows installer: the agent, built exactly as scripts/build-release.sh builds
# aisathome-node-windows-amd64.exe, and the tray (a GUI program: no console window), packed by
# Inno Setup 6 (preinstalled on GitHub's windows-2025 image). Writes
# aisathome-node-windows-amd64.exe and AIsAtHome-node-setup-<Version>.exe into OutDir.
#
#   pwsh node/packaging/windows/build-installer.ps1 -Version <version> -OutDir <dir> [-EngineDir <dir> -MuseEngineDir <dir>]
#
# EngineDir is the default model family's engine (fetch-llama), MuseEngineDir the Muse family's
# (fetch-llama -build muse-windows-cuda); a release passes both, or neither (CI's installer test).
# Each is fetch-llama's <out>\llama, beside its <out>\download with the archives.
#
# Both engines' CUDA builds pin the same CUDA runtime zip (cudart-*.zip: cudart and cuBLAS), so the
# installer carries its files once: they are staged in one folder that the installer copies into
# each engine's folder, and left out of the engines' own entries. The build fails when the two
# runtime zips differ, or when an engine's copy of a runtime file is not the zip's.
#
# Check out with core.autocrlf false: the agent embeds its page's files, and CRLF line ends
# would make a different binary from the release's.
#
# SPDX-License-Identifier: Apache-2.0
param(
  [Parameter(Mandatory)][string]$Version,
  [Parameter(Mandatory)][string]$OutDir,
  [string]$EngineDir = '',
  [string]$MuseEngineDir = ''
)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^[A-Za-z0-9._-]+$') { throw "bad version: $Version" }
if ([bool]$EngineDir -ne [bool]$MuseEngineDir) { throw 'pass both -EngineDir and -MuseEngineDir, or neither' }
$root = (Resolve-Path (Join-Path $PSScriptRoot '..\..\..')).Path
New-Item -ItemType Directory -Force $OutDir | Out-Null
$OutDir = (Resolve-Path $OutDir).Path
$exe = Join-Path $OutDir 'aisathome-node-windows-amd64.exe'
$stage = Join-Path $OutDir 'stage'
New-Item -ItemType Directory -Force $stage | Out-Null
$trayExe = Join-Path $stage 'aisathome-tray.exe'

# Checked before the builds, so a mismatch fails at once.
$engineDefs = @()
if ($EngineDir) {
  $EngineDir = (Resolve-Path $EngineDir).Path
  $MuseEngineDir = (Resolve-Path $MuseEngineDir).Path
  foreach ($d in @($EngineDir, $MuseEngineDir)) {
    if (-not (Test-Path (Join-Path $d 'llama-server.exe'))) { throw "no llama-server.exe in $d" }
  }

  # The CUDA runtime zip fetch-llama checked and unpacked into the engine folder d.
  function RuntimeZip([string]$d) {
    $dl = Join-Path (Split-Path -Parent $d) 'download'
    $zips = @(Get-ChildItem -File -Path $dl -Filter 'cudart-*.zip' -ErrorAction SilentlyContinue)
    if ($zips.Count -ne 1) { throw "want one CUDA runtime zip (cudart-*.zip) in $dl, found $($zips.Count)" }
    $zips[0].FullName
  }
  $zip = RuntimeZip $EngineDir
  $museZip = RuntimeZip $MuseEngineDir
  $sha = (Get-FileHash -Algorithm SHA256 $zip).Hash
  $museSha = (Get-FileHash -Algorithm SHA256 $museZip).Hash
  if ($sha -ne $museSha) {
    throw "the engines' CUDA runtime zips differ ($zip $sha, $museZip $museSha): the installer ships one runtime for both"
  }

  # The runtime's files, by the zip's own list (fetch-llama unpacks it flat), staged from the zip
  # itself; each engine's copy must be the zip's.
  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $runtime = Join-Path $stage 'cuda-runtime'
  if (Test-Path $runtime) { Remove-Item -Recurse -Force $runtime }
  New-Item -ItemType Directory -Force $runtime | Out-Null
  $names = @()
  $z = [System.IO.Compression.ZipFile]::OpenRead($zip)
  try {
    foreach ($e in $z.Entries) {
      $n = $e.FullName
      # Plain names only: they go into the installer's Excludes list, which commas and wildcards would break.
      if ($n -notmatch '^[A-Za-z0-9._-]+$') { throw "unexpected name $n in $zip" }
      [System.IO.Compression.ZipFileExtensions]::ExtractToFile($e, (Join-Path $runtime $n))
      $names += $n
    }
  } finally { $z.Dispose() }
  if ($names.Count -eq 0) { throw "no files in $zip" }
  foreach ($n in $names) {
    $want = (Get-FileHash -Algorithm SHA256 (Join-Path $runtime $n)).Hash
    foreach ($d in @($EngineDir, $MuseEngineDir)) {
      $f = Join-Path $d $n
      if (-not (Test-Path -PathType Leaf $f)) { throw "$n (from $zip) missing from $d" }
      if ((Get-FileHash -Algorithm SHA256 $f).Hash -ne $want) { throw "$n in $d differs from the one in $zip" }
    }
  }
  Write-Host "CUDA runtime, shipped once for both engines: $($names -join ', ')"
  $engineDefs += "/DEngineDir=$EngineDir", "/DMuseEngineDir=$MuseEngineDir", "/DCudaRuntimeDir=$runtime", "/DCudaRuntimeFiles=$($names -join ',')"
}

Push-Location $root
try {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
  go build -trimpath `
    -ldflags "-s -w -X main.version=$Version -X github.com/aisathome/aisathome/node.Version=$Version" `
    -o $exe ./node/cmd/aisathome-node
  if ($LASTEXITCODE -ne 0) { throw "go build failed ($LASTEXITCODE)" }
  go build -trimpath `
    -ldflags "-s -w -H windowsgui -X github.com/aisathome/aisathome/node.Version=$Version" `
    -o $trayExe ./node/cmd/aisathome-tray
  if ($LASTEXITCODE -ne 0) { throw "go build (tray) failed ($LASTEXITCODE)" }
} finally { Pop-Location }

# Inno Setup's ExtractTemporaryFile (the update's "service stop") finds the file by name; the
# same name for source and destination leaves no doubt which one.
$nodeExe = Join-Path $stage 'aisathome-node.exe'
Copy-Item -Force $exe $nodeExe

# The installer's numeric file version: 0.5.1 from v0.5.1 or v0.5.1-rc1, else 0.0.0.
$num = '0.0.0'
if ($Version -match '^v?(\d+\.\d+\.\d+)') { $num = $Matches[1] }

$iscc = @(
  (Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe'),
  (Join-Path $env:ProgramFiles 'Inno Setup 6\ISCC.exe')
) | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $iscc) { $iscc = (Get-Command ISCC.exe -ErrorAction SilentlyContinue).Source }
if (-not $iscc) { throw 'Inno Setup 6 (ISCC.exe) not found' }

$defs = @("/DAppVersion=$Version", "/DFileVersion=$num", "/DNodeExe=$nodeExe", "/DTrayExe=$trayExe", "/DOutDir=$OutDir") + $engineDefs
& $iscc /Qp @defs (Join-Path $PSScriptRoot 'aisathome-node.iss')
if ($LASTEXITCODE -ne 0) { throw "ISCC failed ($LASTEXITCODE)" }
Get-ChildItem $OutDir -Filter '*.exe' | Format-Table Name, Length
