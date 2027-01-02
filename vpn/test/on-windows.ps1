# The VPN for a whole computer, tried on a Windows that is thrown away afterwards, against the live service.
# It changes the system and uses less than 100 MB of somebody's line at home, so never on a computer that is used.
# An administrator runs it. Beside this folder lie iogrid-vpn.exe, wintun.dll, standin.exe (./test/standin) and the tests of three
# folders: computer.test.exe (go test -c ./computer), account.test.exe and secret.test.exe.
# The sign-in is tried against a server that is played. What needs the tunnel needs SIGN_IN as well (helpers.ps1), and without it
# the trial says so and ends there.
# In this folder may lie iogridd.test.exe (daemon: cargo test --no-run -p iogrid-routing --test past_the_vpn).
# The addresses that it sees are homes: it says "same" or "another" and the country, and hides every address in what it
# prints. Each line of a check begins with "ok " or "WRONG ", and the last line is ENDED.
# Plain ASCII: Windows PowerShell 5.1 reads a file without a mark as the code page of the computer.
#
#   on-windows.ps1 [place] [other place]
param([string]$First = '', [string]$Second = '')
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'

$here = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path (Join-Path $here 'computer.test.exe'))) { $here = Split-Path -Parent $here }
$env:ON_A_WINDOWS_TO_THROW_AWAY = '1'
. (Join-Path $here 'test\helpers.ps1')
$data = Join-Path $home_ 'Data'

