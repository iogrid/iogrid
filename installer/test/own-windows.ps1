# The Windows jobs of installer-ci.yml on a new Windows Server 2025 of our own that is thrown away
# afterwards. Such a machine is small and compiles nothing: this folder came with the programs and the
# test programs, made on Linux, and with steps\*.ps1, which windows_steps.py takes from the workflow.
#
# It says one line for each step, with tabs between the words: RESULT, name, exit code, seconds. Then
# the last 60 lines of a red one. As at GitHub, a red step ends its job: the rest of it says 97, not
# run. The Rust tests (steps\1-*) do not need each other. At the end it turns the machine off.
#
#   powershell.exe -ExecutionPolicy Bypass -File installer\test\own-windows.ps1 [-Keep]
#
# Run it as administrator, with an account that has a home folder. Windows PowerShell 5.1 has to read
# it, so it is plain ASCII.
param([switch]$Keep)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$tools = 'C:\tools'
$logs = Join-Path $root 'logs'
$pwsh = Join-Path $tools 'pwsh\pwsh.exe'
$minutes = 75    # the longest step takes about half an hour at GitHub
$results = @()

function Say-Result([string]$name, [int]$code, [Diagnostics.Stopwatch]$clock) {
    $script:results += "RESULT`t$name`t$code`t$([int]$clock.Elapsed.TotalSeconds)s"
    $script:results[-1]
}
function Get-Tool([string]$url, [string]$sha256) {
    $file = Join-Path $tools (Split-Path $url -Leaf)
    # Whether a certificate was withdrawn is not always to be found out; the checksum decides here.
    & curl.exe -fsSL --retry 5 --retry-all-errors --ssl-revoke-best-effort -o $file $url
    if ($LASTEXITCODE) { throw "$url did not come: $LASTEXITCODE" }
    $hash = (Get-FileHash $file).Hash
    if ($hash -ne $sha256) { throw "$url is $hash" }
    $file
}
function Expand-Tool([string]$name, [string]$file) {
    $to = Join-Path $tools $name
    New-Item -ItemType Directory $to | Out-Null
    & tar.exe -xf $file -C $to
    if ($LASTEXITCODE) { throw "$file cannot be unpacked: $LASTEXITCODE" }
    Remove-Item $file
}
# What GitHub's machines have already and the steps use.
function Install-Tools {
    New-Item -ItemType Directory $tools | Out-Null
    Expand-Tool 'pwsh' (Get-Tool 'https://github.com/PowerShell/PowerShell/releases/download/v7.6.11/PowerShell-7.6.11-win-x64.zip' '6be9b24d7675e053209e4c7a388f01524d95c8eb083523b45ee40523d91a463a')
    Expand-Tool 'python' (Get-Tool 'https://api.nuget.org/v3-flatcontainer/python/3.14.11/python.3.14.11.nupkg' '8a4fa1ea5416120d30b6488ac4757cd0ccca3f132e3b7da22d696ccad30090ae')
    Expand-Tool 'dotnet' (Get-Tool 'https://builds.dotnet.microsoft.com/dotnet/Sdk/8.0.428/dotnet-sdk-8.0.428-win-x64.zip' '3528049a139fa0e336e340c82c1266532f497a4ba439747eca647078691c49c5')
    $git = Get-Tool 'https://github.com/git-for-windows/git/releases/download/v2.56.1.windows.2/Git-2.56.1.2-64-bit.exe' '4666c08263a3d9e2b2631cc27a4b4b4fac67ce9815470b8fe10219dc09bd8b1f'
    $run = Start-Process $git -Wait -PassThru -ArgumentList '/VERYSILENT', '/NORESTART', '/NOCANCEL', '/SP-', '/SUPPRESSMSGBOXES'
    if ($run.ExitCode) { throw "the installer of Git: $($run.ExitCode)" }
    Remove-Item $git
    # Nothing else is to use the little machine meanwhile, or to restart it.
    Set-Service wuauserv -StartupType Disabled
    Stop-Service wuauserv -Force -ErrorAction SilentlyContinue
}
# Runs a step in PowerShell 7, as GitHub does, and gives its exit code.
function Invoke-Step([string]$file, [string]$log) {
    $run = Start-Process cmd.exe -PassThru -WindowStyle Hidden -WorkingDirectory $root `
        -ArgumentList '/d', '/s', '/c', "`"`"$pwsh`" -NoProfile -NonInteractive -File `"$file`" >`"$log`" 2>&1`""
    $null = $run.Handle    # without this 5.1 forgets the exit code
    if ($run.WaitForExit($minutes * 60000)) { return $run.ExitCode }
    & taskkill.exe /t /f /pid $run.Id | Out-Null
    Add-Content $log "It was ended after $minutes minutes."
    124
}
# The next job begins as on a new machine. A red step may have left anything.
function Clear-Machine {
    Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*' | Where-Object { $_.PSObject.Properties['DisplayName'] -and $_.DisplayName -eq 'iogrid' } |
        ForEach-Object { Start-Process msiexec.exe -Wait -ArgumentList '/x', $_.PSChildName, '/qn' }
    foreach ($name in 'iogrid-update', 'iogridd') {
        if (-not (Get-Service $name -ErrorAction SilentlyContinue)) { continue }
        & sc.exe config $name start= disabled | Out-Null
        Get-Process $name -ErrorAction SilentlyContinue | Stop-Process -Force
        & sc.exe delete $name | Out-Null
    }
    Get-Process iogrid*, providers-svc, edge, python -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep 2
    # rmdir does not go through links.
    foreach ($path in @(Get-Item "$env:ProgramFiles\iogrid*", "$env:ProgramData\iogrid*" -Force | ForEach-Object FullName)) {
        if (Test-Path $path -PathType Container) { & cmd.exe /d /c rmdir /s /q $path } else { Remove-Item $path -Force }
    }
}

