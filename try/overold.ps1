# A published package is on the computer, and another program has our file open. Does it live on, and whose package decides?
$ErrorActionPreference = 'Stop'
$new = (Resolve-Path packages/dist/iogrid-windows-x64.msi -ErrorAction SilentlyContinue).Path
if (-not $new) { $new = (Get-ChildItem packages -Recurse -Filter iogrid-windows-x64.msi | Where-Object FullName -notmatch 'next|bare|otherone' | Select-Object -First 1).FullName }
$old = (Resolve-Path old/iogrid-windows-x64.msi).Path
$older = (Resolve-Path older/iogrid-windows-x64.msi).Path
$program = Join-Path $env:ProgramFiles 'iogrid\iogridd.exe'
$log = Join-Path $PWD 'msi.log'
Write-Host "new: $new"
function Say([string]$about, [string]$words) {
    $words = $words -replace '[^ -~]|["\\]', ' '
    Write-Host "$([DateTime]::UtcNow.ToString('HH:mm:ss')) RESULT $about $words"
    gh api "repos/$env:GITHUB_REPOSITORY/statuses/$env:GITHUB_SHA" -f state=pending -f "context=hang/$env:LEG/$about" -f "description=$($words.Substring(0, [Math]::Min(138, $words.Length)))" --silent
}
function Invoke-Msi([string[]]$words) {
    $run = Start-Process msiexec.exe -PassThru -ArgumentList ($words + '/qn', '/l*v', "`"$log`"")
    $null = $run.Handle
    if (-not $run.WaitForExit(120000)) { throw "msiexec $words did not end" }
    $run.ExitCode
}
function Test-It([string]$about, [string]$first, [string[]]$then, [string]$after) {
    $code = Invoke-Msi '/i', "`"$first`""
    if ($code) { Say $about "the first one: $code"; return }
    $ready = Join-Path $PWD "$about.ready"
    $hold = "`$f = [IO.File]::Open('$program', 'Open', 'Read', 'Read, Delete'); Set-Content '$ready' x; Start-Sleep 120"
    $holder = Start-Process powershell.exe -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile', '-Command', "`"$hold`""
    $null = $holder.Handle
    for ($i = 0; $i -lt 200 -and -not (Test-Path $ready); $i++) { Start-Sleep -Milliseconds 100 }
    if (-not (Test-Path $ready) -or $holder.HasExited) { Say $about 'the holder does not hold'; return }
    $from = Get-Date
    $code = Invoke-Msi $then
    $lives = -not $holder.HasExited
    $manager = @(Get-Content $log | Where-Object { $_ -match 'RESTART MANAGER' } | ForEach-Object { $_ -replace '^.*RESTART MANAGER: ', '' } | Select-Object -Unique) -join ' / '
    $known = @(Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*' | Where-Object { $_.PSObject.Properties['DisplayName'] -and $_.DisplayName -eq 'iogrid' } | ForEach-Object DisplayVersion) -join ','
    Say $about "$(if ($lives) { 'LIVES' } else { "ENDED $($holder.ExitCode)" }), msiexec $code, listed [$known], service $((Get-Service iogridd -ErrorAction SilentlyContinue).Status), $manager"
    Get-WinEvent -FilterHashtable @{ LogName = 'Application'; ProviderName = 'Microsoft-Windows-RestartManager'; StartTime = $from } -ErrorAction SilentlyContinue |
        Sort-Object TimeCreated | ForEach-Object { Write-Host "    event $($_.Id) $($_.Message -replace '\s+', ' ')" }
    Write-Host "    in the log: $manager"
    if ($lives) { $holder.Kill(); $holder.WaitForExit() }
    foreach ($package in $after, $first) { $null = Invoke-Msi '/x', "`"$package`"", 'MSIRESTARTMANAGERCONTROL=Disable' }
    Remove-Item "$env:ProgramFiles\iogrid", "$env:ProgramData\iogrid" -Recurse -Force -ErrorAction SilentlyContinue
}
Test-It 'b-new-over-0.1.19' $old ('/i', "`"$new`"") $new
Test-It 'c-0.1.19-away-with-the-switch' $old ('/x', "`"$old`"", 'MSIRESTARTMANAGERCONTROL=Disable') $old
Test-It 'e-new-away' $new ('/x', "`"$new`"") $new
Test-It 'd-0.1.19-over-0.1.16' $older ('/i', "`"$old`"") $old
Test-It 'a-0.1.19-away' $old ('/x', "`"$old`"") $old
$global:LASTEXITCODE = 0
