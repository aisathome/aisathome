# The engines' shared CUDA runtime in the Windows installer, with stand-in engines (the Windows CI
# job, after installer_test.ps1; it installs and uninstalls, so run it only on a throwaway machine,
# as administrator):
#
#   pwsh node/packaging/windows/engine_runtime_test.ps1 -Baseline <the installer built without engines>
#
# It lays out two engines as fetch-llama does (<out>\download with the archives, <out>\llama
# unpacked), each with its own llama-server.exe and library and the same CUDA runtime zip. It
# checks that build-installer.ps1 refuses runtime zips that differ and an engine whose runtime
# file is not the zip's; that the installer carries the runtime once (its size grows by one copy
# of the incompressible stand-in runtime, not two); and that an install puts the runtime beside
# each engine's llama-server.exe, and the engines' own files in their own folders.
#
# SPDX-License-Identifier: Apache-2.0
param([Parameter(Mandatory)][string]$Baseline)
$ErrorActionPreference = 'Stop'
$Baseline = (Resolve-Path $Baseline).Path
$build = Join-Path $PSScriptRoot 'build-installer.ps1'
$work = Join-Path ([IO.Path]::GetTempPath()) "aisathome-engine-runtime-$([guid]::NewGuid())"
$app = Join-Path $env:ProgramFiles 'AIsAtHome'
$runtimeMiB = 8
Add-Type -AssemblyName System.IO.Compression.FileSystem

function Fail([string]$msg) { throw "engine runtime test: $msg" }

function Random-File([string]$path, [int]$mib) {
  $bytes = [byte[]]::new($mib * 1MB)
  [Security.Cryptography.RandomNumberGenerator]::Fill($bytes)
  [IO.File]::WriteAllBytes($path, $bytes)
}

# A stand-in CUDA runtime zip: two incompressible DLLs of runtimeMiB/2 each.
function New-RuntimeZip([string]$path) {
  $src = Join-Path $work "rt-src-$([guid]::NewGuid())"
  New-Item -ItemType Directory -Force $src | Out-Null
  Random-File (Join-Path $src 'cudart64_12.dll') ($runtimeMiB / 2)
  Random-File (Join-Path $src 'cublas64_12.dll') ($runtimeMiB / 2)
  [IO.Compression.ZipFile]::CreateFromDirectory($src, $path)
}

# An engine folder as fetch-llama leaves it: its own files, and the runtime zip's unpacked beside them.
function New-Engine([string]$name, [string]$zip) {
  $out = Join-Path $work $name
  $dl = Join-Path $out 'download'
  $llama = Join-Path $out 'llama'
  New-Item -ItemType Directory -Force $dl, $llama | Out-Null
  Copy-Item $zip (Join-Path $dl 'cudart-llama-bin-win-cuda-12.4-x64.zip')
  Set-Content -NoNewline -Path (Join-Path $llama 'llama-server.exe') -Value "MZ $name server"
  Set-Content -NoNewline -Path (Join-Path $llama 'ggml-cuda.dll') -Value "MZ $name cuda"
  [IO.Compression.ZipFile]::ExtractToDirectory($zip, $llama)
  $llama
}

function Build([string]$version, [string]$engine, [string]$muse) {
  $out = Join-Path $work "out-$version"
  & $build -Version $version -OutDir $out -EngineDir $engine -MuseEngineDir $muse | Out-Host
  Join-Path $out "AIsAtHome-node-setup-$version.exe"
}

function Must-Refuse([string]$why, [string]$engine, [string]$muse, [string]$pattern) {
  try {
    Build "v0.0.2-$why" $engine $muse | Out-Null
  } catch {
    if ("$_" -notmatch $pattern) { Fail "$why`: refused for another reason: $_" }
    Write-Host "$why`: refused ($_)"
    return
  }
  Fail "$why`: the build did not refuse"
}

New-Item -ItemType Directory -Force $work | Out-Null
try {
  $zip = Join-Path $work 'cudart.zip'
  New-RuntimeZip $zip
  $qwen = New-Engine 'engine' $zip
  $muse = New-Engine 'engine-muse' $zip

  Write-Host '== runtime zips that differ are refused'
  $other = Join-Path $work 'cudart-other.zip'
  New-RuntimeZip $other
  $museOther = New-Engine 'engine-muse-other' $other
  Must-Refuse 'zips-differ' $qwen $museOther 'CUDA runtime zips differ'

  Write-Host '== an engine whose runtime file is not the zip''s is refused'
  $museBad = New-Engine 'engine-muse-bad' $zip
  Random-File (Join-Path $museBad 'cublas64_12.dll') 1
  Must-Refuse 'file-differs' $qwen $museBad 'differs from the one in'

  Write-Host '== both engines with the same runtime file that is not the zip''s are refused'
  $qwenBad = New-Engine 'engine-bad' $zip
  Copy-Item -Force (Join-Path $museBad 'cublas64_12.dll') (Join-Path $qwenBad 'cublas64_12.dll')
  Must-Refuse 'both-differ' $qwenBad $museBad 'differs from the one in'

  Write-Host '== the runtime is carried once'
  $setup = Build 'v0.0.2-ci' $qwen $muse
  $grew = ((Get-Item $setup).Length - (Get-Item $Baseline).Length) / 1MB
  Write-Host ("installer grew by {0:N1} MiB over the one without engines (runtime {1} MiB)" -f $grew, $runtimeMiB)
  if ($grew -lt $runtimeMiB * 0.9) { Fail "the installer grew by $grew MiB: the runtime is missing" }
  if ($grew -gt $runtimeMiB * 1.5) { Fail "the installer grew by $grew MiB: the runtime is stored more than once" }

  Write-Host '== an install puts the runtime beside each engine'
  $log = Join-Path $work 'install.log'
  $p = Start-Process -FilePath $setup -ArgumentList '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', "/LOG=`"$log`"" -Wait -PassThru
  if ($p.ExitCode -ne 0) { Get-Content -Tail 60 $log; Fail "install: exit code $($p.ExitCode)" }
  $z = [IO.Compression.ZipFile]::OpenRead($zip)
  try { $names = @($z.Entries | ForEach-Object { $_.Name }) } finally { $z.Dispose() }
  foreach ($e in @(@{ Dir = 'engine'; Src = $qwen }, @{ Dir = 'engine-muse'; Src = $muse })) {
    $dir = Join-Path $app $e.Dir
    foreach ($n in $names + @('llama-server.exe', 'ggml-cuda.dll')) {
      $got = Join-Path $dir $n
      if (-not (Test-Path -PathType Leaf $got)) { Fail "no $n in $dir" }
      if ((Get-FileHash $got).Hash -ne (Get-FileHash (Join-Path $e.Src $n)).Hash) { Fail "$got is not the engine's $n" }
    }
  }
  Write-Host 'both engine folders have their own files and the runtime'
} finally {
  $leftover = ''
  $unins = Join-Path $app 'unins000.exe'
  if (Test-Path $unins) {
    $u = Start-Process -FilePath $unins -ArgumentList '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/PURGEDATA' -Wait -PassThru
    for ($i = 0; $i -lt 60 -and (Test-Path (Join-Path $app 'aisathome-node.exe')); $i++) { Start-Sleep -Seconds 1 }
    if ($u.ExitCode -ne 0 -or (Test-Path (Join-Path $app 'aisathome-node.exe'))) { $leftover = "uninstall: exit code $($u.ExitCode), $app left behind" }
  }
  Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}
if ($leftover) { Fail $leftover }
Write-Host 'engine runtime test passed'
exit 0