try {
    New-Item -ItemType Directory $logs | Out-Null
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $ready = 1
    try { Install-Tools; $ready = 0 } catch { "$_" }
    Say-Result 'the tools of the Windows machine' $ready $clock
    $env:PATH = "$tools\python\tools;$tools\dotnet;$tools\pwsh;$env:PATH"
    $env:DOTNET_ROOT = "$tools\dotnet"
    $env:DOTNET_CLI_TELEMETRY_OPTOUT = $env:DOTNET_NOLOGO = $env:NO_COLOR = $env:CI = '1'

    $job = ''
    $red = $false
    foreach ($file in Get-ChildItem (Join-Path $root 'steps\*.ps1') | Sort-Object Name) {
        $name = (Get-Content $file.FullName -TotalCount 1).Substring(2)
        if ($file.Name[0] -ne $job) {
            $job = $file.Name[0]
            $red = $false
            if (-not $ready) { Clear-Machine }
        }
        $clock = [Diagnostics.Stopwatch]::StartNew()
        if ($ready -or ($red -and $job -ne '1')) { Say-Result $name 97 $clock; continue }
        "$(Get-Date -Format HH:mm:ss) $name"
        $log = Join-Path $logs "$($file.BaseName).txt"
        $code = Invoke-Step $file.FullName $log
        Say-Result $name $code $clock
        if ($code) {
            $red = $true
            Get-Content $log -Tail 60 -ErrorAction SilentlyContinue | ForEach-Object { $_.Substring(0, [Math]::Min(300, $_.Length)) }
        }
    }
    # Once more together: the console keeps only what was said last.
    'All of them:'
    $results
    'ENDED'
} finally {
    if (-not $Keep) {
        # What has ordered this run may have set a hard end, and has ten minutes to read the rest.
        cmd.exe /d /c 'shutdown /a 2>nul'
        shutdown.exe /s /f /t 600
    }
}
