# boot.ps1 -Prepare: this script runs again as the system at each start of the machine, and then hands in what it finds.
param([switch]$Prepare)
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'
$at = 'C:\watch'
$kits = "${env:ProgramFiles(x86)}\Windows Kits\10\Debuggers\x64"
if ($Prepare) {
    New-Item -ItemType Directory -Force $at | Out-Null
    Copy-Item $PSCommandPath "$at\boot.ps1"
    @{ token = $env:GITHUB_TOKEN; repo = $env:GITHUB_REPOSITORY; sha = $env:GITHUB_SHA; leg = $env:LEG } | ConvertTo-Json | Set-Content "$at\who.json"
    $do = New-ScheduledTaskAction -Execute powershell.exe -Argument "-NoProfile -ExecutionPolicy Bypass -File $at\boot.ps1"
    $how = New-ScheduledTaskSettingsSet -ExecutionTimeLimit 0 -Priority 4
    Register-ScheduledTask watch -Action $do -Settings $how -Trigger (New-ScheduledTaskTrigger -AtStartup) -User SYSTEM -RunLevel Highest | Out-Null
    Copy-Item "$PSScriptRoot\outside.ps1" "$at\outside.ps1"
    $do = New-ScheduledTaskAction -Execute powershell.exe -Argument "-NoProfile -ExecutionPolicy Bypass -File $at\outside.ps1"
    Register-ScheduledTask outside -Action $do -Settings $how -User SYSTEM -RunLevel Highest | Out-Null
    Start-ScheduledTask outside
    Get-CimInstance Win32_Process | Where-Object { $_.Name -notmatch '^svchost' } | ForEach-Object { "$($_.ProcessId) < $($_.ParentProcessId) $($_.Name) $($_.ExecutablePath)" }
    "debuggers: $(Test-Path "$kits\kd.exe") $(Test-Path "$kits\cdb.exe")"
    Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\CrashControl' | Select-Object CrashDumpEnabled, AutoReboot, DumpFile, MinidumpDir, DedicatedDumpFile | Format-List | Out-String
    Get-CimInstance Win32_PageFileUsage | Select-Object Name, AllocatedBaseSize | Format-List | Out-String
    Get-CimInstance Win32_OperatingSystem | Select-Object Version, BuildNumber, LastBootUpTime, FreePhysicalMemory | Format-List | Out-String
    (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion').UBR
    # A crash waits for nobody: what this script has set up must lie on the disk.
    foreach ($hive in 'SOFTWARE', 'SYSTEM') { [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey($hive, $true).Flush() }
    Write-VolumeCache -DriveLetter C
    Get-MpComputerStatus -ErrorAction SilentlyContinue | Select-Object RealTimeProtectionEnabled, AntivirusEnabled | Format-List | Out-String
    return
}
[Net.ServicePointManager]::SecurityProtocol = 'Tls12'
$who = Get-Content "$at\who.json" -Raw | ConvertFrom-Json
$api = "https://api.github.com/repos/$($who.repo)"
$head = @{ Authorization = "Bearer $($who.token)"; Accept = 'application/vnd.github+json' }
function Say([string]$state, [string]$context, [string]$words) {
    $body = @{ state = $state; context = "hang/$($who.leg)/$context"; description = $words.Substring(0, [Math]::Min(138, $words.Length)) } | ConvertTo-Json
    for ($i = 0; $i -lt 20; $i++) {
        try { Invoke-RestMethod "$api/statuses/$($who.sha)" -Method Post -Headers $head -Body $body -TimeoutSec 15 | Out-Null; return } catch { Start-Sleep 3 }
    }
}
# The text lies in a blob that no branch names.
function Keep([string]$context, [string]$text) {
    $clean = $text -replace '[^\t\r\n -~]', '?'
    $body = @{ content = $clean; encoding = 'utf-8' } | ConvertTo-Json
    $sha = try { (Invoke-RestMethod "$api/git/blobs" -Method Post -Headers $head -Body $body -TimeoutSec 60).sha } catch { "not kept: $_" }
    Say 'failure' $context "$sha"
}
Say 'pending' 'boot' "started again, $([DateTime]::UtcNow.ToString('HH:mm:ss'))"
if (Test-Path C:\work) {
    Say 'pending' 'now' "$(& C:\work\try\machine.ps1)"
    Rename-Item C:\watch\seen.txt "seen-$([DateTime]::UtcNow.ToString('HHmmss')).txt"
    & 'C:\Program Files\PowerShell\7\pwsh.exe' -NoProfile -ExecutionPolicy Bypass -File C:\work\try\after.ps1 *> C:\work\after.txt
    Keep 'rounds' (Get-Content C:\work\rounds.txt, C:\work\after.txt -Tail 300 | Out-String)
    return
}
Keep 'seen' (Get-Content "$at\seen.txt" -Tail 400 | Out-String)
Keep 'events' (Get-WinEvent -FilterHashtable @{ LogName = 'System', 'Application'; StartTime = (Get-Date).AddMinutes(-20) } -MaxEvents 250 -ErrorAction SilentlyContinue |
        ForEach-Object { "$($_.TimeCreated.ToUniversalTime().ToString('HH:mm:ss')) $($_.ProviderName) $($_.Id) $("$($_.Message)" -replace '\s+', ' ')" } | Out-String -Width 500)
$dumps = @(Get-Item C:\Windows\MEMORY.DMP, C:\Windows\Minidump\*.dmp -ErrorAction SilentlyContinue | Sort-Object Length -Descending)
Say 'pending' 'dumps' "$($dumps | ForEach-Object { "$($_.Name) $([int]($_.Length / 1MB)) MB" })"
if ($dumps) {
    $kd = "$kits\kd.exe"
    if (-not (Test-Path $kd)) { Say 'failure' 'kd' 'no debugger here'; return }
    New-Item -ItemType Directory -Force C:\symbols | Out-Null
    $env:_NT_SYMBOL_PATH = 'srv*C:\symbols*https://msdl.microsoft.com/download/symbols'
    $asks = [ordered]@{
        why     = '!analyze -v; q'
        ours    = '!process 0 17 iogridd.exe; !process 0 17 iogrid-update.exe; !process 0 17 answer.exe; q'
        locks   = '!locks; !ready; !running -it; q'
        package = '!process 0 17 msiexec.exe; !process 0 17 services.exe; q'
        stacks  = '!stacks 2; q'
    }
    foreach ($name in $asks.Keys) {
        & $kd -z $dumps[0].FullName -c $asks[$name] > "$at\$name.txt" 2>&1
        $text = Get-Content "$at\$name.txt" -Raw
        if ($text.Length -gt 800000) { $text = $text.Substring(0, 800000) }
        Keep $name $text
    }
}
Say 'pending' 'boot' "has handed in all, $([DateTime]::UtcNow.ToString('HH:mm:ss'))"
