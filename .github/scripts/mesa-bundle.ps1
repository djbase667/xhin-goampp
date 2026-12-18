# Builds xhingoampp-mesa-x64.zip: Mesa's software OpenGL renderer (llvmpipe)
# from the newest pal1000/mesa-dist-win "release-msvc" archive. Xhin GoAmpp
# downloads it on computers without OpenGL 2.1, such as Hyper-V VMs.
# Needs gh (with GH_TOKEN) and 7z, both on the GitHub Windows runners.
param([string]$Out = "xhingoampp-mesa-x64.zip")
$ErrorActionPreference = 'Stop'

$rel = gh api repos/pal1000/mesa-dist-win/releases/latest | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { throw "gh api failed" }
$asset = $rel.assets | Where-Object { $_.name -like '*release-msvc.7z' } | Select-Object -First 1
if (-not $asset) { throw "no release-msvc.7z in mesa-dist-win $($rel.tag_name)" }
Write-Host "Mesa $($rel.tag_name): $($asset.name)"

$work = Join-Path $env:RUNNER_TEMP 'mesa'
Remove-Item $work -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force $work | Out-Null
$archive = Join-Path $work $asset.name
Invoke-WebRequest $asset.browser_download_url -OutFile $archive
& 7z x $archive "-o$work\x" -y | Out-Null
if ($LASTEXITCODE -ne 0) { throw "7z failed with $LASTEXITCODE" }

# The 64-bit DLLs are in a folder named x64; take the shallowest one.
$x64 = Get-ChildItem "$work\x" -Recurse -Directory | Where-Object { $_.Name -eq 'x64' } |
    Sort-Object { $_.FullName.Length } | Select-Object -First 1
if (-not $x64) { throw "no x64 folder in $($asset.name)" }

$stage = Join-Path $work 'stage'
New-Item -ItemType Directory -Force $stage | Out-Null
foreach ($n in 'opengl32.dll', 'libgallium_wgl.dll', 'libglapi.dll') {
    $p = Join-Path $x64.FullName $n
    if (Test-Path $p) { Copy-Item $p $stage }
}
foreach ($n in 'opengl32.dll', 'libgallium_wgl.dll') {
    if (-not (Test-Path (Join-Path $stage $n))) { throw "$n missing from Mesa $($rel.tag_name)" }
}

$lic = Get-ChildItem "$work\x" -Recurse -File | Where-Object { $_.Name -match '^(LICENSE|COPYING)' } |
    Sort-Object { $_.FullName.Length } | Select-Object -First 1
if ($lic) { Copy-Item $lic.FullName (Join-Path $stage 'mesa-LICENSE.txt') }
@"
Mesa $($rel.tag_name) software OpenGL renderer (llvmpipe)
from https://github.com/pal1000/mesa-dist-win ($($asset.name)).

Xhin GoAmpp installs these files next to xhingoampp.exe only on computers
without OpenGL 2.1, such as virtual machines without 3D acceleration.
Delete opengl32.dll, libgallium_wgl.dll and libglapi.dll to stop using it.
Mesa is MIT licensed: https://docs.mesa3d.org/license.html
"@ | Set-Content (Join-Path $stage 'mesa-README.txt')

Remove-Item $Out -ErrorAction SilentlyContinue
Compress-Archive -Path "$stage\*" -DestinationPath $Out
Get-ChildItem $stage | Select-Object Name, Length | Format-Table | Out-String | Write-Host
Get-Item $Out | Select-Object Name, Length
