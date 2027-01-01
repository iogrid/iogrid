# on-windows.ps1 : a real trial of the VPN on a Windows that is thrown away afterwards, as an administrator.
# Beside this folder lie iogrid-vpn.exe, wintun.dll and computer.test.exe. Each line of a check begins with "ok " or
# "WRONG ", the last line is ENDED. No address is ever printed: only "same", "another" and the country.
# Plain ASCII: Windows PowerShell 5.1 reads a file without a mark as the code page of the computer.
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'
Set-StrictMode -Version 2

$here = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path (Join-Path $here 'computer.test.exe'))) { $here = Split-Path -Parent $here }
$env:ON_A_WINDOWS_TO_THROW_AWAY = '1'

function Say($text) { Write-Output ('{0:HH:mm:ss} {1}' -f (Get-Date), $text) }
function Check($what, $is) { if ($is) { Write-Output "ok $what" } else { Write-Output "WRONG $what" } }
# What a program says may hold addresses.
function Hide($lines) {
    $lines | ForEach-Object { "$_" -replace '\b\d{1,3}(\.\d{1,3}){3}\b', '<address>' -replace '\b([0-9a-f]{1,4}:){3,}[0-9a-f:]*', '<address>' }
}
# A test of ours, in a process of its own.
function OwnTest($name) {
    $out = & (Join-Path $here 'computer.test.exe') '-test.run' $name '-test.v' '-test.timeout' '240s' 2>&1
    $good = $LASTEXITCODE -eq 0
    Hide $out | ForEach-Object { "    $_" }
    Check "the test $name" $good
}

Say '== where'
Say ((Get-CimInstance Win32_OperatingSystem).Caption + ' ' + [Environment]::OSVersion.Version)
Check 'an administrator runs this' ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
Say "LOOK account $([Security.Principal.WindowsIdentity]::GetCurrent().User.Value) session $((Get-Process -Id $PID).SessionId)"
Say "LOOK zone $((Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\TimeZoneInformation').TimeZoneKeyName)"
Say "LOOK system process began $((Get-Process -Id 4).StartTime.ToString('o'))"
Say "LOOK Dnscache: $((& sc.exe qsidtype Dnscache) -join ' ')"
Say "LOOK sessions: $((& query.exe session 2>&1) -join ' | ')"
Say "LOOK name servers: $(@(Get-DnsClientServerAddress -AddressFamily IPv4 | Where-Object { $_.ServerAddresses } | ForEach-Object { $_.InterfaceAlias + ' ' + $(if ($_.ServerAddresses[0] -match '^(10|192\.168|172\.(1[6-9]|2\d|3[01])|169\.254)\.') { 'local' } else { 'public' }) }) -join ', ')"
Say "LOOK https for names: $(@(Get-DnsClientDohServerAddress -ErrorAction SilentlyContinue | Where-Object { $_.AutoUpgrade }).Count) by themselves"
Say "LOOK signature of wintun.dll: $((Get-AuthenticodeSignature (Join-Path $here 'wintun.dll')).Status)"

Say '== a name is seen without the VPN'
$dir = Join-Path $env:SystemRoot 'Temp\iogrid-vpn-trial'
New-Item -ItemType Directory -Force $dir | Out-Null
$route = Get-NetRoute -DestinationPrefix '0.0.0.0/0' | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
$mac = (Get-NetAdapter -InterfaceIndex $route.ifIndex).MacAddress
Say "LOOK pktmon list: $((Hide (& pktmon.exe list 2>&1)) -join ' | ')"
& pktmon.exe filter remove | Out-Null
& pktmon.exe filter add names -p 53 2>&1 | Out-Null
Say "LOOK pktmon start: $((& pktmon.exe start --capture --comp nics --pkt-size 0 --file-name "$dir\a.etl" 2>&1) -join ' | ')"
$name = 'seen-' + [guid]::NewGuid().ToString('N').Substring(0, 10) + '.example.com'
Resolve-DnsName -Name $name -Type A -ErrorAction SilentlyContinue | Out-Null
Start-Sleep 2
& pktmon.exe stop | Out-Null
& pktmon.exe etl2txt "$dir\a.etl" --out "$dir\a.txt" 2>&1 | Out-Null
$seen = @(Get-Content "$dir\a.txt" | Where-Object { $_ -match $name.Split('.')[0] })
Hide ($seen | Select-Object -First 4) | ForEach-Object { "    $_" }
Check "the look at the card sees a name ($($seen.Count) lines)" ($seen.Count -gt 0)

Say '== the card of the tunnel'
OwnTest 'TestOnWindowsTwoCards'
Check 'no card is left' (@(Get-NetAdapter -IncludeHidden | Where-Object { $_.Name -like 'ioGrid VPN*' }).Count -eq 0)
Say "LOOK devices left: $(@(Get-PnpDevice -ErrorAction SilentlyContinue | Where-Object { $_.FriendlyName -like '*ioGrid*' -or $_.FriendlyName -like '*Wintun*' } | ForEach-Object { $_.FriendlyName + ' ' + $_.Status }) -join ', ')"
Write-Output 'ENDED'
