# The switch beside the clock, tried on a Windows that is thrown away afterwards, against the live service.
# It changes the system and uses less than 100 MB of somebody's line at home, so never on a computer that is used.
# An administrator runs it. Beside this folder lie iogrid-vpn.exe, wintun.dll, iogrid-vpn-app.exe, standin.exe (./test/standin) and
# app.test.exe (go test -c ./app). The sign-in is tried against a server that is played; what needs the tunnel needs SIGN_IN as well
# (helpers.ps1). at-the-screen.ps1 is the person at the screen. The pictures come in lines "PICTURE <name> <base64>".
# Each line of a check begins with "ok " or "WRONG ", and the last line is ENDED. Plain ASCII.
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'

$here = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path (Join-Path $here 'app.test.exe'))) { $here = Split-Path -Parent $here }
. (Join-Path $here 'test\helpers.ps1')
. (Join-Path $here 'test\screen.ps1')

Part 'where'
Say ((Get-CimInstance Win32_OperatingSystem).Caption + ' build ' + [Environment]::OSVersion.Version.Build)
Copy-Item (Join-Path $here 'app.test.exe') $dir
Show (& $new install 2>&1); Check 'the service is installed' ($LASTEXITCODE -eq 0)
Copy-Item (Join-Path $here 'iogrid-vpn-app.exe') $home_
Say "LOOK the switch: $([int]((Get-Item $app).Length / 1KB)) KB, version '$((Get-Item $app).VersionInfo.FileVersion)'"
$net = Get-NetConnectionProfile | Select-Object -First 1 # before ours comes
function Call($name) { Set-NetConnectionProfile -InterfaceIndex $net.InterfaceIndex -NetworkCategory $name }
# On and off by the command. When it does not come: what has gone out and come back at the card, and what the service says.
function Way($when) {
    foreach ($w in @(@('stop'), @('filter', 'remove'), @('filter', 'add', 'udp', '-t', 'UDP'), @('start', '--capture', '--comp', 'nics', '--pkt-size', '64', '--file-name', "$dir\w.etl"))) { & pktmon.exe @w 2>&1 | Out-Null }
    $began = Get-Date
    $said = & $vpn on 2>&1; $is = $LASTEXITCODE -eq 0
    $took = Since $began
    & pktmon.exe stop 2>&1 | Out-Null
    Check "$when it goes on: $took, $(Busy)" $is
    if (-not $is) {
        Show $said
        & pktmon.exe etl2txt "$dir\w.etl" --out "$dir\w.txt" 2>&1 | Out-Null
        Show (Get-Content "$dir\w.txt" | Where-Object { $_ -match ' > .*UDP' -and $_ -notmatch '[.:](53|123|137|443|1900|3702|5353|5355)[ :]' } | ForEach-Object { $_.Trim() -replace '^.*?ethertype ', '' }) 60
        Log
    }
    & $vpn off 2>&1 | Out-Null
}
function Log { Say 'the log of the service'; Show (Get-Content "$home_\Data\service.log" | Select-Object -Last 40) }
Say "LOOK Windows calls this network $($net.NetworkCategory); $([int]((Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory / 1GB)) GB; $(Busy)"
Call 'Private'
StandIns
if ($env:SIGN_IN) {
    AskAt $real
    $r = Typed $email, '123456'; Show $r; Check 'signed in, with the key of a test account' ($LASTEXITCODE -eq 0)
    Way 'before anybody sits there'
    & $vpn sign-out 2>&1 | Out-Null
}
$word = People
if (-not (SignIn 'person' $word)) { Write-Output "WRONG nobody could be signed in at the screen: $((& query.exe session 2>&1) -join ' | ')"; Write-Output 'ENDED'; return }

Part 'the tests of the folder, at the screen'
$runtime = 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\ClientState\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
$where = (Get-ItemProperty $runtime -ErrorAction SilentlyContinue).EBWebView
Say "LOOK WebView2 here: $(if ($where) { Split-Path -Leaf $where } else { 'none' })"
Start-Sleep 20 # the desktop of a new account
$tests = "cd /d $dir & set THIS_NETWORK_IS=Private& `"$dir\app.test.exe`" -test.v -test.timeout 180s -test.skip `"OfTheIPhone$`"" # those two read files of the repository
$r = AtScreen 'person' $tests 200
Show ($r.lines | Where-Object { "$_" -notmatch '^=== (RUN|PAUSE|CONT)' }) 150
Check 'they pass' ($r.code -eq 0)

