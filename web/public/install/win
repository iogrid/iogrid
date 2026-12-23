# Installs or updates the iogrid provider program (iogridd) on Windows 10 and 11.
#
#   first time   the command with your code, from https://iogrid.org/onboard:
#                  $env:IOGRID_PAIR_CODE='<code>'; iwr -useb https://iogrid.org/install/win | iex
#   update       iwr -useb https://iogrid.org/install/win | iex
#
# It downloads the program, checks it, pairs this machine and starts the Windows
# service "iogridd". The state folder %ProgramData%\iogrid is used as it is. If
# the new program does not come up, the old one is put back.
#
# Options, given like IOGRID_PAIR_CODE:
#   IOGRID_VERSION          this version instead of the newest one
#   IOGRID_RELEASE_URL      other download server
#   IOGRID_COORDINATOR_URL  other iogrid server to pair with
#
# Plain ASCII and no "exit": the text runs inside the window of the person.
# installer/README.md says how it is tested.

function Install-Iogrid {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'    # Windows PowerShell downloads very slowly with it
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $onboard = 'https://iogrid.org/onboard'
    $service = 'iogridd'
    $account = 'NT AUTHORITY\LocalService'
    $folder = Join-Path $env:ProgramFiles 'iogrid'
    $program = Join-Path $folder 'iogridd.exe'
    $new = Join-Path $folder 'iogridd.new.exe'
    $old = Join-Path $folder 'iogridd.old.exe'
    $state = Join-Path $env:ProgramData 'iogrid'
    # The program used the profile of the person before it ran as a service.
    $profileState = if ($env:IOGRID_PROFILE_STATE) { $env:IOGRID_PROFILE_STATE } else { Join-Path $env:USERPROFILE '.iogrid' }
    $releases = if ($env:IOGRID_RELEASE_URL) { $env:IOGRID_RELEASE_URL } else { 'https://releases.iogrid.org' }
    $version = if ($env:IOGRID_VERSION) { $env:IOGRID_VERSION } else { 'latest' }
    $code = $env:IOGRID_PAIR_CODE

    function Say([string]$text) { Write-Host "[iogrid] $text" }
    function Test-Identity([string]$path) {
        (Test-Path (Join-Path $path 'key.pem')) -and (Test-Path (Join-Path $path 'cert.pem'))
    }
    function Get-ServiceEntry { Get-CimInstance Win32_Service -Filter "Name='$service'" }
    function Set-ServiceEntry([string]$path, [string]$startName) {
        $result = Get-ServiceEntry | Invoke-CimMethod -MethodName Change -Arguments @{
            PathName = $path; StartMode = 'Automatic'; StartName = $startName; StartPassword = ''
        }
        if ($result.ReturnValue -ne 0) { throw "Windows refused the service settings (code $($result.ReturnValue))." }
    }
    function Stop-Iogridd {
        if (Get-Service $service -ErrorAction SilentlyContinue) { Stop-Service $service -Force }
        Get-Process iogridd -ErrorAction SilentlyContinue | ForEach-Object {
            Stop-Process -Id $_.Id -Force
            $_.WaitForExit(10000) | Out-Null
        }
    }

    # --- before anything changes

    if ($code -and $code -notmatch '^[A-Za-z0-9._-]+$') { throw "IOGRID_PAIR_CODE is not a code. Copy the whole command from $onboard" }
    if ($version -notmatch '^(latest|v?[0-9][0-9A-Za-z.-]*)$') { throw "IOGRID_VERSION is a version like 0.1.4, not '$version'." }
    if (-not [Environment]::Is64BitOperatingSystem) { throw 'iogrid needs a 64-bit Windows.' }

    $user = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Say 'Windows asks for your permission now, because this installs a service.'
        $env:IOGRID_PROFILE_STATE = $profileState
        $lines = @(Get-ChildItem Env:IOGRID_* | ForEach-Object { "`$env:$($_.Name)='$($_.Value -replace "'", "''")'" })
        $source = if ($PSCommandPath) { "& '$($PSCommandPath -replace "'", "''")'" } else { 'iwr -useb https://iogrid.org/install/win | iex' }
        $lines += "`$failed = 0; try { $source } catch { Write-Host `$_ -ForegroundColor Red; `$failed = 1 }"
        $lines += "Read-Host 'Press Enter to close this window'; exit `$failed"
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($lines -join "`n"))
        $window = Start-Process powershell.exe -Verb RunAs -Wait -PassThru -ArgumentList '-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $encoded
        if ($window.ExitCode -ne 0) { throw 'iogrid was not installed. The other window said why.' }
        Say 'Done.'
        return
    }

    $paired = (Test-Identity $state) -or (Test-Identity $profileState)
    if (-not $paired -and -not $code) {
        throw "This machine is not paired yet, and the command has no code. Nothing was installed. Sign in at $onboard and run the command it shows."
    }

    # --- get the program

    $release = if ($version -eq 'latest') { 'latest' } else { 'v' + $version.TrimStart('v') }
    # There is one build for Windows. On an ARM machine Windows translates it.
    $url = "$releases/$release/iogridd-windows-amd64.exe"
    $sum = "$new.sha256"
    New-Item -ItemType Directory -Force $folder | Out-Null
    $changed = $false
    $swapped = $false
    $before = Get-ServiceEntry
    $byHand = @()
    try {
        Say "Downloading $url"
        # Three times: "latest" may be replaced while this runs, and for a moment
        # the program and its checksum are not from the same version.
        for ($try = 1; ; $try++) {
            try {
                Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $new
                Invoke-WebRequest -UseBasicParsing -Uri "$url.sha256" -OutFile $sum
                $want = "$(Get-Content $sum -TotalCount 1)".Split(' ')[0].Trim().ToLower()
                $got = (Get-FileHash -Algorithm SHA256 $new).Hash.ToLower()
                if ($want -eq $got) { break }
                $problem = "The checksum is wrong: the file has $got, expected was $want."
            } catch {
                $problem = "The download or its checksum failed: $_"
            }
            if ($try -eq 3) { throw "$problem Nothing was changed." }
            Start-Sleep -Seconds 3
        }
        $answer = & $new version
        if ($LASTEXITCODE -ne 0) { throw 'The program does not run on this system. Nothing was changed.' }
        Say "Got $answer"

        # --- identity

        # Only the service, the system and administrators may read the key.
        New-Item -ItemType Directory -Force $state | Out-Null
        & icacls.exe $state /setowner '*S-1-5-32-544' /T /C /Q | Out-Null
        & icacls.exe $state /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-19:(OI)(CI)M' /Q | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "The rights of $state could not be set. Nothing was changed." }
        if (-not (Test-Identity $state) -and (Test-Identity $profileState)) {
            Say "Using the identity in $profileState"
            Copy-Item (Join-Path $profileState '*') $state -Recurse -Force
        }
        if ($code) {
            $arguments = @('pair', $code)
            if ($env:IOGRID_COORDINATOR_URL) { $arguments += @('--coordinator-url', $env:IOGRID_COORDINATOR_URL) }
            & $new @arguments
            if ($LASTEXITCODE -eq 0) {
                $paired = $true
            } elseif ($paired) {
                Say 'The code was refused, but this machine is paired already: going on with the update.'
            } else {
                throw "Pairing failed. A code works once and only for some minutes: get a new command at $onboard"
            }
        }

        # --- replace and start

        $changed = $true
        $byHand = @(Get-CimInstance Win32_Process -Filter "Name='iogridd.exe'" | Where-Object { -not $before -or $_.ProcessId -ne $before.ProcessId })
        foreach ($process in $byHand) { Say "Stopping a program that somebody started by hand: $($process.CommandLine)" }
        Stop-Iogridd
        if (Test-Path $program) { Copy-Item $program $old -Force } elseif (Test-Path $old) { Remove-Item $old -Force }
        $swapped = $true
        Move-Item $new $program -Force

        $command = "`"$program`" run"
        if (-not $before) {
            New-Service -Name $service -BinaryPathName $command -DisplayName 'iogrid provider' -Description 'Shares what this computer does not use with iogrid.' -StartupType Automatic | Out-Null
        }
        Set-ServiceEntry $command $account
        & sc.exe failure $service reset= 86400 actions= restart/10000/restart/10000/restart/60000 | Out-Null
        & sc.exe failureflag $service 1 | Out-Null
        Start-Service $service

        $good = 0
        for ($i = 0; $i -lt 40 -and $good -lt 3; $i++) {
            Start-Sleep -Seconds 1
            $answer = & $program status
            if ($LASTEXITCODE -eq 0 -and (Get-Service $service).Status -eq 'Running') { $good++ } else { $good = 0 }
        }
        if ($good -lt 3) {
            Get-Content (Join-Path $state 'iogridd.log') -Tail 20 -ErrorAction SilentlyContinue | Write-Host
            throw "The new program does not come up. $answer"
        }
        $changed = $false
    } finally {
        if ($changed) {
            Say 'Going back to how it was.'
            $ErrorActionPreference = 'Continue'
            Stop-Iogridd
            if ($swapped) {
                if (Test-Path $old) { Move-Item $old $program -Force } else { Remove-Item $program -Force -ErrorAction SilentlyContinue }
            }
            if ($before) {
                Set-ServiceEntry $before.PathName $before.StartName
                if ($before.State -eq 'Running') { Start-Service $service }
            } else {
                & sc.exe delete $service | Out-Null
            }
            foreach ($process in $byHand) {
                Invoke-CimMethod Win32_Process -MethodName Create -Arguments @{ CommandLine = $process.CommandLine } | Out-Null
            }
        }
        Remove-Item $new, $sum -Force -ErrorAction SilentlyContinue
    }

    Say $answer
    Say 'Done. It starts by itself from now on. To update it, run the same command without the code.'
    Say "State, in an administrator window: & '$program' status    Log: $(Join-Path $state 'iogridd.log')"
}

Install-Iogrid
