# build.ps1 — build (and optionally sign) the iogrid Windows .msi.
#
# Prerequisites (CI installs these):
#   dotnet tool install --global wix --version 4.0.6
#
# Inputs:
#   -DaemonExe   path to a built iogridd.exe (e.g. from daemon-other-systems artifact)
#   -Arch        x64 | arm64 (default x64)
#   -Version     version of the program, for example 0.1.4
#   -OutDir      where to drop the .msi; default dist/
#
# Result: iogrid-windows-<arch>.msi
#
# Signing (optional — gated on $env:WINDOWS_CERT_PFX_BASE64 + PASS):
#   $env:WINDOWS_CERT_PFX_BASE64   pfx file base64-encoded (CI secret)
#   $env:WINDOWS_CERT_PASSWORD     password to unlock the pfx
#
# CI runs this with no signing env vars → unsigned .msi artifact is
# produced. Releases set the env vars → signed .msi.

[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)]
    [string]$DaemonExe,

    [ValidateSet('x64','arm64')]
    [string]$Arch = 'x64',

    [Parameter(Mandatory=$true)]
    [string]$Version,

    [string]$OutDir = 'dist'
)

$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'wix.ps1')

function Section { param([string]$m) Write-Host ('=' * 60) -ForegroundColor DarkGray; Write-Host "[wix] $m" -ForegroundColor Cyan; Write-Host ('=' * 60) -ForegroundColor DarkGray }

Section "Stage payload"
if (-not (Test-Path $DaemonExe)) { throw "Daemon exe not found: $DaemonExe" }

$stage = Join-Path $PSScriptRoot 'staging'
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory -Path $stage | Out-Null

Copy-Item -Path $DaemonExe -Destination (Join-Path $stage 'iogridd.exe') -Force
Set-Content -Path (Join-Path $stage 'LICENSE.txt') -Value @"
iogrid client - Apache License 2.0
https://github.com/iogrid/iogrid/blob/main/LICENSE
"@

# WiX needs RTF. Smallest valid RTF that renders in WixUI_Minimal.
@"
{\rtf1\ansi\deff0
{\fonttbl{\f0 \fswiss Helvetica;}}
\f0\fs20
By installing iogrid you agree to the iogrid Terms of Service at iogrid.org/legal.\par
The iogrid client is licensed under the Apache License 2.0.\par
}
"@ | Set-Content -Path (Join-Path $stage 'License.rtf') -Encoding ASCII

Section "Build .msi"
$absOutDir = if ([System.IO.Path]::IsPathRooted($OutDir)) {
    $OutDir
} else {
    Join-Path (Get-Location).Path $OutDir
}
New-Item -ItemType Directory -Path $absOutDir -Force | Out-Null
$msi = Join-Path $absOutDir "iogrid-windows-$Arch.msi"
# Windows Installer knows only numbers: 0.2.0-rc1 becomes 0.2.0.
$msiVersion = $Version -replace '[-+].*$'

Build-Package $PSScriptRoot @('iogrid.wxs') $Arch @{ DaemonExeArch = $Arch; Version = $msiVersion } $msi
Add-Signature $msi
