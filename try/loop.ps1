# The service alone, without the package: start and stop again and again, until the time is over.
param([string]$Exe, [int]$Minutes = 5, [string]$Off = '', [int]$Run = 600)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\watch.ps1"
$env:SAYS = 'true'
$home_ = 'C:\Program Files\iogrid'
$state = 'C:\ProgramData\iogrid'
New-Item -ItemType Directory -Force $home_, $state | Out-Null
Copy-Item $Exe "$home_\iogridd.exe"
icacls $state /grant '*S-1-5-19:(OI)(CI)M' /Q | Out-Null
Set-Content C:\watch\off.txt $Off
sc.exe create iogridd binPath= "`"$home_\iogridd.exe`" run" obj= 'NT AUTHORITY\LocalService' | Out-Host
$until = [DateTime]::UtcNow.AddMinutes($Minutes)
$i = 0
$slowest = 0
while ([DateTime]::UtcNow -lt $until) {
    if ($i % 10 -eq 0) { Set-Phase "loop $i off [$Off]" }
    $i++
    Start-Service iogridd
    Start-Sleep -Milliseconds $Run
    $clock = [Diagnostics.Stopwatch]::StartNew()
    Stop-Service iogridd
    $slowest = [Math]::Max($slowest, $clock.ElapsedMilliseconds)
}
Set-Phase "loop is done: $i times, slowest stop $slowest ms, off [$Off]"
Get-Content "$state\*.log" -Tail 12 -ErrorAction SilentlyContinue | Out-Host
Start-Sleep 3
$global:LASTEXITCODE = 0
