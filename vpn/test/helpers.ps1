# What the trials on a Windows that is thrown away have in common: on-windows.ps1 and switch-on-windows.ps1 begin with it.
# Before it, $here is the folder with iogrid-vpn.exe. Plain ASCII, for Windows PowerShell 5.1.

$new = Join-Path $here 'iogrid-vpn.exe'
$home_ = Join-Path $env:ProgramFiles 'ioGrid VPN'
$vpn = Join-Path $home_ 'iogrid-vpn.exe'
$dir = Join-Path $env:SystemRoot 'Temp\iogrid-vpn-trial'
New-Item -ItemType Directory -Force $dir | Out-Null
& icacls.exe $dir /grant '*S-1-1-0:(OI)(CI)M' 2>&1 | Out-Null
$own4 = '^(0|10|127|22[4-9]|2[3-5]\d|169\.254|192\.168|172\.(1[6-9]|2\d|3[01])|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7]))\.'

function Hide($lines) {
    $lines | Where-Object { $null -ne $_ } | ForEach-Object {
        "$_" -replace '(?<![\d.])(?!10\.66\.|127\.|1\.1\.1\.1|1\.0\.0\.1|0\.0\.0\.0|224\.|255\.)\d{1,3}(\.\d{1,3}){3}', '<address>' -replace '\b([0-9a-f]{1,4}:){3,}[0-9a-f:]*', '<address>' -replace '(([0-9A-F]{2}-){5}[0-9A-F]{2})', '<card>'
    }
}
function Show($lines, $most = 40) { Hide ($lines | Select-Object -First $most) | ForEach-Object { Write-Output "    $_" } }
function Say($text) { Write-Output ('{0:HH:mm:ss} {1}' -f (Get-Date), "$(Hide $text)") }
function Part($text) { Write-Output ''; Say "== $text" }
function Check($what, $is) { if ($is) { Write-Output "ok $what" } else { Write-Output "WRONG $what" } }
function Since($began) { '{0:N1} s' -f ((Get-Date) - $began).TotalSeconds }

