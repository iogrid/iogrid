# As the system, started by a task: nothing of the runner is above this process, so it lives on when the agent of GitHub
# ends. It says which process of the start is gone, and what the Restart Manager of Windows has shut down.
$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = 'Tls12'
[Net.ServicePointManager]::Expect100Continue = $false
$who = Get-Content C:\watch\who.json -Raw | ConvertFrom-Json
$head = @{ Authorization = "Bearer $($who.token)"; Accept = 'application/vnd.github+json' }
function Say([string]$context, [string]$words) {
    $words = "$([DateTime]::UtcNow.ToString('HH:mm:ss')) $words" -replace '[^ -~]|["\\]', ' '
    Add-Content C:\watch\outside.txt "$context $words"
    $body = @{ state = 'failure'; context = "hang/$($who.leg)/$context"; description = $words.Substring(0, [Math]::Min(138, $words.Length)) } | ConvertTo-Json
    Invoke-RestMethod "https://api.github.com/repos/$($who.repo)/statuses/$($who.sha)" -Method Post -Headers $head -Body $body -TimeoutSec 10 | Out-Null
}
$mine = 'provjobd|Runner|hosted|Agent'
$there = @{}
Get-Process | Where-Object { $_.Name -match $mine } | ForEach-Object { $there[$_.Id] = $_.Name }
Say 'outside/begins' "$(($there.Values | Sort-Object -Unique) -join ' ')"
$from = $sys = Get-Date; $n = 0; $gone = 0
while ($true) {
    foreach ($e in @(Get-WinEvent -FilterHashtable @{ LogName = 'Application'; ProviderName = 'Microsoft-Windows-RestartManager'; StartTime = $from } | Sort-Object TimeCreated)) {
        $from = $e.TimeCreated.AddMilliseconds(1)
        if ($e.Id -in 10000, 10001) { continue }
        Add-Content C:\watch\outside.txt "$($e.TimeCreated.ToUniversalTime().ToString('HH:mm:ss.fff')) $($e.Id) $($e.Message)"
        if ($e.Message -notmatch 'iogrid') { $n++; if ($n -le 6) { Say "outside/restart-manager-$n" "$($e.TimeCreated.ToUniversalTime().ToString('HH:mm:ss.fff')) $($e.Id) $($e.Message)" } }
    }
    foreach ($e in @(Get-WinEvent -FilterHashtable @{ LogName = 'System'; Id = 1074, 6005, 6006, 41; StartTime = $sys })) {
        $sys = Get-Date
        Say "outside/restart-$($e.Id)" "$($e.TimeCreated.ToUniversalTime().ToString('HH:mm:ss.fff')) $($e.Message)"
    }
    $alive = @{}
    Get-Process | ForEach-Object { $alive[$_.Id] = $true }
    $left = @($there.Keys | Where-Object { -not $alive[$_] })
    if ($left) {
        $gone++
        $names = ($left | ForEach-Object { "$($there[$_]):$_" }) -join ' '
        $left | ForEach-Object { $there.Remove($_) }
        if ($gone -le 4) { Say "outside/gone-$gone" "gone: $names" }
        $since = Get-Date
    }
    if ($since -and ((Get-Date) - $since).TotalSeconds -ge 10 * (1 + $told)) { $told++; if ($told -le 6) { Say 'outside/alive' "this machine still runs, $(10 * $told) s after that" } }
    Start-Sleep -Milliseconds 200
}
