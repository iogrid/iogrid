# Builds iogrid-vpn-windows-x64.msi, the VPN for a whole computer. Needs what wix.ps1 names.
#
#   -Programs   the folder that programs.sh has filled
#   -Version    version of the programs, for example 0.1.4
#   -OutDir     where the .msi goes
#
# Plain ASCII: Windows PowerShell 5.1 has to read this too.
param(
    [Parameter(Mandatory = $true)][string]$Programs,
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$OutDir = 'dist'
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot '..\wix.ps1')

$stage = Join-Path $PSScriptRoot 'staging'
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory $stage | Out-Null
$names = 'iogrid-vpn.exe', 'iogrid-vpn-app.exe', 'wintun.dll', 'Licences.txt'
foreach ($name in $names) { Copy-Item (Join-Path $Programs $name) $stage }
Add-Signature (Join-Path $stage 'iogrid-vpn.exe'), (Join-Path $stage 'iogrid-vpn-app.exe')

# The pictures of the installer, and the one in the settings of Windows, from the one picture that the program has.
Add-Type -AssemblyName System.Drawing
$png = Join-Path $PSScriptRoot '..\..\..\vpn\app\panel\icon.png'
$icon = [Drawing.Image]::FromFile((Resolve-Path $png).Path)
function Save-Picture([string]$name, [int]$width, [int]$height, [int]$blue, [int[]]$place) {
    $picture = New-Object Drawing.Bitmap $width, $height, ([Drawing.Imaging.PixelFormat]::Format24bppRgb)
    $pen = [Drawing.Graphics]::FromImage($picture)
    $pen.InterpolationMode = [Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $pen.Clear([Drawing.Color]::White)
    $pen.FillRectangle((New-Object Drawing.SolidBrush ([Drawing.Color]::FromArgb(5, 10, 28))), 0, 0, $blue, $height)
    $pen.DrawImage($icon, $place[0], $place[1], $place[2], $place[2])
    $pen.Dispose()
    $picture.Save((Join-Path $stage $name), [Drawing.Imaging.ImageFormat]::Bmp)
}
Save-Picture 'banner.bmp' 493 58 0 (438, 6, 46)
Save-Picture 'dialog.bmp' 493 312 164 (22, 96, 120)
$icon.Dispose()
$bytes = [IO.File]::ReadAllBytes((Resolve-Path $png).Path)
$head = [byte[]](0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 1, 0, 32, 0) + [BitConverter]::GetBytes([int]$bytes.Length) + [BitConverter]::GetBytes([int]22)
[IO.File]::WriteAllBytes((Join-Path $stage 'icon.ico'), [byte[]]($head + $bytes))

New-Item -ItemType Directory $OutDir -Force | Out-Null
$msi = Join-Path (Resolve-Path $OutDir).Path 'iogrid-vpn-windows-x64.msi'
# Windows Installer knows only numbers: 0.2.0-rc1 becomes 0.2.0.
Build-Package $PSScriptRoot @('iogrid-vpn.wxs', 'dialogs.wxs') 'x64' @{ Version = $Version -replace '[-+].*$' } $msi
Add-Signature $msi
