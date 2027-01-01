# Dot-sourced. Starts a thread in this process that says every 20 seconds, as a commit status, what the
# step does now. It starts no program and opens no pipe, so it still speaks when those hang.
# $Now.Phase and $Now.Since are set by the step.
$global:Now = [hashtable]::Synchronized(@{ Phase = 'begins'; Since = [DateTime]::UtcNow; Limit = 45; Told = '' })
function Set-Phase([string]$what) {
    $Now.Phase = $what
    $Now.Since = [DateTime]::UtcNow
}
# What can be seen of our processes, one piece after the other, so that a piece that hangs hides none before it.
$global:Pieces = [ordered]@{
    threads  = {
        foreach ($p in [Diagnostics.Process]::GetProcesses() | Where-Object ProcessName -match '^(iogrid|msiexec|services$|answer|cargo)') {
            "$($p.ProcessName) $($p.Id) started $($p.StartTime.ToUniversalTime().ToString('HH:mm:ss')) cpu $($p.TotalProcessorTime.TotalSeconds)"
            if ($p.ProcessName -notmatch '^iogrid') { continue }
            foreach ($t in $p.Threads) { "   thread $($t.Id) $($t.ThreadState) $(if ("$($t.ThreadState)" -eq 'Wait') { $t.WaitReason }) cpu $($t.TotalProcessorTime.TotalMilliseconds) ms" }
        }
    }
    services = { Get-Service iogridd, iogrid-update, msiserver -ErrorAction SilentlyContinue | ForEach-Object { "$($_.Name) $($_.Status)" } }
    files    = {
        foreach ($file in @(Get-ChildItem "$env:ProgramData\iogrid\*.log*", "$env:ProgramFiles\iogrid\update\*.log", "$env:GITHUB_WORKSPACE\logs\now.log" -ErrorAction SilentlyContinue)) {
            "--- $($file.FullName) $($file.Length) bytes, last written $($file.LastWriteTimeUtc.ToString('HH:mm:ss'))"
            Get-Content $file.FullName -Tail 30
        }
    }
    all      = {
        Get-CimInstance Win32_Process -OperationTimeoutSec 20 | Sort-Object CreationDate |
            ForEach-Object { "$($_.ProcessId) of $($_.ParentProcessId) $($_.CreationDate.ToUniversalTime().ToString('HH:mm:ss')) $($_.Name) $($_.CommandLine)" }
    }
    events   = {
        Get-WinEvent -FilterHashtable @{ LogName = 'System', 'Application'; StartTime = (Get-Date).AddMinutes(-6) } -MaxEvents 60 -ErrorAction SilentlyContinue |
            ForEach-Object { "$($_.TimeCreated.ToUniversalTime().ToString('HH:mm:ss')) $($_.ProviderName) $($_.Id) $(("$($_.Message)" -split "`n")[0])" }
    }
}
$global:Speaker = Start-ThreadJob -StreamingHost $Host -ArgumentList $Now, $Pieces, $env:LEG, $env:GITHUB_TOKEN, $env:GITHUB_REPOSITORY, $env:GITHUB_SHA {
    param($now, $pieces, $leg, $token, $repo, $sha)
    $api = "https://api.github.com/repos/$repo"
    $head = @{ Authorization = "Bearer $token"; Accept = 'application/vnd.github+json' }
    function Say([string]$state, [string]$words) {
        $body = @{ state = $state; context = "hang/$leg"; description = $words.Substring(0, [Math]::Min(138, $words.Length)) } | ConvertTo-Json
        try { Invoke-RestMethod "$api/statuses/$sha" -Method Post -Headers $head -Body $body -TimeoutSec 15 | Out-Null } catch { Write-Host "said nothing: $_" }
    }
    function Keep([string]$text) {
        $body = @{ content = $text; encoding = 'utf-8' } | ConvertTo-Json
        try { (Invoke-RestMethod "$api/git/blobs" -Method Post -Headers $head -Body $body -TimeoutSec 30).sha } catch { "not kept: $_" }
    }
    $last = ''
    while ($true) {
        $for = [int]([DateTime]::UtcNow - $now.Since).TotalSeconds
        $at = [DateTime]::UtcNow.ToString('HH:mm:ss')
        $phase = $now.Phase
        $last = "$at $phase since $for s"
        Say 'pending' $last
        if ($for -gt $now.Limit -and $now.Told -ne $phase) {
            $now.Told = $phase
            foreach ($name in $pieces.Keys) {
                Say 'pending' "$at $phase since $for s: looks at $name"
                $text = try { (& ([scriptblock]::Create($pieces[$name].ToString())) 2>&1 | Out-String -Width 400) } catch { "$_" }
                Write-Host "===== $phase since $for s: $name`n$text"
                Say 'failure' "$at $phase since $for s: $name $(Keep $text)"
            }
        }
        Start-Sleep 20
    }
}