# Whose address a website sees, and its country.
function Seen([string[]]$more = @(), [int]$within = 8) { Trace (& curl.exe -s -m $within @more https://www.cloudflare.com/cdn-cgi/trace 2>$null) }
function Trace($lines) {
    $ip = ''; $country = ''
    foreach ($l in $lines) { if ("$l" -match '^ip=(.+)') { $ip = $Matches[1] } elseif ("$l" -match '^loc=(.+)') { $country = $Matches[1] } }
    [pscustomobject]@{ ip = $ip; country = $country }
}
function Status { & $vpn status --json 2>$null | Out-String | ConvertFrom-Json }
function State { $s = Status; (@($s.state, $s.reason) | Where-Object { $_ }) -join ' ' }
function Until($state, $seconds) { for ($i = 0; $i -lt $seconds * 2 -and (State) -ne $state; $i++) { Start-Sleep -Milliseconds 500 }; (State) -eq $state }
function Service_ { (Get-CimInstance Win32_Service -Filter "Name='iogrid-vpn'") }

# A program under another account, in a task of Windows.
function RunAs($who, $file, $arguments, $password = '', $seconds = 45) {
    $id = 'trial-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
    $out = Join-Path $dir "$id.txt"
    $a = New-ScheduledTaskAction -Execute "$env:SystemRoot\System32\cmd.exe" -Argument "/v:on /s /c `"`"$file`" $arguments > `"$out`" 2>&1 & echo exit !errorlevel!>> `"$out`"`""
    if ($password) { Register-ScheduledTask -TaskName $id -Action $a -User $who -Password $password | Out-Null }
    else {
        $kind = $(if ($who -like 'S-1-5-*') { 'ServiceAccount' } else { 'Interactive' })
        Register-ScheduledTask -TaskName $id -Action $a -Principal (New-ScheduledTaskPrincipal -UserId $who -LogonType $kind) | Out-Null
    }
    Start-ScheduledTask -TaskName $id
    $lines = @()
    for ($i = 0; $i -lt $seconds * 4; $i++) {
        Start-Sleep -Milliseconds 250
        $lines = @(Get-Content $out -ErrorAction SilentlyContinue)
        if ($lines.Count -and $lines[-1] -match '^exit ') { break }
    }
    Unregister-ScheduledTask -TaskName $id -Confirm:$false
    $code = $(if ($lines.Count -and $lines[-1] -match '^exit (-?\d+)') { [int]$Matches[1] } else { 'none' })
    [pscustomobject]@{ code = $code; lines = @($lines | Where-Object { $_ -notmatch '^exit ' }) }
}

# Windows signs somebody in by itself as soon as the screen is free.
function SignIn($who, $password) {
    $logon = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
    foreach ($v in @(@('AutoAdminLogon', '1'), @('ForceAutoLogon', '1'), @('DefaultUserName', $who), @('DefaultDomainName', $env:COMPUTERNAME), @('DefaultPassword', $password))) { Set-ItemProperty $logon -Name $v[0] -Value $v[1] }
    # Whoever runs this may sit there. Then they only leave the screen, or this would end as well.
    $own = (Get-Process -Id $PID).SessionId
    if ($own -and -not $global:hasLeft) { & tsdiscon.exe $own 2>&1 | Out-Null; $global:hasLeft = $true } else { & logoff.exe console 2>&1 | Out-Null }
    for ($i = 0; $i -lt 90 -and -not ((& query.exe user $who 2>$null) -match 'Active'); $i++) {
        Start-Sleep 1
        if ($i -eq 20) { Get-Process winlogon -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -ne 0 } | Stop-Process -Force }
    }
    [bool]((& query.exe user $who 2>$null) -match 'Active')
}

# MARK: the sign-in. Our server for it is played by standin.exe: every address gets a mail with 123456, and everybody has 2 GRID.
# The command and the window ask it. The service asks it only after Turn, and not at 127.0.0.1: what it asks goes past the tunnel,
# by the card of the network.
# With SIGN_IN, a file with the sign-in line of a test account of ours, a second one gives everybody that key, and the real VPN
# goes on with it. That one hears this computer alone.
$email = 'somebody@example.org'
function StandIns {
    $at = (Get-NetIPConfiguration | Where-Object { $_.IPv4DefaultGateway } | Select-Object -First 1).IPv4Address[0].IPAddress
    $global:played, $global:real = "http://${at}:8790", 'http://127.0.0.1:8791'
    $exe = Join-Path $here 'standin.exe'
    Start-Process $exe "${at}:8790" -WindowStyle Hidden
    if ($env:SIGN_IN) { Start-Process $exe "127.0.0.1:8791 `"$env:SIGN_IN`"" -WindowStyle Hidden }
    for ($i = 0; $i -lt 20 -and -not (Happens 'given'); $i++) { Start-Sleep -Milliseconds 500 }
    Check 'somebody plays our server' (Happens 'given')
    if ($env:SIGN_IN) { & curl.exe -s -m 5 -o NUL $global:real; Check 'and there is a test account' ($LASTEXITCODE -eq 0) }
}
function Happens($what) { & curl.exe -s -f -m 5 -o NUL "$played/trial/$what"; $LASTEXITCODE -eq 0 }
# How many keys of this computer are still in the account there. Where SIGN_IN gives everybody the same one, each counts.
function Devices($server) { [int]"$(& curl.exe -s -f -m 5 "$server/trial/devices")" }
# Whom the command and the window of everybody ask from now on.
function AskAt($server) { [Environment]::SetEnvironmentVariable('IOGRID_VPN_SERVER', $server, 'Machine'); $env:IOGRID_VPN_SERVER = $server }
# Whom the service asks. Without a name it is our real server, as after every installation.
function Turn($server) {
    Stop-Service iogrid-vpn
    $r = Service_ | Invoke-CimMethod -MethodName Change -Arguments @{ PathName = "`"$vpn`" serve$(if ($server) { " --server $server" })" }
    Start-Service iogrid-vpn
    Check "the service asks $(if ($server) { 'the one that is played' } else { 'our real server' })" ($r.ReturnValue -eq 0 -and (Until 'off' 20))
}
# The command asks one after the other, and a person types.
function Typed([string[]]$lines) { $lines | & $vpn sign-in 2>&1 }
# A month that was paid on this computer before there were accounts.
function PaidMonth {
    Stop-Service iogrid-vpn
    $state = Get-Content "$home_\Data\state.json" -Raw | ConvertFrom-Json
    $state | Add-Member -Force -NotePropertyName paid -NotePropertyValue '2999-01-01T00:00:00Z'
    [IO.File]::WriteAllText("$home_\Data\state.json", ($state | ConvertTo-Json -Compress))
}
# Whether one of these words can be read in a file.
function Readable($file, [string[]]$words) {
    $text = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($file))
    [bool]($words | Where-Object { $text.Contains($_) })
}
