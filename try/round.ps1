# One round: what the job .msi of installer-ci.yml does after the build, with an end for each msiexec.
param([int]$Round)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\watch.ps1"
New-Item -ItemType Directory -Force logs | Out-Null
$script:n = 0
function Invoke-Msi([string]$what, [string]$msi, [string]$why) {
    $script:n++
    $name = "round $Round no $script:n $what $why"
    Set-Phase $name
    Set-Content logs\now.log ''
    $words = $what, "`"$msi`"", '/qn', "/l*v$(if ($env:LEG -match '[135]$') { '!' })", 'logs\now.log'
    if ($env:NORESTART -eq 'true') { $words += '/norestart' }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $run = Start-Process msiexec.exe -PassThru -ArgumentList $words
    $null = $run.Handle
    $ended = $run.WaitForExit(90000)
    Copy-Item logs\now.log "logs\$Round-$script:n.log" -ErrorAction SilentlyContinue
    Write-Host "$([DateTime]::UtcNow.ToString('HH:mm:ss')) ${name}: $(if ($ended) { "ended with $($run.ExitCode)" } else { 'DID NOT END' }) after $([int]$clock.Elapsed.TotalSeconds) s"
    if (-not $ended) {
        $cdb = "${env:ProgramFiles(x86)}\Windows Kits\10\Debuggers\x64\cdb.exe"
        Write-Host "cdb: $(Test-Path $cdb)"
        Start-Sleep 30    # the other thread says what there is
        if (Test-Path $cdb) {
            $env:_NT_SYMBOL_PATH = 'srv*C:\symbols*https://msdl.microsoft.com/download/symbols'
            foreach ($p in Get-Process iogrid*) { & $cdb -p $p.Id -pv -lines -c '~*kn 40; !locks; q' 2>&1 | Out-String -Width 300 | Write-Host }
        }
        throw "$name did not end"
    }
    if ($run.ExitCode -ne 0) { Get-Content logs\now.log -Tail 60; throw "${name}: $($run.ExitCode)" }
}

$msi = (Resolve-Path dist/iogrid-windows-x64.msi).Path
$next = (Resolve-Path next/iogrid-windows-x64.msi).Path
$state = Join-Path $env:ProgramData 'iogrid'
$victim = Join-Path $env:ProgramFiles 'iogrid-victim'
foreach ($way in 'link', 'somebody', 'ours') {
    New-Item -ItemType Directory $victim | Out-Null
    Set-Content "$victim\file.txt" 'of the system'
    if ($way -eq 'link') {
        New-Item -ItemType Junction -Path $state -Target $victim | Out-Null
    } else {
        New-Item -ItemType Directory $state | Out-Null
        if ($way -eq 'ours') {
            icacls $state /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-19:(OI)(CI)M' /Q | Out-Null
            icacls $state /setowner '*S-1-5-32-544' /Q | Out-Null
        } else {
            icacls $state /setowner '*S-1-5-32-545' /Q | Out-Null
        }
        New-Item -ItemType HardLink -Path "$state\notes.txt" -Target "$victim\file.txt" | Out-Null
        New-Item -ItemType Junction -Path "$state\more" -Target $victim | Out-Null
    }
    Invoke-Msi '/i' $msi $way
    Invoke-Msi '/x' $msi $way
    Set-Phase "round $Round cleans"
    foreach ($path in @(Get-Item "$env:ProgramData\iogrid*" | ForEach-Object FullName)) {
        if ((Get-Item $path).LinkType) { [IO.Directory]::Delete($path); continue }
        if (Test-Path "$path\more") { [IO.Directory]::Delete("$path\more") }
        Remove-Item $path -Recurse -Force
    }
    Remove-Item $victim -Recurse -Force
}

Invoke-Msi '/i' $msi 'plain'
$program = Join-Path $env:ProgramFiles 'iogrid\iogridd.exe'
Set-Phase "round $Round asks for the status"
for ($i = 0; $i -lt 30; $i++) { & $program status | Out-Null; if ($LASTEXITCODE -eq 4) { break }; Start-Sleep 1 }
if ($LASTEXITCODE -ne 4) { throw 'it does not run' }
$updater = Join-Path $env:ProgramFiles 'iogrid\iogrid-update.exe'
Copy-Item $program $updater
Set-Phase "round $Round starts the job for new versions"
New-Service iogrid-update -BinaryPathName "`"$updater`" update-host" -StartupType Automatic | Out-Null
Start-Service iogrid-update
if ($env:WAIT) { Start-Sleep ([int]$env:WAIT) }
Invoke-Msi '/i' $next 'newer'
Invoke-Msi '/x' $next 'newer'
Set-Phase "round $Round cleans"
foreach ($path in @(Get-Item "$env:ProgramData\iogrid*", "$env:ProgramFiles\iogrid*" | ForEach-Object FullName)) { Write-Host "left: $path"; Remove-Item $path -Recurse -Force }
Set-Phase "round $Round is done"
$global:LASTEXITCODE = 0