Part 'the person signs in, with our server played here'
AskAt $played
Turn $played
Stage 'sign-in' 400
Turn ''
if (-not $env:SIGN_IN) {
    Say 'NOT RUN everything that needs the tunnel: SIGN_IN is not set'
    Show (& $vpn uninstall --forget 2>&1); Check 'the service is uninstalled' ($LASTEXITCODE -eq 0)
    Pictures
    Write-Output 'ENDED'; return
}

Part 'the person at the screen'
AskAt $real
Set-Content "$dir\typed.txt" $email, '123456' -Encoding Ascii
$r = AtScreen 'person' "`"$vpn`" sign-in < $dir\typed.txt" 60
Show $r.lines; Check 'signed in by the command: the window knows it below' ($r.code -eq 0)
Way 'with somebody at the screen'
Stage 'first' 900
Log

Part 'a network that Windows calls public'
Call 'Public'
Stage 'closed' 200
Call 'Private'
Stage 'own' 60
Check 'the VPN has stayed on' ((State) -eq 'on')

Part 'an update: it ends for everybody, and begins for everybody'
Check 'the VPN is on' ((State) -eq 'on')
$r = AtScreen 'person' "`"$app`" end" 30
Check 'the person ends it' ($r.code -eq 0 -and (Gone)); Show $r.lines
$r = RunAs $system $app 'sign-all'
Check 'the system begins it' ($r.code -eq 0); Show $r.lines
Start-Sleep 5
# Whoever runs this may be signed in too, and has left the screen (SignIn). Then theirs begins as well.
$all, $have = @(Everybody), @(WithSwitch)
Say "LOOK signed in: $($all -join ', '); with the switch: $($have -join ', ')"
Check 'once for each who is signed in, as that person' (@($have -like 'person *').Count -eq 1 -and @($have -like '* 0').Count -eq 0 -and ($have -join ', ') -eq ($all -join ', '))
$r = RunAs $system $app 'end-all'
Check 'the system ends it' ($r.code -eq 0 -and (Gone)); Show $r.lines
Check 'the VPN has stayed on' ((State) -eq 'on')

Part 'without WebView2: the browser'
if ($where) { Rename-ItemProperty $runtime -Name EBWebView -NewName EBWebView-away }
Stage 'browser'
$ports = @(Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | Where-Object { (Apps).Id -contains $_.OwningProcess })
Check 'its door is at 127.0.0.1 alone' ($ports.Count -eq 1 -and $ports[0].LocalAddress -eq '127.0.0.1')
if ($ports.Count) {
    $ask = "-s -m 5 -o NUL -w %{http_code}\n http://127.0.0.1:$($ports[0].LocalPort)/"
    $r = RunAs 'visitor' "$env:SystemRoot\System32\curl.exe" $ask $word
    Check "another account does not come in: '$($r.lines -join ' ')'" ("$($r.lines)" -notmatch '200')
    $r = AtScreen 'person' "`"$env:SystemRoot\System32\curl.exe`" $($ask -replace '%', '%%')" 20
    Check "the own one does not without the key: '$($r.lines -join ' ')'" ("$($r.lines)".Trim() -eq '403')
}
if ($where) { Rename-ItemProperty $runtime -Name EBWebView-away -NewName EBWebView }

Part 'another sign-in'
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run' -Name 'ioGrid VPN' -Value "`"$app`" --sign"
& $vpn off 2>&1 | Out-Null
if (SignIn 'person' $word) { Stage 'second' 400 } else { Write-Output 'WRONG nobody could be signed in again' }

Part 'taken away'
Stage 'again' 150
$kept = "$env:SystemDrive\Users\person\AppData\Local\ioGrid VPN"
Check 'it keeps something of its own in the home of the person' (Test-Path $kept)
$keys = Devices $real; Check "this computer is in their account: $keys" ($keys -gt 0)
$began = Get-Date
$r = RunAs $system $app 'leave' '' 150
Check "it leaves: $(Since $began)" ($r.code -eq 0 -and (Gone)); Show $r.lines
Check 'nothing is left in the home' (-not (Test-Path $kept))
Check "nor in the account: $(Devices $real)" ((Devices $real) -lt $keys)
Check 'no browser of ours is left' (-not (Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'" | Where-Object { $_.CommandLine -like '*iogrid-vpn-app*' }))
Remove-Item $app -ErrorAction SilentlyContinue
Show (& $vpn uninstall --forget 2>&1); Check 'the service is uninstalled' ($LASTEXITCODE -eq 0)

Part 'pictures'
Pictures
Write-Output 'ENDED'
