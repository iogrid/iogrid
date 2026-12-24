# Installs or updates the iogrid provider program (iogridd) on Windows 10 and 11.
#
#   first time   the command with your code, from https://iogrid.org/onboard:
#                  $env:IOGRID_PAIR_CODE='<code>'; iwr -useb https://iogrid.org/install/win | iex
#   update       iwr -useb https://iogrid.org/install/win | iex
#
# It downloads the program, checks it, asks the server if the code is good, and starts
# the Windows service "iogridd". If the new program does not come up, program, service,
# settings and what ran are put back, and the code is unused. When it runs, the code is
# used and this machine is paired. The state folder %ProgramData%\iogrid is used as it is.
#
# Options, given like IOGRID_PAIR_CODE:
#   IOGRID_VERSION          this version instead of the newest one
#   IOGRID_RELEASE_URL      other download server
#   IOGRID_COORDINATOR_URL  other iogrid server to pair with
#   IOGRID_CHANGE_ACCOUNT=1 the machine is paired, and the code comes from another
#                           account: move the machine there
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
    # Every iogridd, also under the file name of the download.
    function Get-Running {
        Get-CimInstance Win32_Process | Where-Object { $_.Name -match '^iogridd(-windows-.*)?\.exe$' }
    }
    function Stop-Iogridd {
        if (Get-Service $service -ErrorAction SilentlyContinue) { Stop-Service $service -Force }
        for ($i = 0; $i -lt 20 -and (Get-Running); $i++) {
            Get-Running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
            Start-Sleep -Seconds 1
        }
    }
    # What a running program was told on its command line, or nothing.
    function Get-Option($process, [string]$flag) {
        if ($process.CommandLine -match "\s(?:`"$flag=([^`"]*)`"|$flag(?:=|\s+)(?:`"([^`"]*)`"|(\S+)))") {
            "$($Matches[1])$($Matches[2])$($Matches[3])"
        }
    }
    function Get-KeyHash([string]$path) { (Get-FileHash -Algorithm SHA256 (Join-Path $path 'key.pem')).Hash }
    # Wait until the program is up, and see that the service keeps the same process for a
    # moment: one that starts again and again is not up. Returns what the program says.
    function Wait-Up {
        $good = 0
        $last = 0
        for ($i = 0; $i -lt 40 -and $good -lt 3; $i++) {
            Start-Sleep -Seconds 1
            $said = & $program status
            # 4 = it runs but is not paired.
            $up = $LASTEXITCODE -eq 0 -or ($LASTEXITCODE -eq 4 -and -not $paired)
            $entry = Get-ServiceEntry
            if ($up -and $entry.State -eq 'Running' -and $entry.ProcessId -eq $last) { $good++ } else { $good = 0 }
            $last = $entry.ProcessId
        }
        if ($good -lt 3) {
            Get-Content (Join-Path $state 'iogridd.log') -Tail 20 -ErrorAction SilentlyContinue | Write-Host
            throw "The program does not come up. $said"
        }
        $said
    }
    # "iogridd pair". It reads the code from IOGRID_PAIR_CODE, because other programs can
    # read a command line. It prints what it says; its exit code is in $LASTEXITCODE.
    function Use-Code([string]$file, [string[]]$options = @()) {
        if ($env:IOGRID_CHANGE_ACCOUNT -eq '1') { $options += '--change-account' }
        if ($env:IOGRID_COORDINATOR_URL) { $options += '--coordinator-url', $env:IOGRID_COORDINATOR_URL }
        & $file pair @options | Out-Host
    }
    # A new file beside it and then the exchange, so that the identity is whole at every
    # moment. A file that did not change is not touched.
    function Restore-File([string]$path, [byte[]]$was) {
        if ((Test-Path $path) -and [Convert]::ToBase64String([IO.File]::ReadAllBytes($path)) -eq [Convert]::ToBase64String($was)) { return }
        [IO.File]::WriteAllBytes("$path.back", $was)
        if (Test-Path $path) { [IO.File]::Replace("$path.back", $path, [NullString]::Value) } else { [IO.File]::Move("$path.back", $path) }
    }

    # --- before anything changes

    if ($code -and $code -notmatch '^[A-Za-z0-9._-]+$') { throw "IOGRID_PAIR_CODE is not a code. Copy the whole command from $onboard" }
    if ($version -notmatch '^(latest|v?[0-9][0-9A-Za-z.-]*)$') { throw "IOGRID_VERSION is a version like 0.1.4, not '$version'." }
    if (-not [Environment]::Is64BitOperatingSystem) { throw 'iogrid needs a 64-bit Windows.' }

    $user = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Say 'Windows asks for your permission now, because this installs a service.'
        $env:IOGRID_PROFILE_STATE = $profileState
        $lines = @(Get-ChildItem Env:IOGRID_* | Where-Object Name -ne 'IOGRID_PAIR_CODE' |
            ForEach-Object { "`$env:$($_.Name)='$($_.Value -replace "'", "''")'" })
        # Other programs can read a command line, so the code goes into a file that only
        # this person, the system and administrators may read. The new window deletes it.
        $note = $null
        if ($code) {
            $note = Join-Path ([IO.Path]::GetTempPath()) "iogrid-$([Guid]::NewGuid()).txt"
            New-Item -ItemType File $note | Out-Null
            & icacls.exe $note /inheritance:r /grant:r "*$([Security.Principal.WindowsIdentity]::GetCurrent().User.Value):F" '*S-1-5-18:F' '*S-1-5-32-544:F' /Q | Out-Null
            if ($LASTEXITCODE -ne 0) { Remove-Item $note; throw "The rights of $note could not be set. Nothing was installed." }
            [IO.File]::WriteAllText($note, $code)
            $quoted = $note -replace "'", "''"
            $lines += "`$env:IOGRID_PAIR_CODE = [IO.File]::ReadAllText('$quoted'); Remove-Item '$quoted'"
        }
        $source = if ($PSCommandPath) { "& '$($PSCommandPath -replace "'", "''")'" } else { 'iwr -useb https://iogrid.org/install/win | iex' }
        $lines += "`$failed = 0; try { $source } catch { Write-Host `$_ -ForegroundColor Red; `$failed = 1 }"
        $lines += "Read-Host 'Press Enter to close this window'; exit `$failed"
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($lines -join "`n"))
        try {
            $window = Start-Process powershell.exe -Verb RunAs -Wait -PassThru -ArgumentList '-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $encoded
        } finally {
            if ($note) { Remove-Item $note -Force -ErrorAction SilentlyContinue }
        }
        if ($window.ExitCode -ne 0) { throw 'iogrid was not installed. The other window said why.' }
        Say 'Done.'
        return
    }

    $paired = Test-Identity $state
    $adopt = $null
    if (-not $paired -and (Test-Identity $profileState)) {
        $adopt = $profileState
        $paired = $true
    }

    # The machine must stay the provider that it is. So each program that somebody
    # started by hand is asked for its state folder before the code is used.
    $before = Get-ServiceEntry
    $byHand = @(Get-Running | Where-Object { -not $before -or $_.ProcessId -ne $before.ProcessId })
    foreach ($process in $byHand) {
        $number = $process.ProcessId
        if (Get-Option $process '--vpn-svc') { throw "Process $number runs as a VPN exit, which needs Linux. Stop it, then run this again." }
        $theirs = Get-Option $process '--state-dir'
        if (-not $theirs) { $theirs = if (Test-Identity $profileState) { $profileState } else { $state } }
        if (-not [IO.Path]::IsPathRooted($theirs)) { throw "The state folder of process $number is '$theirs', and Windows does not say where that is. Stop the process, then run this again." }
        if (-not (Test-Identity $theirs)) { continue }
        $ours = if ($adopt) { $adopt } else { $state }
        if (-not $paired) {
            $adopt = $theirs
            $paired = $true
        } elseif ((Get-KeyHash $theirs) -ne (Get-KeyHash $ours)) {
            throw "This machine has two identities: process $number runs with the one in $theirs, and the other one is in $ours. Stop that process to keep the other one, or move $ours away to keep the one that runs. Then run this again."
        }
    }

    # A program that this installer does not know would make the new one fail.
    $port = 7777
    $ours = Join-Path $(if ($adopt) { $adopt } else { $state }) 'config.toml'
    if ((Test-Path $ours) -and (Get-Content -Raw $ours) -match '(?m)^ui_listen = ".*:(\d+)"') { $port = [int]$Matches[1] }
    $holder = Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($holder -and @(Get-Running | ForEach-Object ProcessId) -notcontains $holder.OwningProcess) {
        throw "Process $($holder.OwningProcess) uses port $port, which iogridd needs. If it is an iogridd, stop it. Then run this again."
    }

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
    $done = $false
    $hadState = Test-Path $state
    $stateFiles = 'config.toml', 'cert.pem', 'key.pem'
    $saved = $null    # what was in them; in memory, because key.pem is a secret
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
        $saved = @{}
        foreach ($name in $stateFiles) {
            $path = Join-Path $state $name
            if (Test-Path $path) { $saved[$name] = [IO.File]::ReadAllBytes($path) }
        }
        if ($adopt) {
            Say "Using the identity in $adopt. That folder stays until 'iogridd uninstall', and is not used any more."
            Copy-Item (Join-Path $adopt '*') $state -Recurse -Force
            [IO.File]::WriteAllText((Join-Path $state 'adopted-from'), $adopt)
        }
        # Ask the server if it would take the code. This uses nothing up.
        if ($code) {
            Use-Code $new '--check'
            if ($LASTEXITCODE -eq 5) {
                throw "Nothing was changed. This machine is in one iogrid account, and the command comes from another one: from the account of the person who signed in at $onboard and copied it. If you did not copy it yourself, do not go on. If you want to move the machine to that account, put `$env:IOGRID_CHANGE_ACCOUNT='1'; in front of the command and run it again."
            } elseif ($LASTEXITCODE -ne 0 -and -not $paired) {
                throw 'Nothing was installed. The reason is above.'
            } elseif ($LASTEXITCODE -ne 0) {
                Say 'This machine is paired already: going on with the update, without the code. The reason is above.'
                $code = $null
            }
        }

        # --- replace and start

        $changed = $true
        foreach ($process in $byHand) { Say "Stopping a program that somebody started by hand: $($process.CommandLine)" }
        Stop-Iogridd
        if (Get-Running) { throw 'Another iogridd comes back whenever it is stopped. Stop what starts it, then run this again.' }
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

        $answer = Wait-Up
        $changed = $false
        $done = $true
    } finally {
        $ErrorActionPreference = 'Continue'
        if ($changed) {
            Say 'Going back to how it was.'
            Stop-Iogridd
            if ($swapped) {
                if (Test-Path $old) { Move-Item $old $program -Force } else { Remove-Item $program -Force -ErrorAction SilentlyContinue }
            }
        }
        if (-not $done -and ($saved -or -not $hadState)) {
            if (-not $hadState) {
                Remove-Item $state -Recurse -Force -ErrorAction SilentlyContinue
            } else {
                foreach ($name in $stateFiles) {
                    $path = Join-Path $state $name
                    try {
                        if ($saved.ContainsKey($name)) { Restore-File $path $saved[$name] } elseif (Test-Path $path) { Remove-Item $path -Force }
                    } catch {
                        Say "$path could not be put back: $_ If there is a $path.back, it is the file from before."
                    }
                }
            }
        }
        if ($changed) {
            if ($before) {
                Set-ServiceEntry $before.PathName $before.StartName
                if ($before.State -eq 'Running') { Start-Service $service }
            } else {
                & sc.exe delete $service | Out-Null
            }
            foreach ($process in $byHand) {
                if (Get-Running) { break }
                # The command line may name the program without its folder.
                $arguments = $process.CommandLine -replace '^\s*("[^"]*"|\S+)\s*', ''
                Invoke-CimMethod Win32_Process -MethodName Create -Arguments @{
                    CommandLine = "`"$($process.ExecutablePath)`" $arguments"; CurrentDirectory = Split-Path $process.ExecutablePath
                } | Out-Null
                Start-Sleep -Seconds 3
            }
            $ran = $byHand -or ($before -and $before.State -eq 'Running')
            if ($ran -and -not (Get-Running)) {
                Say 'The old program does not run again. Please start it yourself.'
                foreach ($process in $byHand) { Say "It ran as: $($process.CommandLine)" }
            }
        }
        Remove-Item $new, $sum -Force -ErrorAction SilentlyContinue
        if (-not (Get-ChildItem $folder -Force)) { Remove-Item $folder }
    }

    # The last step, when the new program runs. So a program that does not come up leaves
    # no entry on the server, neither in this account nor in another one.
    if ($code) {
        Use-Code $program
        if ($LASTEXITCODE -ne 0) {
            throw $(if ($paired) { 'The program is up to date and runs as the machine that it was. Only the code was not used, the reason is above.' } else { 'The program is installed and runs, but this machine is not paired yet. The reason is above.' })
        }
        $paired = $true
        Stop-Service $service -Force
        Start-Service $service
        $answer = Wait-Up
    }

    Say $answer
    Say 'Done. It starts by itself from now on. To update it, run the same command without the code.'
    Say "State, in an administrator window: & '$program' status    Log: $(Join-Path $state 'iogridd.log')"
}

Install-Iogrid
