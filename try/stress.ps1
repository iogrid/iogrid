# The door and whoever asks, in several programs at once on two processors. Each has 60 seconds for its 15.
param([string]$Exe, [int]$Minutes = 6, [int]$Side = 4)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force logs | Out-Null
$exe = (Resolve-Path $Exe).Path
function Say([string]$words) {
    $words = ($words -replace '[^ -~]|["\\]', ' ')
    Write-Host $words
    gh api "repos/$env:GITHUB_REPOSITORY/statuses/$env:GITHUB_SHA" -f state=pending -f "context=answer/$env:LEG" -f "description=$($words.Substring(0, [Math]::Min(138, $words.Length)))" --silent
}
[Diagnostics.Process]::GetCurrentProcess().ProcessorAffinity = 3
$until = (Get-Date).AddMinutes($Minutes)
$ends = @{}; $hangs = 0; $doors = 0; $none = 0; $empty = 0; $runs = 0
$cdb = "${env:ProgramFiles(x86)}\Windows Kits\10\Debuggers\x64\cdb.exe"
$env:_NT_SYMBOL_PATH = 'srv*C:\symbols*https://msdl.microsoft.com/download/symbols'
while ((Get-Date) -lt $until) {
    $now = @(for ($n = 0; $n -lt $Side; $n++) {
        $one = Start-Process $exe -PassThru -NoNewWindow -RedirectStandardOutput "logs\out$n.log" -RedirectStandardError "logs\err$n.log" -ArgumentList 'again_and_again::door', '--ignored', '--nocapture'
        $null = $one.Handle
        $one
    })
    $end = (Get-Date).AddSeconds(60)
    for ($n = 0; $n -lt $Side; $n++) {
        $left = [Math]::Max(1, ($end - (Get-Date)).TotalMilliseconds)
        $runs++
        if (-not $now[$n].WaitForExit([int]$left)) {
            $hangs++
            Write-Host "==== run $runs DID NOT END"
            Get-Content "logs\out$n.log", "logs\err$n.log"
            if ($hangs -le 2) { & $cdb -p $now[$n].Id -pv -lines -y (Split-Path $exe) -c '~*kn 60; !locks; q' 2>&1 | Out-String -Width 300 | Write-Host }
            $now[$n].Kill()
            continue
        }
        $code = '{0:X}' -f $now[$n].ExitCode
        $ends[$code] = 1 + $ends[$code]
        if ($now[$n].ExitCode -and $ends[$code] -le 2) { Write-Host "---- run ${runs}: $code"; Get-Content "logs\err$n.log" -Tail 12 }
        $line = Get-Content "logs\out$n.log" | Select-String 'doors (\d+) heard (\d+) none (\d+) empty (\d+)'
        if ($line) { $g = $line.Matches[0].Groups; $doors += [int]$g[1].Value; $none += [int]$g[3].Value; $empty += [int]$g[4].Value }
    }
    $words = ($ends.GetEnumerator() | Sort-Object Name | ForEach-Object { "$($_.Name)=$($_.Value)" }) -join ' '
    Write-Host "runs $runs, ends $words, hangs $hangs, doors $doors, none $none, empty $empty"
}
Say "runs $runs, ends $words, hangs $hangs, doors $doors, none $none, empty $empty"
$global:LASTEXITCODE = 0
