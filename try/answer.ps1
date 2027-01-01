# The one test of the core that hung, again and again, each time with an end. A fault is counted and goes on.
param([string]$Exe, [int]$Times = 300, [int]$Cores = 0, [int]$Busy = 0)
$ErrorActionPreference = 'Stop'
$env:LONG = 'true'
$env:SAYS = 'true'
. "$PSScriptRoot\watch.ps1"
New-Item -ItemType Directory -Force logs | Out-Null
$exe = (Resolve-Path $Exe).Path
if ($Cores) { [Diagnostics.Process]::GetCurrentProcess().ProcessorAffinity = $Cores }
$load = @(for ($n = 0; $n -lt $Busy; $n++) { Start-Process pwsh -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile', '-Command', '"while ($true) { }"' })
$slowest = 0; $faults = 0; $hangs = 0
for ($i = 1; $i -le $Times; $i++) {
    if ($i % 50 -eq 1) { Set-Phase "answer $i, faults $faults, hangs $hangs, slowest $slowest ms" }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $run = Start-Process $exe -PassThru -NoNewWindow -RedirectStandardOutput logs\now.log -RedirectStandardError logs\err.log -ArgumentList 'answer::', '--nocapture', '--test-threads', '1'
    $null = $run.Handle
    if (-not $run.WaitForExit(30000)) {
        $hangs++
        Write-Host "==== answer ${i}: DID NOT END"
        Get-Content logs\now.log, logs\err.log
        $cdb = "${env:ProgramFiles(x86)}\Windows Kits\10\Debuggers\x64\cdb.exe"
        $env:_NT_SYMBOL_PATH = 'srv*C:\symbols*https://msdl.microsoft.com/download/symbols'
        & $cdb -p $run.Id -pv -lines -y (Split-Path $exe) -c '~*kn 60; !locks; !handle 0 0; q' 2>&1 | Out-String -Width 300 | Write-Host
        $run.Kill()
        Set-Phase "answer $i HUNG, faults $faults, hangs $hangs"
        if ($hangs -ge 3) { break }
        continue
    }
    if ($run.ExitCode) { $faults++; if ($faults -le 10) { Write-Host "---- answer ${i}: $($run.ExitCode)"; Get-Content logs\err.log } }
    $slowest = [Math]::Max($slowest, $clock.ElapsedMilliseconds)
}
$load | Stop-Process -Force
Write-Host "$($i - 1) times, faults $faults, hangs $hangs, the slowest took $slowest ms"
Set-Phase "answer is done: $($i - 1), faults $faults, hangs $hangs, slowest $slowest ms"
Start-Sleep 3
$global:LASTEXITCODE = 0