# Everything about the network that the VPN might change. Its own card may stay, with the address of nobody: see AtCard.
function Network { AllOfIt | Where-Object { $_ -notmatch '^(route|address|card|names|adapter) .*ioGrid VPN' } }
function AtCard {
    Get-NetIPAddress -InterfaceAlias 'ioGrid VPN' -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -ne '192.0.0.8' } | ForEach-Object { "address $($_.IPAddress)" }
    Get-NetRoute -InterfaceAlias 'ioGrid VPN' -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.DestinationPrefix -notmatch '^(224\.0\.0\.0/4|(255\.255\.255\.255|192\.0\.0\.8)/32)$' } | ForEach-Object { "route $($_.DestinationPrefix)" }
    (Get-DnsClientServerAddress -InterfaceAlias 'ioGrid VPN' -AddressFamily IPv4 -ErrorAction SilentlyContinue).ServerAddresses | Where-Object { $_ } | ForEach-Object { "names $_" }
}
function HasCard { [bool](Get-NetAdapter -IncludeHidden -Name 'ioGrid VPN' -ErrorAction SilentlyContinue) }
function AllOfIt {
    Get-NetRoute | ForEach-Object { "route $($_.DestinationPrefix) $($_.NextHop) $($_.InterfaceAlias) $($_.RouteMetric)" } | Sort-Object
    Get-NetIPAddress | ForEach-Object { "address $($_.IPAddress) $($_.InterfaceAlias)" } | Sort-Object
    Get-NetIPInterface | ForEach-Object { "card $($_.InterfaceAlias) $($_.AddressFamily) $($_.InterfaceMetric) $($_.AutomaticMetric) $($_.NlMtu) $($_.Forwarding)" } | Sort-Object
    Get-DnsClientServerAddress | ForEach-Object { "names $($_.InterfaceAlias) $($_.AddressFamily) $($_.ServerAddresses -join ',')" } | Sort-Object
    Get-NetAdapter -IncludeHidden | ForEach-Object { "adapter $($_.Name)" } | Sort-Object
    Get-NetFirewallRule | Where-Object { $_.DisplayName -like '*ioGrid*' } | ForEach-Object { "rule $($_.DisplayName)" }
    "filters $(Filters)"
}
function Filters {
    & netsh.exe wfp show filters "file=$dir\filters.xml" | Out-Null
    @(Select-String -Path "$dir\filters.xml" -Pattern 'ioGrid VPN: ' -SimpleMatch).Count
}
function AsBefore($what = 'everything is as before') {
    $d = @(Compare-Object $before @(Network) | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" }) + @(AtCard | ForEach-Object { "at the card of the tunnel: $_" })
    Check $what ($d.Count -eq 0)
    Show $d
}

# What goes out at the card itself. The tunnel's own card has no number of this kind.
function Watch([string[][]]$what) {
    & pktmon.exe stop | Out-Null
    & pktmon.exe filter remove | Out-Null
    $n = 0
    foreach ($w in $what) { $n++; & pktmon.exe filter add "f$n" @w 2>&1 | Out-Null }
    & pktmon.exe start --capture --comp nics --pkt-size 0 --file-name "$dir\w.etl" 2>&1 | Out-Null
    if ($LASTEXITCODE) { Write-Output "WRONG the look at the card does not begin: $LASTEXITCODE" }
}
function Unwatch {
    Start-Sleep 2
    & pktmon.exe stop | Out-Null
    Remove-Item "$dir\w.txt" -ErrorAction SilentlyContinue
    & pktmon.exe etl2txt "$dir\w.etl" --out "$dir\w.txt" 2>&1 | Out-Null
    @(Get-Content "$dir\w.txt" | Where-Object { $_ -match "^\s*$mac >" } | ForEach-Object { $_.Trim() -replace '^.*?ethertype ', '' } | Where-Object { $_ -notmatch 'api\.iogrid\.org' })
}
function ToInternet($lines) {
    @($lines | Where-Object { ($_ -match '> (\d+\.\d+\.\d+\.\d+)[.:]' -and $Matches[1] -notmatch $own4 -and $services -notcontains $Matches[1]) -or $_ -match '^IPv6.*> [23][0-9a-f]{3}:' })
}
# Windows asks everybody in the local network what an address is called, when no name server knows it. In a network that the
# person calls private this goes out also while the VPN is on, as the question for the printer does. An address of this very
# network, or of its name server, tells nobody there anything. Every other one tells them whom this computer has to do with.
function AboutThisNetwork($line) {
    if ($line -notmatch '> (224\.0\.0\.251|ff02::fb)\.5353: \d+ PTR \(Q[MU]\)\? (\d+)\.(\d+)\.(\d+)\.(\d+)\.in-addr\.arpa\. \(\d+\)$') { return $false }
    $of = $Matches[5], $Matches[4], $Matches[3], $Matches[2] -join '.'
    $of -match $own4 -or @($asked, $router, $mine) -contains $of
}
$names = @(@('-p', '53'), @('-p', '853'), @('-p', '5353'), @('-p', '5355'), @('-p', '137'))
$begins = $names + @(, @('-t', 'TCP', 'SYN')) + @(, @('-t', 'UDP', '-p', '443'))
function Ask($name) { Resolve-DnsName -Name $name -Type A -DnsOnly:$false -ErrorAction SilentlyContinue | Out-Null }
function NewName { 'seen' + [guid]::NewGuid().ToString('N').Substring(0, 10) + '.example.org' }

# One line for each request, as fast as they come: whose address a website sees. The second kind is a program that has had
# its connection open all the time. It says why a request got no answer, and goes on after its end for 8 seconds at most, until
# an answer is the one that is there to be in the end: one request that is lost says nothing about where the next one goes.
$looker = {
    param($file, $own, $there)
    $began = Get-Date
    while (-not (Test-Path "$file.stop")) {
        $a = ''
        foreach ($l in (& curl.exe -s -m 2 https://1.1.1.1/cdn-cgi/trace 2>$null)) { if ($l -match '^ip=(.+)') { $a = $Matches[1] } }
        $a = $(if ($a -eq $own) { 'own' } elseif ($a -eq '') { 'none' } elseif ($a -eq $there) { 'first' } else { 'other' })
        Add-Content $file ('{0:N1} {1}' -f ((Get-Date) - $began).TotalSeconds, $a)
        Start-Sleep -Milliseconds 100
    }
}
$keeper = {
    param($file, $own, $last)
    [Net.ServicePointManager]::SecurityProtocol = 'Tls12'
    Add-Type -AssemblyName System.Net.Http
    $c = New-Object Net.Http.HttpClient; $c.Timeout = [TimeSpan]::FromSeconds(3)
    $began = Get-Date; $end = $null
    while ($true) {
        $a = ''; $why = ''; $asks = Get-Date
        try { foreach ($l in $c.GetStringAsync('https://1.1.1.1/cdn-cgi/trace').GetAwaiter().GetResult().Split("`n")) { if ($l -match '^ip=(.+)') { $a = $Matches[1] } } }
        catch { $e = $_.Exception; while ($e.InnerException) { $e = $e.InnerException }; $why = ' after {0:N1} s: {1}' -f ((Get-Date) - $asks).TotalSeconds, $e.Message }
        $a = $(if ($a -eq $own) { 'own' } elseif ($a -eq '') { 'none' } else { 'another' })
        Add-Content $file ('{0:N1} {1}{2}' -f ((Get-Date) - $began).TotalSeconds, $a, $why)
        if (Test-Path "$file.stop") {
            if (-not $end) { $end = (Get-Date).AddSeconds(8) }
            if ($a -eq $last -or (Get-Date) -gt $end) { break }
        }
        Start-Sleep -Milliseconds 300
    }
}
function Begin($how, $name, $more) {
    $f = Join-Path $dir $name
    Remove-Item $f, "$f.stop" -ErrorAction SilentlyContinue
    $job = Start-Job $how -ArgumentList (@($f) + $more)
    for ($i = 0; $i -lt 60 -and -not (Test-Path $f); $i++) { Start-Sleep -Milliseconds 250 }
    [pscustomobject]@{ file = $f; job = $job }
}
function Finish($l) { New-Item "$($l.file).stop" -Force | Out-Null; Wait-Job $l.job -Timeout 25 | Out-Null; Remove-Job $l.job -Force; @(Get-Content $l.file) }
function Looked($lines) {
    $was = ''; $all = @()
    foreach ($l in $lines) { $at, $a = $l.Split(' ')[0, 1]; if ($a -ne $was) { $all += "$a from $at s"; $was = $a } }
    $all -join ', '
}
function Unanswered($lines) { $n = @($lines | Where-Object { $_ -match '^\S+ none' }); Say "LOOK its requests without an answer: $($n.Count)"; Show $n 8 }
function OwnTest($what, $name, $not = '^none$', $file = 'computer.test.exe') {
    $out = & (Join-Path $here $file) '-test.run' $name '-test.skip' $not '-test.v' '-test.timeout' '400s' 2>&1
    $good = $LASTEXITCODE -eq 0
    Show ($out | Where-Object { "$_" -notmatch '^=== (RUN|PAUSE|CONT)' }) 200
    Check $what $good
}

Part 'where'
Say ((Get-CimInstance Win32_OperatingSystem).Caption + ' build ' + [Environment]::OSVersion.Version.Build)
Check 'an administrator runs this' ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$route = Get-NetRoute -DestinationPrefix '0.0.0.0/0' | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
$card = $route.ifIndex; $router = $route.NextHop
$mac = (Get-NetAdapter -InterfaceIndex $card).MacAddress
$mine = (Get-NetIPAddress -InterfaceIndex $card -AddressFamily IPv4).IPAddress
$asked = @((Get-DnsClientServerAddress -InterfaceIndex $card -AddressFamily IPv4).ServerAddresses)[0]
$services = @(Resolve-DnsName api.iogrid.org -ErrorAction SilentlyContinue | ForEach-Object { $_.IPAddress })
$at = Seen; $own = $at.ip
Say "this computer goes out in $($at.country)"
# As somebody who has told Windows that this is their network. Windows itself calls a new one public.
function Call($name) { Set-NetConnectionProfile -InterfaceIndex $card -NetworkCategory $name }
Say "LOOK Windows calls this network $((Get-NetConnectionProfile -InterfaceIndex $card).NetworkCategory)"
Call 'Private'
# Somebody who answers in the local network of every computer that we rent.
function Beside { & curl.exe -s -m 4 -o NUL http://169.254.169.254/; $LASTEXITCODE -eq 0 }
Check 'somebody answers in the local network' (Beside)
Check 'there is internet' ($own -ne '')
$ping = Test-Connection $router -Count 2 -Quiet
Say "the router answers a ping: $ping"

# As ioGrid's program lies there and runs (installer/windows): a program that we have, in its place and under its account.
$iogridd = Join-Path $env:ProgramFiles 'iogrid\iogridd.exe'
New-Item -ItemType Directory -Force (Split-Path $iogridd) | Out-Null
Copy-Item "$env:SystemRoot\System32\curl.exe" $iogridd
function HasIogridd { & sc.exe create iogridd binPath= "\`"$iogridd\`" run" obj= 'NT AUTHORITY\LocalService' | Out-Null }
HasIogridd
Say "LOOK the service iogridd: $((Get-CimInstance Win32_Service -Filter "Name='iogridd'").PathName) as $((Get-CimInstance Win32_Service -Filter "Name='iogridd'").StartName)"
$trace = '-s -m 8 https://www.cloudflare.com/cdn-cgi/trace'
$r = RunAs 'S-1-5-19' $iogridd "--interface $mine $trace"
Check 'without the VPN ioGrid''s program goes out' ((Trace $r.lines).ip -eq $own)
# And what iogridd itself does with its sockets, when that lies here.
function Iogridd_($when) {
    $file = Join-Path $here 'test\iogridd.test.exe'
    if (-not (Test-Path $file)) { Write-Output "NOT RUN ${when}: iogridd itself"; return }
    Copy-Item $file $iogridd -Force
    $r = RunAs 'S-1-5-19' $iogridd '--ignored --nocapture'
    Copy-Item "$env:SystemRoot\System32\curl.exe" $iogridd -Force
    foreach ($what in @('guard', 'the address that it gives customers'), @('customer', 'a connection of a customer'), @('client', 'what it asks our server'), @('udp', 'a UDP socket')) {
        $saw = @($r.lines | Where-Object { $_ -match "SAW $($what[0]) " }) -join ' '
        $saw = @([regex]::Matches($saw, '\d+(\.\d+){3}') | ForEach-Object { $_.Value } | Where-Object { $_ -notmatch $own4 } | Sort-Object -Unique) -join ' '
        Check "${when}, iogridd itself: $($what[1]) is this computer's own" ($saw -eq $own)
    }
    if ($r.code -ne 0) { Show $r.lines }
}
Iogridd_ 'without the VPN'

# Others on this computer: one is at the screen later, one never.
$word = 'Aa1!' + [guid]::NewGuid().ToString('N')
foreach ($who in 'person', 'visitor') {
    New-LocalUser $who -Password (ConvertTo-SecureString $word -AsPlainText -Force) -PasswordNeverExpires | Out-Null
    Add-LocalGroupMember -SID 'S-1-5-32-545' -Member $who -ErrorAction SilentlyContinue
}
Add-LocalGroupMember -SID 'S-1-5-32-559' -Member visitor # may have tasks

Part 'without the VPN the look at the card sees everything that it looks for below'
New-NetIPAddress -InterfaceIndex $card -IPAddress 2001:db8:77::5 -PrefixLength 64 -PolicyStore ActiveStore | Out-Null
New-NetNeighbor -InterfaceIndex $card -IPAddress 2001:db8:77::1 -LinkLayerAddress 02-00-00-00-00-01 -State Permanent -PolicyStore ActiveStore | Out-Null
New-NetRoute -InterfaceIndex $card -DestinationPrefix ::/0 -NextHop 2001:db8:77::1 -PolicyStore ActiveStore | Out-Null
Start-Sleep 3
Watch $begins
$name = NewName; Ask $name
Seen | Out-Null
& curl.exe -6 -s -m 3 -o NUL 'https://[2606:4700:4700::1111]/'
$out = Unwatch
Check 'a name' (@($out | Where-Object { $_ -match $name }).Count -gt 0)
Check 'a connection' (@(ToInternet $out | Where-Object { $_ -match '^IPv4.*Flags \[S' }).Count -gt 0)
Check 'a connection over IPv6' (@(ToInternet $out | Where-Object { $_ -match '^IPv6' }).Count -gt 0)
function NoIPv6 {
    Remove-NetRoute -InterfaceIndex $card -DestinationPrefix ::/0 -Confirm:$false
    Remove-NetNeighbor -InterfaceIndex $card -IPAddress 2001:db8:77::1 -Confirm:$false
    Remove-NetIPAddress -InterfaceIndex $card -IPAddress 2001:db8:77::5 -Confirm:$false
}
NoIPv6
Start-Sleep 2
$before = @(Network)

Part 'what needs a tunnel of the test''s own'
OwnTest 'nobody comes in through the tunnel, and the rest of system_windows_test.go' 'OnWindows' 'InternetSharing'
AsBefore
Part 'the tests of the folder, on Windows'
OwnTest 'they pass' 'Test([^O]|O[^n]|On[^W])' '^TestSecondKey$|^TestTheRefusalsOfTheRealServer$|^TestOneScriptTakesItAway$|^TestTheSocket$/^the_contract$' # these read files of the repository
OwnTest 'those of the sign-in' '.' '^none$' 'account.test.exe'
OwnTest 'those of what Windows seals' '.' '^none$' 'secret.test.exe'

Part 'install'
$r = RunAs 'visitor' $new 'install' $word
Show $r.lines; Check 'not without an administrator' ($r.code -eq 1)
Show (& $new install 2>&1); Check 'installed' ($LASTEXITCODE -eq 0)
Start-Sleep 1
Show (& $vpn status --json 2>&1)
Check 'it is off' ((State) -eq 'off')
Say "LOOK the service: $((Service_).State), $((Service_).StartMode), $((Service_).StartName)"
Say "LOOK the folder: $((Get-Acl $home_).Sddl)"
Check 'the number and the log are for the system and administrators alone' ((Get-Acl $data).Sddl -match 'D:P(AI)?\(A;OICI;FA;;;SY\)\(A;OICI;FA;;;BA\)$')
Show (Get-ChildItem $data | ForEach-Object { "$($_.Name) $((Get-Acl $_.FullName).Sddl)" })
$r = RunAs 'visitor' "$env:SystemRoot\System32\cmd.exe" "/c type `"$data\state.json`"" $word
Check 'another account does not read the number' ($r.code -ne 0)
AsBefore 'nothing of the network has changed'
Show (& $vpn places | Select-Object -First 50) 50

Part 'the sign-in, with our server played here'
$session = "$env:LOCALAPPDATA\ioGrid VPN\session"
StandIns
AskAt $played
Turn $played
$r = & $vpn on 2>&1; $rc = $LASTEXITCODE; Show $r
Check 'nobody is signed in: it does not go on, and names the command' ($rc -eq 1 -and "$r" -match 'Sign in first: iogrid-vpn sign-in')
$r = Typed 'somebody', $email, '000000', '', '123456'; $rc = $LASTEXITCODE; Show $r
Check 'a wrong address and a wrong code have their sentence' ("$r" -match 'not an email address' -and "$r" -match 'That is not the code')
Check 'then somebody is signed in, and has 2 GRID' ($rc -eq 0 -and "$r" -match "Signed in as $email" -and "$r" -match '2\.00 GRID')
for ($i = 0; $i -lt 40 -and (Status).available -ne '2000000000'; $i++) { Start-Sleep -Milliseconds 500 }
$s = Status; Check 'the service says so too, and has asked our server' ($s.signed_in -and $s.available -eq '2000000000')
Check 'nobody reads the key, not even with the rights of an administrator' ((Test-Path "$data\state.json") -and -not (Readable "$data\state.json" 'iog_'))
Check 'nor who it is and the sign-in' ((Test-Path $session) -and -not (Readable $session $email, 'renews-', 'opens-'))
$r = RunAs 'visitor' "$env:SystemRoot\System32\cmd.exe" "/c type `"$session`"" $word
Check 'another account does not read that file at all' ($r.code -ne 0)
$r = Typed; Show $r; Check 'once more: it only says who it is' ($LASTEXITCODE -eq 0 -and "$r" -match "Signed in as $email" -and "$r" -notmatch 'Email: ')
Check 'the GRID is used up' (Happens 'used-up')
$r = & $vpn on 2>&1; $rc = $LASTEXITCODE; Show $r
Check 'it says so, and does not go on' ($rc -eq 1 -and "$r" -match 'Your GRID is used up' -and (Status).signed_in)
Check 'there is some again, and this computer is signed out on another device' ((Happens 'given') -and (Happens 'signed-out'))
$r = & $vpn on 2>&1; $rc = $LASTEXITCODE; Show $r
Check 'it says so, and does not go on with anything else' ($rc -eq 1 -and "$r" -match 'sign' -and -not (Status).signed_in)
$r = Typed $email, '123456'; Show $r; Check 'signed in again' ($LASTEXITCODE -eq 0 -and (Status).signed_in)
Restart-Service iogrid-vpn; Check 'the service starts anew: still' ((Until 'off' 20) -and (Status).signed_in)
$r = & $vpn sign-out 2>&1; Show $r; Check 'signed out' ($LASTEXITCODE -eq 0 -and -not (Status).signed_in -and -not (Test-Path $session))
AsBefore 'nothing of the network has changed by that'

Part 'the real VPN'
if (-not $env:SIGN_IN) {
    Say 'NOT RUN everything that needs the tunnel: SIGN_IN is not set'
    $r = Typed $email, '123456'; Show $r; Check 'signed in once more' ($LASTEXITCODE -eq 0 -and (Devices $played) -eq 1)
    Show (& $vpn uninstall --forget 2>&1); Check 'nothing is left' ($LASTEXITCODE -eq 0 -and -not (Service_) -and -not (Test-Path $data))
    Check 'nor in the account' ((Devices $played) -eq 0 -and -not (Test-Path $session))
    Write-Output 'ENDED'; return
}
Turn ''
AskAt $real
$r = Typed $email, '123456'; $rc = $LASTEXITCODE; Show $r
Check 'signed in, with the key of a test account' ($rc -eq 0 -and (Status).signed_in)

Part 'on'
$k = Begin $keeper 'kept.txt' @($own, 'another')
Start-Sleep 2
$began = Get-Date
if ($First) { Show (& $vpn on $First 2>&1) } else { Show (& $vpn on 2>&1) }
$rc = $LASTEXITCODE; Say "after $(Since $began)"
Check 'on' ($rc -eq 0)
if ($rc) {
    Show (Get-Content "$data\service.log" | Select-Object -Last 60) 60
    Show (Compare-Object $before @(Network) | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" })
    # What Windows itself has done to cards meanwhile.
    Show (Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Kernel-PnP/Configuration', 'Microsoft-Windows-DeviceSetupManager/Admin', 'System'; StartTime = $began.AddSeconds(-30) } -ErrorAction SilentlyContinue | Sort-Object TimeCreated | ForEach-Object { "$($_.TimeCreated.ToString('HH:mm:ss.fff')) $($_.ProviderName) $($_.Id) $($_.Message -replace '\s+', ' ' -replace '^(.{300}).*', '$1')" }) 80
    Write-Output 'ENDED'; exit 1
}
Start-Sleep 3
Show (& $vpn status --json)
$First = (Status).place
$at = Seen; $there = $at.ip
Say "a website sees $(if ($there -eq $own) { 'the same address' } else { 'another address' }), in $($at.country)"
Check 'a website sees another address' ($there -and $there -ne $own)
$r = RunAs 'S-1-5-18' "$env:SystemRoot\System32\curl.exe" $trace
Check 'the system goes out there too' ((Trace $r.lines).ip -eq $there)
$r = RunAs 'S-1-5-19' $iogridd "--interface $mine $trace"
Check 'ioGrid''s program keeps its own address' ((Trace $r.lines).ip -eq $own)
$r = RunAs 'S-1-5-19' $iogridd $trace
Check 'ioGrid''s program never goes out at the other one' ((Trace $r.lines).ip -eq '')
$r = RunAs 'S-1-5-18' $iogridd "--interface $mine $trace"
Check 'the same file under another account has no way past the tunnel' ((Trace $r.lines).ip -eq '')
Start-Sleep 2
$kept = Finish $k
Say "a program with a connection from before saw: $(Looked $kept)"
Check 'it was there before' ("$($kept[0])" -match ' own$')
Check 'and its connection does not go on past the tunnel: never again at the own address, and in the end at the other one' ((@($kept | ForEach-Object { $_.Split(' ')[1] }) -join ' ') -match '^(own )+((none|another) )*another$')
Unanswered $kept
Show (Compare-Object $before @(Network) | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" })
Say "LOOK what Windows says about the networks: $((Get-NetConnectionProfile | ForEach-Object { "$($_.InterfaceAlias) '$($_.Name)' $($_.IPv4Connectivity) $($_.NetworkCategory)" }) -join ', ')"

Part 'nothing goes past the tunnel'
New-NetIPAddress -InterfaceIndex $card -IPAddress 2001:db8:77::5 -PrefixLength 64 -PolicyStore ActiveStore | Out-Null
New-NetNeighbor -InterfaceIndex $card -IPAddress 2001:db8:77::1 -LinkLayerAddress 02-00-00-00-00-01 -State Permanent -PolicyStore ActiveStore | Out-Null
New-NetRoute -InterfaceIndex $card -DestinationPrefix ::/0 -NextHop 2001:db8:77::1 -PolicyStore ActiveStore | Out-Null
Start-Sleep 3
Watch $begins
1..3 | ForEach-Object { Ask (NewName) }
Ask 'seen-alone'
# A program looks up what an address of the internet is called: one that has a name, and one that has none.
foreach ($of in '8.8.8.8', '203.0.113.77') { try { [Net.Dns]::GetHostEntry($of) | Out-Null } catch { } }
Show (& curl.exe -s -m 8 -o NUL -w 'a page by its name: %{http_code}, its name after %{time_namelookup} s' https://example.com/)
$began = Get-Date; & curl.exe -6 -s -m 8 -o NUL 'https://[2606:4700:4700::1111]/'; $rc = $LASTEXITCODE
Say "over IPv6: exit $rc after $(Since $began)"
Check 'IPv6 is closed, and a program hears it at once' ($rc -eq 7 -and ((Get-Date) - $began).TotalSeconds -lt 2)
Show (& curl.exe -s -m 60 -o NUL -w '20 MB through the tunnel: %{http_code}, %{size_download} bytes, %{speed_download} bytes a second' 'https://speed.cloudflare.com/__down?bytes=20000000')
Check 'the router answers as before' ((Test-Connection $router -Count 2 -Quiet) -eq $ping)
$out = Unwatch
$past = @($out | Where-Object { $_ -match 'seen' -or $_ -match '\.(53|853): ' })
$alone = @($past | Where-Object { $_ -match 'seen-alone(\.local)?\.? ' })
$past = @($past | Where-Object { $alone -notcontains $_ })
Check 'no name is asked past the tunnel' ($past.Count -eq 0); Show $past 8
Say "LOOK a word without a dot is asked in the local network, as the printer has one: $($alone.Count) times"; Show $alone 2
Say "LOOK the name of an address of the internet is asked in the local network: $(@($out -match ' 8\.8\.8\.8\.in-addr').Count) times where it has one, $(@($out -match ' 77\.113\.0\.203\.in-addr').Count) times where it has none"
$past = @(ToInternet $out)
Check 'no connection begins beside the tunnel' ($past.Count -eq 0); Show $past 8
$out = @($out | Where-Object { $alone -notcontains $_ })
Say "LOOK what else left the card: $($out.Count) packets"; Show $out 8
NoIPv6

Part 'a network that means ill'
New-NetRoute -InterfaceIndex $card -DestinationPrefix 1.0.0.1/32 -NextHop $router -PolicyStore ActiveStore | Out-Null
Start-Sleep 6
Watch ($names + @(, @('-i', '1.0.0.1')) + @(, @('-i', '1.1.1.1')))
& curl.exe -s -m 4 -o NUL https://1.0.0.1/; Check 'a route of its own for one address: refused' ($LASTEXITCODE -eq 7)
& curl.exe -s -m 4 -o NUL --interface $mine https://1.1.1.1/; Check 'a program that asks for the card: refused' ($LASTEXITCODE -ne 0)
& ping.exe -n 1 -w 1000 1.0.0.1 | Out-Null
Check 'the name server of the network: refused' (-not (Resolve-DnsName -Name example.com -Server $asked -DnsOnly -ErrorAction SilentlyContinue))
$past = Unwatch
$known = @($past | Where-Object { AboutThisNetwork $_ })
$past = @($past | Where-Object { $known -notcontains $_ })
Check 'nothing has gone out at the card, but a question to this network about itself' ($past.Count -eq 0); Show $past 8
if ($known.Count) { Say "LOOK it was asked $($known.Count) times what an address of this network, or its name server, is called"; Show $known 2 }
Check 'it is still on' ((State) -eq 'on')
Remove-NetRoute -DestinationPrefix 1.0.0.1/32 -Confirm:$false
# The name server that the network gives can speak https, and Windows takes that by itself.
Set-DnsClientServerAddress -InterfaceIndex $card -ServerAddresses 8.8.8.8
Set-DnsClientDohServerAddress -ServerAddress 8.8.8.8 -AutoUpgrade $true -AllowFallbackToUdp $false
Start-Sleep 3
Watch $begins
1..3 | ForEach-Object { Ask (NewName) }
$past = @(ToInternet (Unwatch))
Check 'nor does a name go there over https' ($past.Count -eq 0); Show $past 8
Set-DnsClientDohServerAddress -ServerAddress 8.8.8.8 -AutoUpgrade $false -AllowFallbackToUdp $false
Set-DnsClientServerAddress -InterfaceIndex $card -ResetServerAddresses

Part 'a network that nobody has called their own'
Check 'in the own network somebody else there answers' (Beside)
Call 'Public'; Start-Sleep 2
Check 'then nobody there is reached' (-not (Beside) -and -not (Test-Connection $router -Count 2 -Quiet))
Check 'and the VPN goes on' ((State) -eq 'on' -and (Seen).ip -eq $there)
Call 'Private'; Start-Sleep 2
Check 'called the own one again: reached again' (Beside)

Part 'somebody takes the card of the tunnel away'
$l = Begin $looker 'card.txt' @($own, $there)
Disable-NetAdapter -Name 'ioGrid VPN' -Confirm:$false
Start-Sleep 1; Say "then it is: $(State)"
Check 'it is on again by itself' (Until 'on' 40)
Start-Sleep 2; $saw = Finish $l
Say "a website saw: $(Looked $saw)"
Check 'never the own address' (-not ($saw -match ' own'))
Check 'there are filters' ((Filters) -gt 10)

Part 'ioGrid''s program'
$r = RunAs 'S-1-5-19' $iogridd "--interface $mine -s -m 30 -o NUL -w `"%{http_code} %{size_download} %{speed_download}`" https://speed.cloudflare.com/__down?bytes=5000000"
Show $r.lines; Check '5 MB come to it' ("$($r.lines)" -match '200 5000000')
Iogridd_ 'while it is on'
& sc.exe delete iogridd | Out-Null; Start-Sleep 7
$r = RunAs 'S-1-5-19' $iogridd "--interface $mine $trace"
Check 'when it is no longer installed, its file has no way past' ((Trace $r.lines).ip -eq '')
HasIogridd; Start-Sleep 7
$r = RunAs 'S-1-5-19' $iogridd "--interface $mine $trace"
Check 'installed while the VPN is on, it has one' ((Trace $r.lines).ip -eq $own)
Check 'the VPN has stayed on' ((State) -eq 'on')

Part 'somebody else at the pipe'
foreach ($what in 'status', 'off') {
    $r = RunAs 'visitor' $vpn $what $word
    Show $r.lines; Check "another account, not at the screen: $what is refused" ($r.code -eq 1)
}
$r = RunAs 'S-1-5-19' $vpn 'off'
Show $r.lines; Check 'nor may a service of Windows with few rights' ($r.code -eq 1)
Check 'it is still on' ((State) -eq 'on')
function Knock { New-Object IO.Pipes.NamedPipeClientStream('.', 'ProtectedPrefix\Administrators\iogrid-vpn', [IO.Pipes.PipeDirection]::InOut, [IO.Pipes.PipeOptions]::None, [Security.Principal.TokenImpersonationLevel]::Identification) }
foreach ($line in '{"do":"on","place":"../x"}', '{"do":"x"}', 'x', ('x' * 9000)) {
    try {
        $p = Knock; $p.Connect(3000)
        $b = [Text.Encoding]::ASCII.GetBytes("$line`n"); $p.Write($b, 0, $b.Length); $p.Flush()
        $read = New-Object IO.StreamReader($p); Show "$($line.Substring(0, [Math]::Min(30, $line.Length))): $($read.ReadLine())"
    } catch { Show "$($line.Substring(0, [Math]::Min(30, $line.Length))): $($_.Exception.Message)" } finally { $p.Dispose() }
}
$silent = @(1..20 | ForEach-Object { $p = Knock; try { $p.Connect(300) } catch { }; $p })
$began = Get-Date; $s = State
Say "beside $(@($silent | Where-Object { $_.IsConnected }).Count) that say nothing: $s after $(Since $began)"
Check 'those who say nothing keep nobody out' ($s -eq 'on')
$silent | ForEach-Object { $_.Dispose() }

Part 'another place'
if (-not $Second) { $Second = @(& $vpn places | ForEach-Object { ($_ -split '\s+')[0] } | Where-Object { $_ -ne $First -and $_ -match 'frankfurt|london|paris|milan|stockholm|virginia|california' })[0] }
$l = Begin $looker 'move.txt' @($own, $there)
$began = Get-Date
Show (& $vpn on $Second 2>&1); $rc = $LASTEXITCODE; Say "after $(Since $began)"
Start-Sleep 2; $saw = Finish $l
Check 'moved' ($rc -eq 0)
Say "a website saw: $(Looked $saw)"
Check 'never the own address' (-not ($saw -match ' own'))
$at = Seen; $two = $at.ip; Say "now in $($at.country)"
Check 'another address' ($two -and $two -ne $own)
$r = RunAs 'S-1-5-19' $iogridd "--interface $mine $trace"
Check 'ioGrid''s program keeps its own address' ((Trace $r.lines).ip -eq $own)
Show (& $vpn on xx-nowhere 2>&1); $rc = $LASTEXITCODE
Check 'a place that is not there: it says so, and stays' ($rc -eq 1 -and (Status).state -eq 'on' -and (Status).place -eq $Second)

Part 'the network goes away and comes back'
Remove-NetRoute -InterfaceIndex $card -DestinationPrefix '0.0.0.0/0' -Confirm:$false
Start-Sleep 7
Check "it says so: $(State)" ((State) -eq 'connecting offline')
New-NetRoute -InterfaceIndex $card -DestinationPrefix '0.0.0.0/0' -NextHop $router -RouteMetric $route.RouteMetric -PolicyStore ActiveStore | Out-Null
Check 'it is on again' (Until 'on' 30)
Check 'at the same address' ((Seen).ip -eq $two)

Part 'killed'
$l = Begin $looker 'kill.txt' @($own, $two)
Stop-Process -Id (Service_).ProcessId -Force
Start-Sleep 1
Check 'it goes on by itself' (Until 'on' 30)
Start-Sleep 2; Say "a website saw: $(Looked (Finish $l))"
Stop-Process -Id (Service_).ProcessId -Force; Start-Sleep -Milliseconds 300
Check 'killed again: the own internet is there at once' ((Seen).ip -eq $own)
Check "and it stays off: $(Start-Sleep 3; State)" ((State) -eq 'failed interrupted')
AsBefore

Part 'off, with a program that has its connection open all the time'
Show (& $vpn on $First 2>&1); Check 'on once more' ($LASTEXITCODE -eq 0)
$k = Begin $keeper 'kept2.txt' @($own, 'own'); Start-Sleep 3
$began = Get-Date; Show (& $vpn off 2>&1); Say "after $(Since $began)"
Start-Sleep 5; $saw = Finish $k
Say "the program saw: $(Looked $saw)"
Check 'it was there, and is back at the own address' ("$($saw[0])" -match ' another$' -and "$($saw[-1])" -match ' own$')
Unanswered $saw
Check 'the own address' ((Seen).ip -eq $own)
AsBefore

Part 'an administrator stops the service while it is on, and starts it'
Show (& $vpn on $First 2>&1); Check 'on' ($LASTEXITCODE -eq 0)
Stop-Service iogrid-vpn
Check 'the own address at once' ((Seen).ip -eq $own)
AsBefore
Check 'and the card has gone with it' (-not (HasCard))
Start-Service iogrid-vpn
Check 'it goes on by itself' (Until 'on' 30)
Show (& $vpn off 2>&1)

Part 'the number is deleted while it is on'
Show (& $vpn on $First 2>&1)
Remove-Item $data -Recurse -Force -ErrorAction SilentlyContinue
Say "LOOK left of it: $(@(Get-ChildItem $data -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join ', ')"
Show (& $vpn off 2>&1); Check 'off' ($LASTEXITCODE -eq 0 -and (State) -eq 'off')
Check 'the own address' ((Seen).ip -eq $own)
AsBefore
Show (& $vpn on $First 2>&1)
Remove-Item $data -Recurse -Force -ErrorAction SilentlyContinue
Stop-Process -Id (Service_).ProcessId -Force; Start-Sleep 4
Check 'killed in that state: the own address too' ((Seen).ip -eq $own)
Check "it is off, as a new computer: $(State)" ((State) -eq 'off')
AsBefore

Part 'a hotel'
# It has a name server and a page of its own, and lets nobody out. Windows calls it public, as every new network.
Call 'Public'
$hotel = Start-Job -ArgumentList $mine {
    param($mine)
    $page = [Text.Encoding]::ASCII.GetBytes('<title>Sign in</title>Welcome to the hotel')
    $web = New-Object Net.HttpListener; $web.Prefixes.Add('http://+:80/'); $web.Start(); $visit = $web.BeginGetContext($null, $null)
    $names = New-Object Net.Sockets.UdpClient (New-Object Net.IPEndPoint ([Net.IPAddress]$mine), 53)
    while ($true) {
        if ($visit.IsCompleted) {
            $c = $web.EndGetContext($visit); $c.Response.OutputStream.Write($page, 0, $page.Length); $c.Response.Close()
            $visit = $web.BeginGetContext($null, $null)
        }
        while ($names.Available) {
            $from = New-Object Net.IPEndPoint ([Net.IPAddress]::Any), 0
            $q = $names.Receive([ref]$from)
            for ($end = 12; $q[$end]; $end += $q[$end] + 1) { }
            $a = [byte[]]$q[0..($end + 4)]; $isIPv4 = $a[$end + 2] -eq 1
            $a[2] = 0x81; $a[3] = 0x80; $a[7] = [int]$isIPv4; 8..11 | ForEach-Object { $a[$_] = 0 }
            if ($isIPv4) { $a += [byte[]](0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 1, 0, 4) + ([Net.IPAddress]$mine).GetAddressBytes() }
            [void]$names.Send($a, $a.Length, $from)
        }
        Start-Sleep -Milliseconds 20
    }
}
$abroad = '1.0.0.0-9.255.255.255', '11.0.0.0-126.255.255.255', '128.0.0.0-169.253.255.255', '173.0.0.0-191.255.255.255', '193.0.0.0-223.255.255.255'
function Hotel {
    Set-DnsClientServerAddress -InterfaceIndex $card -ServerAddresses $mine
    New-NetFirewallRule -DisplayName 'a hotel' -Direction Outbound -Action Block -InterfaceAlias $route.InterfaceAlias -RemoteAddress $abroad | Out-Null
    Clear-DnsClientCache
}
function SignedIn { Remove-NetFirewallRule -DisplayName 'a hotel'; Set-DnsClientServerAddress -InterfaceIndex $card -ResetServerAddresses; Clear-DnsClientCache }
function Page { "$(& curl.exe -s -m 5 http://example.com/)" -match 'Welcome to the hotel' }
Start-Sleep 3; Hotel
Check 'without the VPN its page opens, and nothing else' ((Page) -and -not (Seen).ip)
SignedIn; Show (& $vpn on $First 2>&1); Hotel
# The network card stays the same, so only somebody who wants something finds the tunnel silent.
for ($began = Get-Date; ((Get-Date) - $began).TotalSeconds -lt 90 -and (State) -ne 'connecting sign_in';) { & curl.exe -s -m 2 -o NUL https://1.1.1.1/ }
Check "it is on, and the hotel begins: after $(Since $began) it says so: $(State)" ((State) -eq 'connecting sign_in')
Check 'the page of the hotel opens' (Page)
Check 'nothing of ours is in the way' ((Filters) -eq 0 -and -not (AtCard))
SignedIn; $began = Get-Date; Check 'signed in: it goes on by itself' (Until 'on' 45); Say "after $(Since $began)"
Check 'not at the own address' (@('', $own) -notcontains (Seen).ip)
Show (& $vpn off 2>&1); Hotel
$began = Get-Date; Show (& $vpn on $First 2>&1); Check "switched on in the hotel: after $(Since $began) it says so: $(State)" ((State) -eq 'connecting sign_in')
Check 'the page of the hotel opens' (Page)
SignedIn; Check 'signed in: it goes on by itself' (Until 'on' 45)
Show (& $vpn off 2>&1); Stop-Job $hotel; Show (Receive-Job $hotel 2>&1); Remove-Job $hotel -Force
Call 'Private'; Start-Sleep 2; AsBefore

Part 'beside another VPN'
function Other_ { New-NetRoute -InterfaceIndex 1 -DestinationPrefix 128.0.0.0/1 -NextHop 0.0.0.0 -PolicyStore ActiveStore | Out-Null }
function NoOther { Remove-NetRoute -InterfaceIndex 1 -DestinationPrefix 128.0.0.0/1 -Confirm:$false }
Other_; NoOther; Start-Sleep 1
Say 'LOOK what this test changes by itself, without the VPN:'
Show (Compare-Object $before @(Network) | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" })
$before = @(Network)
Other_
Show (& $vpn on $First 2>&1); $rc = $LASTEXITCODE
Check "it does not go on, and says why: $(State)" ($rc -eq 1 -and (State) -eq 'failed no_way_beside')
Check 'the other one has its route as before' (@(Get-NetRoute -DestinationPrefix 128.0.0.0/1 | Where-Object { $_.ifIndex -eq 1 }).Count -eq 1)
NoOther
Show (& $vpn off 2>&1)
AsBefore

Part 'the person at the screen'
if (SignIn 'person' $word) {
    Say 'signed in'
    # The one before has signed in to the VPN, and this one has not.
    $r = RunAs 'person' $vpn 'status --json'
    Check 'nobody uses the GRID of the one before' ($r.code -eq 0 -and -not ("$($r.lines)" | ConvertFrom-Json).signed_in)
    $r = RunAs 'person' $vpn "on $First"
    Show $r.lines; Check 'so it does not go on' ($r.code -eq 1 -and "$($r.lines)" -match 'Sign in first')
    Set-Content "$dir\typed.txt" $email, '123456' -Encoding Ascii
    $r = RunAs 'person' $vpn "sign-in < $dir\typed.txt"
    Show $r.lines; Check 'this one signs in' ($r.code -eq 0)
    foreach ($what in 'status', "on $First", 'off') {
        $r = RunAs 'person' $vpn $what
        Show $r.lines; Check "may: $($what.Split(' ')[0])" ($r.code -eq 0)
    }
    # As a window of .NET asks (docs/contracts/vpn-computer-v1.md), in the hands of somebody who is no administrator.
    Set-Content "$dir\window.ps1" @'
$p = New-Object IO.Pipes.NamedPipeClientStream('.', 'ProtectedPrefix\Administrators\iogrid-vpn', [IO.Pipes.PipeDirection]::InOut, [IO.Pipes.PipeOptions]::None, [Security.Principal.TokenImpersonationLevel]::Identification)
$p.Connect(3000)
$w = New-Object IO.StreamWriter($p); $r = New-Object IO.StreamReader($p)
1..2 | ForEach-Object { $w.WriteLine('{"do":"status"}'); $w.Flush(); $r.ReadLine() }
'@
    $r = RunAs 'person' "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" "-NoProfile -ExecutionPolicy Bypass -File $dir\window.ps1"
    Show $r.lines; Check 'may: a window of .NET, two lines on one connection' (@($r.lines -match '^{"state":"off"').Count -eq 2)
    $r = RunAs 'visitor' $vpn 'status' $word
    Check 'the other one still may not' ($r.code -eq 1)
    # It knocks without a pause, and keeps as many connections as it can.
    Set-Content "$dir\knock.ps1" @'
$n = 0; $kept = New-Object Collections.Queue
for ($began = Get-Date; -not (Test-Path "$PSScriptRoot\knock.stop") -and ((Get-Date) - $began).TotalSeconds -lt 120;) {
    $p = New-Object IO.Pipes.NamedPipeClientStream('.', 'ProtectedPrefix\Administrators\iogrid-vpn', [IO.Pipes.PipeDirection]::InOut, [IO.Pipes.PipeOptions]::None, [Security.Principal.TokenImpersonationLevel]::Identification)
    try { $p.Connect(20); $n++; $kept.Enqueue($p) } catch { $p.Dispose() }
    if ($kept.Count -gt 40) { $kept.Dequeue().Dispose() }
    if ($n -eq 20) { New-Item "$PSScriptRoot\knock.begun" -Force | Out-Null }
}
"knocked $n times"
'@
    $knocks = Start-Job { param($here, $word) . (Join-Path $here 'test\helpers.ps1'); (RunAs 'visitor' "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" "-NoProfile -ExecutionPolicy Bypass -File $dir\knock.ps1" $word 150).lines } -ArgumentList $here, $word
    for ($i = 0; $i -lt 40 -and -not (Test-Path "$dir\knock.begun"); $i++) { Start-Sleep 1 }
    Check 'the other one knocks' (Test-Path "$dir\knock.begun")
    foreach ($what in 'status', "on $First", 'status', 'off', 'status') {
        $r = RunAs 'person' $vpn $what
        Show $r.lines; Check "may, while the other one knocks: $($what.Split(' ')[0])" ($r.code -eq 0)
    }
    New-Item "$dir\knock.stop" -Force | Out-Null
    Show (Receive-Job $knocks -Wait -AutoRemoveJob)
    $r = RunAs 'person' $vpn "on $First"; Check 'on, for who sits there' ($r.code -eq 0)
    if (SignIn 'visitor' $word) {
        Check "another person sits down: it goes off and says so: $(Start-Sleep 7; State)" ((State) -eq 'failed other_person')
        Check 'the own address' ((Seen).ip -eq $own)
        $r = RunAs 'visitor' $vpn 'status'; Show $r.lines
    } else { Say 'NOT RUN another person at the screen' }
    & logoff.exe console 2>&1 | Out-Null
} else { Say "NOT RUN nobody could be signed in at the screen: $((& query.exe session 2>&1) -join ' | ')" }

Part 'uninstall while it is on'
function Number { (Get-Content "$data\state.json" | ConvertFrom-Json).number }
$r = Typed $email, '123456'; Show $r; Check 'nobody sits there any more: whoever asks signs in for themselves' ($LASTEXITCODE -eq 0 -and (Status).signed_in)
Show (& $vpn on $First 2>&1); Check 'on' ($LASTEXITCODE -eq 0)
Copy-Item "$data\service.log" "$dir\service.log"
$keys = Devices $real # one of the person is there as well: nobody else can end that
$began = Get-Date; Show (& $vpn uninstall 2>&1); Check 'uninstalled' ($LASTEXITCODE -eq 0); Say "after $(Since $began)"
Check 'the own address' ((Seen).ip -eq $own)
AsBefore
Check 'no card is left' (-not (HasCard))
Check 'nothing is left of who was signed in, and no number' (-not (Test-Path $data) -and -not (Test-Path $session))
Check "nor in the account: $keys, then $(Devices $real)" ($keys -and (Devices $real) -eq $keys - 1)
Show (& $new install 2>&1); Start-Sleep 1
Check 'installed again: nobody is signed in, and it is off' (-not (Status).signed_in -and (State) -eq 'off')
$was = Number
Show (& $new install 2>&1); Check 'installed over it' ($LASTEXITCODE -eq 0 -and (Number) -eq $was)
PaidMonth
Show (& $vpn uninstall 2>&1)
Check 'while a month is paid on it: only the number is left' ((@(Get-ChildItem $home_ -Recurse -File | ForEach-Object { $_.Name }) -join ' ') -eq 'state.json')
Show (& $new install 2>&1); Start-Sleep 1
Check 'installed again: the same number, and off' ($was -and (Number) -eq $was -and (Status).state -eq 'off')
New-Item -ItemType Directory -Force "$dir\copy" | Out-Null; Copy-Item $new "$dir\copy"
Show (& "$dir\copy\iogrid-vpn.exe" uninstall --forget 2>&1); Check 'uninstalled by a copy that lies alone in another folder, with the number' ($LASTEXITCODE -eq 0)
Check 'no file is left' (-not (Test-Path $home_)); Show (Get-ChildItem $home_ -Recurse -ErrorAction SilentlyContinue | ForEach-Object { $_.FullName })
Check 'no process and no service is left' (-not (Get-Process iogrid-vpn -ErrorAction SilentlyContinue) -and -not (Service_))
Check 'no driver is left' (-not ((& pnputil.exe /enum-drivers) -match 'wintun'))
Say "LOOK in the folder of Windows until the next restart: $(@(Get-ChildItem "$env:SystemRoot\Temp\iogrid-vpn.exe.*", "$env:SystemRoot\Temp\wintun.dll.*" -ErrorAction SilentlyContinue).Count) files"
Say "LOOK what Windows itself remembers of the card: $(@(Get-ChildItem 'HKLM:\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces' | Where-Object { $_.PSChildName -like '{5f6b1f0a*' } | ForEach-Object { "its number, name servers '$($_.GetValue('NameServer'))'" }) -join ', '), networks $(@(Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\NetworkList\Profiles' | ForEach-Object { $_.GetValue('ProfileName') }) -join ', ')"

Part 'what the service has said'
$log = @(Get-Content "$dir\service.log"); Show $log 80
Check 'no place is in it' (-not ($log | Where-Object { $_ -match "$First|$Second" }))
$again = 0; $was = ''
foreach ($l in $log) { $text = ($l -split ' ', 3)[-1]; if ($text -eq $was) { $again++ }; $was = $text }
Check "it does not repeat itself: $again" ($again -le 2)

Part 'somebody beside, while this computer shares its internet'
OwnTest 'nobody speaks into the tunnel' 'InternetSharing'
Write-Output 'ENDED'
