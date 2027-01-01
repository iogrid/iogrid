# Installs (/i) or takes away (/x) a package without a word to anybody, and gives the exit code of Windows Installer:
# 0, or 3010 when a file goes only at the next start of the computer. It has an end: a step that hangs is ended by
# GitHub without its log. Windows PowerShell 5.1 has to read this too, so it is plain ASCII.
#
#   -More   properties for the package, like FORGET=1
#   -Good   another exit code that is no fault here
param([string]$What, [string]$Package, [string[]]$More = @(), [int]$Good = 0)
$ErrorActionPreference = 'Stop'
$log = Join-Path (Get-Location) 'msi.log'
$run = Start-Process msiexec.exe -PassThru -ArgumentList (@($What, "`"$Package`"", '/qn', '/l*v', "`"$log`"") + $More)
$null = $run.Handle    # without this 5.1 forgets the exit code
$ended = $run.WaitForExit(180000)
if (-not $ended -or $run.ExitCode -notin 0, 3010, $Good) { Get-Content $log -Tail 80 | Out-Host }
if (-not $ended) { throw "msiexec $What has not ended after 3 minutes" }
$run.ExitCode
