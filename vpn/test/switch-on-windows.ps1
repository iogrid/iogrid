# The switch beside the clock, tried on a Windows that is thrown away afterwards, against the live service.
# It changes the system and uses less than 100 MB of somebody's line at home, so never on a computer that is used.
# An administrator runs it. Beside this folder lie iogrid-vpn.exe, wintun.dll, iogrid-vpn-app.exe and app.test.exe
# (go test -c ./app). at-the-screen.ps1 is the person at the screen. The pictures come in lines "PICTURE <name> <base64>".
# Each line of a check begins with "ok " or "WRONG ", and the last line is ENDED. Plain ASCII.
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'

$here = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path (Join-Path $here 'app.test.exe'))) { $here = Split-Path -Parent $here }
. (Join-Path $here 'test\helpers.ps1')
$app = Join-Path $home_ 'iogrid-vpn-app.exe'
$shell = "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe"
$system = 'S-1-5-18'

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
function Stage($name, $seconds = 400) {
    $r = AtScreen 'person' "`"$shell`" -NoProfile -ExecutionPolicy Bypass -File $dir\test\at-the-screen.ps1 $name" $seconds
    Hide $r.lines | ForEach-Object { Write-Output $_ }
    if ($r.code -ne 0) { Write-Output "WRONG the stage '$name' ends with $($r.code)" }
}
function Apps { @(Get-Process iogrid-vpn-app -ErrorAction SilentlyContinue) }
function Gone { for ($i = 0; $i -lt 40 -and (Apps).Count; $i++) { Start-Sleep -Milliseconds 500 }; -not (Apps).Count }

Part 'where'
Say ((Get-CimInstance Win32_OperatingSystem).Caption + ' build ' + [Environment]::OSVersion.Version.Build)
New-Item -ItemType Directory -Force "$dir\test" | Out-Null
Copy-Item (Join-Path $here 'test\*.ps1') "$dir\test"
Copy-Item (Join-Path $here 'app.test.exe') $dir
Show (& $new install 2>&1); Check 'the service is installed' ($LASTEXITCODE -eq 0)
Copy-Item (Join-Path $here 'iogrid-vpn-app.exe') $home_
Say "LOOK the switch: $([int]((Get-Item $app).Length / 1KB)) KB, version '$((Get-Item $app).VersionInfo.FileVersion)'"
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
& powercfg.exe /change monitor-timeout-ac 0
if (-not (SignIn 'person' $word)) { Write-Output "WRONG nobody could be signed in at the screen: $((& query.exe session 2>&1) -join ' | ')"; Write-Output 'ENDED'; return }

Part 'the tests of the folder, at the screen'
$runtime = 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\ClientState\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
$where = (Get-ItemProperty $runtime -ErrorAction SilentlyContinue).EBWebView
Say "LOOK WebView2 here: $(if ($where) { Split-Path -Leaf $where } else { 'none' })"
Start-Sleep 20 # the desktop of a new account
$tests = "cd /d $dir & `"$dir\app.test.exe`" -test.v -test.timeout 180s -test.skip `"OfTheIPhone$`"" # those two read files of the repository
$r = AtScreen 'person' $tests 200
Show ($r.lines | Where-Object { "$_" -notmatch '^=== (RUN|PAUSE|CONT)' }) 150
Check 'they pass' ($r.code -eq 0)

Part 'the person at the screen'
Stage 'first' 700

Part 'an update: it ends for everybody, and begins for everybody'
Check 'the VPN is on' ((State) -eq 'on')
$r = AtScreen 'person' "`"$app`" end" 30
Check 'the person ends it' ($r.code -eq 0 -and (Gone)); Show $r.lines
$r = RunAs $system $app 'sign-all'
Check 'the system begins it' ($r.code -eq 0); Show $r.lines
Start-Sleep 5
$a = Apps
Check 'once, as the person at the screen' ($a.Count -eq 1 -and $a[0].SessionId -ne 0 -and (Invoke-CimMethod (Get-CimInstance Win32_Process -Filter "Name='iogrid-vpn-app.exe'") GetOwner).User -eq 'person')
$r = RunAs $system $app 'end-all'
Check 'the system ends it' ($r.code -eq 0 -and (Gone)); Show $r.lines
Check 'the VPN has stayed on' ((State) -eq 'on')

Part 'without WebView2: the browser'
if ($where) { Rename-ItemProperty $runtime -Name EBWebView -NewName EBWebView-away }
Stage 'browser'
$ports = @(Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | Where-Object { (Apps).Id -contains $_.OwningProcess })
Check 'its door is at 127.0.0.1 alone' ($ports.Count -eq 1 -and $ports[0].LocalAddress -eq '127.0.0.1')
if ($ports.Count) {
    $ask = "-s -m 5 -o NUL -w %{http_code} http://127.0.0.1:$($ports[0].LocalPort)/"
    $r = RunAs 'visitor' "$env:SystemRoot\System32\curl.exe" $ask $word
    Check "another account does not come in: '$($r.lines -join ' ')'" ("$($r.lines)" -notmatch '200')
    $r = AtScreen 'person' "`"$env:SystemRoot\System32\curl.exe`" $($ask -replace '%', '%%')" 20
    Check "the own one does not without the key: '$($r.lines -join ' ')'" ("$($r.lines)" -match '^\d+$' -and "$($r.lines)" -notmatch '200')
}
if ($where) { Rename-ItemProperty $runtime -Name EBWebView-away -NewName EBWebView }

Part 'another sign-in'
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run' -Name 'ioGrid VPN' -Value "`"$app`" --sign"
if (SignIn 'person' $word) { Stage 'second' 400 } else { Write-Output 'WRONG nobody could be signed in again' }

Part 'taken away'
Stage 'again' 100
$kept = "$env:SystemDrive\Users\person\AppData\Local\ioGrid VPN"
Check 'it keeps something of its own in the home of the person' (Test-Path $kept)
$r = RunAs $system $app 'leave'
Check 'it leaves' ($r.code -eq 0 -and (Gone)); Show $r.lines
Check 'nothing is left in the home' (-not (Test-Path $kept))
Check 'no browser of ours is left' (-not (Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'" | Where-Object { $_.CommandLine -like '*iogrid-vpn-app*' }))
Remove-Item $app -ErrorAction SilentlyContinue
Show (& $vpn uninstall --forget 2>&1); Check 'the service is uninstalled' ($LASTEXITCODE -eq 0)

Part 'pictures'
$room = 620KB
Get-ChildItem "$dir\pictures\*.jpg" | Sort-Object LastWriteTime | ForEach-Object {
    $text = [Convert]::ToBase64String([IO.File]::ReadAllBytes($_.FullName))
    if ($text.Length -gt $room) { Write-Output "NOT SHOWN $($_.Name): $($text.Length)"; return }
    $room -= $text.Length
    for ($i = 0; $i -lt $text.Length; $i += 4000) { Write-Output "PICTURE $($_.BaseName) $($text.Substring($i, [Math]::Min(4000, $text.Length - $i)))" }
}
Write-Output 'ENDED'
