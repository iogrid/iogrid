# After a restart, as the system: the same rounds as before, in C:\work.
$who = Get-Content C:\watch\who.json -Raw | ConvertFrom-Json
$env:GITHUB_TOKEN = $who.token; $env:GITHUB_REPOSITORY = $who.repo; $env:GITHUB_SHA = $who.sha
$env:KIND = 'ours'; $env:LEG = "$($who.leg)/after"
Set-Location C:\work
try {
    for ($n = 1; $n -le 14; $n++) {
        ./try/round.ps1 $n *>> C:\work\rounds.txt
        $env:SAYS = 'true'
        [Watch.It]::Phase("round $n of 14 is well")
    }
} catch { $env:SAYS = 'true'; [Watch.It]::Phase("round ${n}: $("$_" -replace '[^ -~]|["\\]', ' ')") }
Start-Sleep 5
