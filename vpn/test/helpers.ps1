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
    & logoff.exe console 2>&1 | Out-Null
    for ($i = 0; $i -lt 90 -and -not ((& query.exe user $who 2>$null) -match 'Active'); $i++) {
        Start-Sleep 1
        if ($i -eq 20) { Get-Process winlogon -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -ne 0 } | Stop-Process -Force }
    }
    [bool]((& query.exe user $who 2>$null) -match 'Active')
}
