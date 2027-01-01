# Another program has our file open while the package is removed or updated: does it live on, and what is left?
param([int]$Round)
$ErrorActionPreference = 'Stop'
$msi = (Resolve-Path dist/iogrid-windows-x64.msi).Path
$next = (Resolve-Path next/iogrid-windows-x64.msi).Path
$program = Join-Path $env:ProgramFiles 'iogrid\iogridd.exe'
function Say([string]$about, [string]$words) {
    $words = $words -replace '[^ -~]|["\\]', ' '
    Write-Host "$([DateTime]::UtcNow.ToString('HH:mm:ss')) $about $words"
    gh api "repos/$env:GITHUB_REPOSITORY/statuses/$env:GITHUB_SHA" -f state=pending -f "context=hang/$env:LEG/holder/$about" -f "description=$($words.Substring(0, [Math]::Min(138, $words.Length)))" --silent
}
function Invoke-Msi([string]$what, [string]$package, [string]$name) {
    $words = $what, "`"$package`"", '/qn', '/l*v', "logs\$name.log"
    if ($Round % 2 -eq 0) { $words += '/norestart' }
    $run = Start-Process msiexec.exe -PassThru -ArgumentList $words
    $null = $run.Handle
    if (-not $run.WaitForExit(120000)) { throw "$name did not end" }
    $run.ExitCode
}
New-Item -ItemType Directory -Force logs | Out-Null
foreach ($share in 'Read', 'ReadWrite, Delete') {
    foreach ($what in '/x', '/i') {
        $about = "$($what[1])-$($share[-1])-$Round"
        $code = Invoke-Msi '/i' $msi "$about-first"
        if ($code) { Say $about "the first one: $code"; exit 1 }
        $ready = Join-Path $PWD "$about.ready"
        $hold = "`$f = [IO.File]::Open('$program', 'Open', 'Read', '$share'); Set-Content '$ready' x; Start-Sleep 120"
        $holder = Start-Process powershell.exe -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile', '-Command', "`"$hold`""
        $null = $holder.Handle
        for ($i = 0; $i -lt 100 -and -not (Test-Path $ready); $i++) { Start-Sleep -Milliseconds 100 }
        if (-not (Test-Path $ready)) { throw 'the holder does not hold' }
        $code = Invoke-Msi $what $(if ($what -eq '/x') { $msi } else { $next }) $about
        $lives = -not $holder.HasExited
        $service = (Get-Service iogridd -ErrorAction SilentlyContinue).Status
        $files = @(Get-ChildItem "$env:ProgramFiles\iogrid", 'C:\Config.Msi' -Force -ErrorAction SilentlyContinue | ForEach-Object { "$($_.Name):$($_.Length)" }) -join ' '
        $later = @((Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager').PendingFileRenameOperations | Where-Object { $_ -match 'iogrid|Config.Msi' }).Count
        $known = @(Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*' | Where-Object { $_.DisplayName -eq 'iogrid' } | ForEach-Object DisplayVersion) -join ','
        Say $about "code $code, holder $(if ($lives) { 'lives' } else { "GONE $($holder.ExitCode)" }), service $service, listed $known, at the next start $later, files $files"
        if ($lives) { $holder.Kill(); $holder.WaitForExit() }
        foreach ($package in $next, $msi) { Write-Host "takes away: $(Invoke-Msi '/x' $package "$about-away")" }
        Remove-Item "$env:ProgramFiles\iogrid", "$env:ProgramData\iogrid" -Recurse -Force -ErrorAction SilentlyContinue
    }
}
$global:LASTEXITCODE = 0
