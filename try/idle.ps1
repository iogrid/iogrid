# The control: nothing of ioGrid runs on this machine. It only says that it is still there.
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\watch.ps1"
for ($i = 1; $i -le 9; $i++) {
    Set-Phase "idle $i"
    Start-Sleep 20
}
Set-Phase 'idle is done'
Start-Sleep 2
$global:LASTEXITCODE = 0
