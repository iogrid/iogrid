# What the trials with a person at the screen have in common: switch-on-windows.ps1 and msi-on-windows.ps1 begin with it, after
# helpers.ps1. Plain ASCII, for Windows PowerShell 5.1.

$app = Join-Path $home_ 'iogrid-vpn-app.exe'
$shell = "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe"
$system = 'S-1-5-18'
New-Item -ItemType Directory -Force "$dir\test" | Out-Null
Copy-Item (Join-Path $here 'test\*.ps1') "$dir\test"

# A program of a terminal, without one on the screen.
Add-Type -OutputType WindowsApplication -OutputAssembly "$dir\hidden.exe" @'
public static class Hidden {
    public static int Main(string[] a) {
        var s = new System.Diagnostics.ProcessStartInfo("cmd.exe", "/d /c \"\"" + a[0] + "\"\"") { UseShellExecute = false, CreateNoWindow = true };
        using (var p = System.Diagnostics.Process.Start(s)) { p.WaitForExit(); return p.ExitCode; }
    }
}
'@
function AtScreen($who, $command, $seconds) {
    $id = 'screen-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
    $out = "$dir\$id.txt"
    Set-Content "$dir\$id.cmd" @('@echo off', "$command > `"$out`" 2>&1", ">> `"$out`" echo exit %errorlevel%") -Encoding Ascii
    Register-ScheduledTask -TaskName $id -Action (New-ScheduledTaskAction -Execute "$dir\hidden.exe" -Argument "$dir\$id.cmd") -Principal (New-ScheduledTaskPrincipal -UserId $who -LogonType Interactive) | Out-Null
    Start-ScheduledTask -TaskName $id
    $lines = @()
    for ($i = 0; $i -lt $seconds -and -not ($lines.Count -and $lines[-1] -match '^exit '); $i++) {
        Start-Sleep 1
        $lines = @(Get-Content $out -ErrorAction SilentlyContinue)
    }
    Unregister-ScheduledTask -TaskName $id -Confirm:$false
    $code = $(if ($lines.Count -and $lines[-1] -match '^exit (-?\d+)') { [int]$Matches[1] } else { 'none' })
    [pscustomobject]@{ code = $code; lines = @($lines | Where-Object { $_ -notmatch '^exit ' }) }
}
# How busy the computer is, and with what.
function Busy {
    $cpus = [Environment]::ProcessorCount
    $was = @{}; Get-Process | ForEach-Object { $was[$_.Id] = $_.TotalProcessorTime.TotalSeconds }
    Start-Sleep 2
    $now = Get-Process | ForEach-Object { [pscustomobject]@{ Name = $_.Name; Part = [int](($_.TotalProcessorTime.TotalSeconds - $was[$_.Id]) * 50 / $cpus) } } | Sort-Object Part -Descending
    "busy: $(($now | Measure-Object Part -Sum).Sum) % of $cpus processors, $(($now | Select-Object -First 3 | ForEach-Object { "$($_.Name) $($_.Part)" }) -join ', ')"
}
function Stage($name, $seconds = 400, $package = '') {
    $r = AtScreen 'person' "`"$shell`" -NoProfile -ExecutionPolicy Bypass -File $dir\test\at-the-screen.ps1 $name $package" $seconds
    Hide $r.lines | ForEach-Object { Write-Output $_ }
    if ($r.code -ne 0) {
        Write-Output "WRONG the stage '$name' ends with $($r.code)"
        Say "LOOK $(Busy)"
        Show (Get-Process | Where-Object { $_.SessionId -eq (Get-Process explorer -ErrorAction SilentlyContinue | Select-Object -Last 1).SessionId } | ForEach-Object { "$($_.Name) $($_.Id) since $($_.StartTime.ToString('HH:mm:ss')), answers: $($_.Responding)" }) 60
    }
}
function Apps { @(Get-Process iogrid-vpn-app -ErrorAction SilentlyContinue) }
# Everybody who is signed in to Windows, also whoever has left the screen, and everybody who has the switch: "name session".
function Everybody { @(& query.exe user 2>$null | ForEach-Object { if ($_ -match '^[ >](\S+)\s.*?\s(\d+)\s+(Active|Disc)\b') { "$($Matches[1]) $($Matches[2])" } } | Sort-Object) }
function WithSwitch { @(Get-CimInstance Win32_Process -Filter "Name='iogrid-vpn-app.exe'" | ForEach-Object { "$((Invoke-CimMethod -InputObject $_ -MethodName GetOwner).User) $($_.SessionId)" } | Sort-Object) }
function Gone { for ($i = 0; $i -lt 40 -and (Apps).Count; $i++) { Start-Sleep -Milliseconds 500 }; -not (Apps).Count }

# 'person', who sits at the screen, and 'visitor'. Gives their password.
function People {
    $word = 'Aa1!' + [guid]::NewGuid().ToString('N')
    foreach ($who in 'person', 'visitor') {
        New-LocalUser $who -Password (ConvertTo-SecureString $word -AsPlainText -Force) -PasswordNeverExpires | Out-Null
        Add-LocalGroupMember -SID 'S-1-5-32-545' -Member $who -ErrorAction SilentlyContinue
    }
    Add-LocalGroupMember -SID 'S-1-5-32-559' -Member visitor # may have tasks
    # What Windows and Edge show to a new account, and a dark screen, would lie over the pictures.
    foreach ($v in @(@('Windows\OOBE', 'DisablePrivacyExperience'), @('Windows\Server\ServerManager', 'DoNotOpenAtLogon'), @('Edge', 'HideFirstRunExperience'))) {
        New-Item -Force "HKLM:\SOFTWARE\Policies\Microsoft\$($v[0])" | Out-Null
        Set-ItemProperty "HKLM:\SOFTWARE\Policies\Microsoft\$($v[0])" -Name $v[1] -Value 1 -Type DWord
    }
    & powercfg.exe /change monitor-timeout-ac 0 | Out-Null
    $word
}
function Pictures($room = 620KB) {
    Get-ChildItem "$dir\pictures\*.jpg" | Sort-Object { $_.Name -like 'wrong-*' }, LastWriteTime | ForEach-Object {
        $text = [Convert]::ToBase64String([IO.File]::ReadAllBytes($_.FullName))
        if ($text.Length -gt $room) { Write-Output "NOT SHOWN $($_.Name): $($text.Length)"; return }
        $room -= $text.Length
        for ($i = 0; $i -lt $text.Length; $i += 4000) { Write-Output "PICTURE $($_.BaseName) $($text.Substring($i, [Math]::Min(4000, $text.Length - $i)))" }
    }
}
