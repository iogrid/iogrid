# The one test of the core that hung, again and again, each time with an end.
param([string]$Exe, [int]$Times)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\watch.ps1"
New-Item -ItemType Directory -Force logs | Out-Null
$exe = (Resolve-Path $Exe).Path
$slowest = 0
for ($i = 1; $i -le $Times; $i++) {
    Set-Phase "answer $i, slowest $slowest s"
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $run = Start-Process $exe -PassThru -NoNewWindow -RedirectStandardOutput logs\now.log -RedirectStandardError logs\err.log -ArgumentList 'answer::', '--nocapture', '--test-threads', $env:THREADS
    $null = $run.Handle
    if (-not $run.WaitForExit(90000)) {
        Write-Host "$([DateTime]::UtcNow.ToString('HH:mm:ss')) answer ${i}: DID NOT END"
        Get-Content logs\now.log, logs\err.log
        $cdb = "${env:ProgramFiles(x86)}\Windows Kits\10\Debuggers\x64\cdb.exe"
        Write-Host "cdb: $(Test-Path $cdb)"
        Start-Sleep 30
        if (Test-Path $cdb) {
            $env:_NT_SYMBOL_PATH = 'srv*C:\symbols*https://msdl.microsoft.com/download/symbols'
            & $cdb -p $run.Id -pv -lines -y (Split-Path $exe) -c '~*kn 40; !locks; q' 2>&1 | Out-String -Width 300 | Write-Host
        }
        throw "answer $i did not end"
    }
    if ($run.ExitCode) { Get-Content logs\now.log, logs\err.log; throw "answer ${i}: $($run.ExitCode)" }
    $slowest = [Math]::Max($slowest, [int]$clock.Elapsed.TotalSeconds)
}
Write-Host "$Times times, the slowest took $slowest s"
Set-Phase 'answer is done'
$global:LASTEXITCODE = 0
