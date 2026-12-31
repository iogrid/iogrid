# Installs or updates the iogrid provider program (iogridd) on Windows 10 and 11.
#
#   first time   the command with your code, from https://iogrid.org/onboard:
#                  $env:IOGRID_PAIR_CODE='<code>'; iwr -useb https://iogrid.org/install/win | iex
#   update       a new version comes by itself (docs/adr/0030). By hand:
#                  iwr -useb https://iogrid.org/install/win | iex
#
# It downloads the program, checks it, asks the server if the code is good, and starts
# the Windows service "iogridd". If the new program does not come up, program, service,
# settings and what ran are put back, and the code is unused. When it runs, the code is
# used and this machine is paired. The state folder %ProgramData%\iogrid is used as it is.
# When a machine that is paired already gets a code that is not good, the program is
# updated, and the end is an error that says that the code was not used.
#
# Options, given like IOGRID_PAIR_CODE:
#   IOGRID_VERSION          this version instead of the newest one
#   IOGRID_RELEASE_URL      other download server
#   IOGRID_COORDINATOR_URL  other iogrid server to pair with
#   IOGRID_CHANGE_ACCOUNT=1 the machine is paired, and the code comes from another
#                           account: move the machine there
#   IOGRID_WAIT=<minutes>   something runs here for a customer: wait so long for its end, normally
#                           60 minutes, and then change nothing. A phone tells its user and closes
#                           within some minutes. 0 does not wait and cuts it. Without this the
#                           installer asks where somebody can answer
#
# Plain ASCII and no "exit" for a person: the text runs inside his window.
# installer/README.md says how it is tested.

# Only the job that gets new versions gives this: the folder where it has put one.
param([string]$Update)

# $from: that folder. $how gets a mark when the old program may be stopped, and the file that holds
# the state folder.
function Install-Iogrid([string]$from, [hashtable]$how = @{}) {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'    # Windows PowerShell downloads very slowly with it
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $onboard = 'https://iogrid.org/onboard'
    $service = 'iogridd'
    $account = 'NT AUTHORITY\LocalService'
    $folder = Join-Path $env:ProgramFiles 'iogrid'
    $program = Join-Path $folder 'iogridd.exe'
    # What is not in use lies in a new folder, where only administrators write and nobody else has
    # been before.
    $beside = "$folder.$([Guid]::NewGuid())"
    $new = Join-Path $beside 'iogridd.new.exe'
    $old = Join-Path $beside 'iogridd.old.exe'
    # The service of the system that gets new versions, see update_host.rs in
    # daemon/crates/platform-windows. The journal is there while it changes the program.
    $job = 'iogrid-update'
    $updater = Join-Path $folder 'iogrid-update.exe'
    $updates = Join-Path $folder 'update'
    $journal = Join-Path $updates 'job\journal'
    $busy = 'This computer is updating itself right now. Nothing was changed. Run this again in ten minutes.'
    $state = Join-Path $env:ProgramData 'iogrid'
    $restless = "Another program changes the folder $state right now. Nothing was changed."
    # The program used the profile of the person before it ran as a service.
    $profileState = if ($env:IOGRID_PROFILE_STATE) { $env:IOGRID_PROFILE_STATE } else { Join-Path $env:USERPROFILE '.iogrid' }
    $releases = if ($env:IOGRID_RELEASE_URL) { $env:IOGRID_RELEASE_URL } else { 'https://releases.iogrid.org' }
    $version = if ($env:IOGRID_VERSION) { $env:IOGRID_VERSION } else { 'latest' }
    $code = $env:IOGRID_PAIR_CODE
    $wait = $env:IOGRID_WAIT

    function Say([string]$text) { Write-Host "[iogrid] $text" }
    # What another account has put there is no identity of this machine.
    function Test-Identity([string]$path) {
        -not ($path -eq $state -and $stateIs -eq 'theirs') -and
        (Test-Path (Join-Path $path 'key.pem')) -and (Test-Path (Join-Path $path 'cert.pem'))
    }
    function Get-ServiceEntry([string]$name = $service) { Get-CimInstance Win32_Service -Filter "Name='$name'" }
    function Set-ServiceEntry([string]$path, [string]$startName, [string]$name = $service) {
        $result = Get-ServiceEntry $name | Invoke-CimMethod -MethodName Change -Arguments @{
            PathName = $path; StartMode = 'Automatic'; StartName = $startName; StartPassword = ''
        }
        if ($result.ReturnValue -ne 0) { throw "Windows refused the service settings (code $($result.ReturnValue))." }
    }
    # Every iogridd, also under the file name of the download. For the job only the program that is
    # installed: everybody can give this name to a program, and could hold a new version back with it.
    function Get-Running {
        Get-CimInstance Win32_Process | Where-Object {
            if ($from) { $_.ExecutablePath -eq $program } else { $_.Name -match '^iogridd(-windows-.*)?\.exe$' }
        }
    }
    function Stop-Iogridd {
        if (Get-Service $service -ErrorAction SilentlyContinue) { Stop-Service $service -Force }
        for ($i = 0; $i -lt 20 -and (Get-Running); $i++) {
            Get-Running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
            Start-Sleep -Seconds 1
        }
    }
    # What runs here for customers, asked with the new program. Whoever asks this way gets the computer
    # for five minutes: nothing new begins, phones close, and when nobody asks again it works on.
    function Get-Customers([string]$folderOfIt) {
        # Windows PowerShell makes an error of what a program writes to stderr.
        $ErrorActionPreference = 'Continue'
        $here = "$(& $new --state-dir $folderOfIt free 2>$null)".Trim()
        if ($LASTEXITCODE -eq 0) { return @{ Busy = $false } }
        if ($LASTEXITCODE -eq 5) { return @{ Busy = $true; Here = $here; TakesNew = $false } }
        # Up to 0.1.19 a program does not know the question. It only says how many there are.
        $here = @(& $new --state-dir $folderOfIt status 2>$null | ForEach-Object {
            if ($_ -match '^running for customers: (.+)') { $Matches[1] }
            elseif ($_ -match 'building \((\d+) at the moment\)') { "builds or phones ($($Matches[1]))" }
            elseif ($_ -match 'in use \((\d+) at the moment\)') { "phones ($($Matches[1]))" }
            elseif ($_ -match '^programs: (\d+) programs? runs?') { "programs ($($Matches[1]))" }
        }) -join ', '
        @{ Busy = [bool]$here; Here = $here; TakesNew = $true }
    }
    # A new program ends what the old one does for customers. So this waits for their end, unless the
    # owner says that it must not. The words are those of install.sh.
    function Wait-Customers([string]$folderOfIt) {
        $minutes = if ($wait) { [int]$wait } else { 60 }
        $shown = ''
        for ($waited = 0; ($now = Get-Customers $folderOfIt).Busy; $waited += $pause) {
            $here = $now.Here
            if ($minutes -and $here -and $here -ne $shown) {
                $runs = "This computer works for customers right now: $here."
                $meanwhile = if ($now.TakesNew) { 'The program that runs can still take something new meanwhile.' } else { 'Nothing new begins here meanwhile. A phone tells its user and closes within some minutes, and everything else goes on to its end.' }
                $cuts = 'cuts all of that, and what is not saved or finished is lost for them.'
                if ($shown) {
                    Say "Still running for customers: $here."
                } elseif (-not $wait -and [Environment]::UserInteractive -and -not [Console]::IsInputRedirected) {
                    Write-Host "`n$runs`nThis can wait until nothing of it runs, for up to 60 minutes. $meanwhile`nNot to wait $cuts"
                    # A PowerShell with -NonInteractive refuses the question.
                    $answer = try { Read-Host 'Wait? [Y/n]' } catch { }
                    if ($answer -match '^\s*no?\s*$') { $minutes = 0 } else { Say 'Waiting. Ctrl-C ends this and changes nothing here.' }
                } else {
                    Say "$runs This waits until nothing of it runs, for up to $minutes minutes. $meanwhile Not to wait: `$env:IOGRID_WAIT='0'; in front of the command. That $cuts"
                }
                $shown = $here
            }
            if (-not $minutes) {
                if ($here) { Say "This cuts what runs on this computer for customers: $here." }
                return
            }
            if ($waited -ge $minutes * 60) {
                throw "This has waited for $minutes min, and this computer still works for customers: $here. Nothing was changed. Run this again later. With `$env:IOGRID_WAIT='<minutes>'; in front of the command it waits longer, and with `$env:IOGRID_WAIT='0'; it cuts what runs."
            }
            # Until its service has heard that this computer takes nothing new, it is only seconds.
            $pause = if ($here) { 10 } else { 2 }
            Start-Sleep -Seconds $pause
        }
        if ($shown) { Say 'Nothing runs for a customer any more. The installation goes on.' }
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
    # The job asks the new program itself how it is. In here it opens nothing in the state
    # folder, because the account of the service could lead it somewhere else.
    function Wait-Up {
        $good = 0
        $last = 0
        for ($i = 0; $i -lt 40 -and $good -lt 3; $i++) {
            Start-Sleep -Seconds 1
            $up = $true
            if (-not $from) {
                $said = & $program status
                # 4 = it runs but is not paired.
                $up = $LASTEXITCODE -eq 0 -or ($LASTEXITCODE -eq 4 -and -not $paired)
            }
            $entry = Get-ServiceEntry
            if ($up -and $entry.State -eq 'Running' -and $entry.ProcessId -eq $last) { $good++ } else { $good = 0 }
            $last = $entry.ProcessId
        }
        if ($good -lt 3) {
            if (-not $from) { Get-Content (Join-Path $state 'iogridd.log') -Tail 20 -ErrorAction SilentlyContinue | Write-Host }
            throw "The program does not come up. $said"
        }
        $said
    }
    # A file that has just been in use may still be held for a moment.
    function Remove-Soon([string]$path) {
        for ($i = 0; Test-Path $path; $i++) {
            try { Remove-Item $path -Recurse -Force -ErrorAction Stop } catch { if ($i -ge 20) { throw } }
            Start-Sleep -Milliseconds 500
        }
    }
    # For the same reason.
    function Retry([scriptblock]$what) {
        for ($i = 0; ; $i++) {
            try { & $what; return } catch { if ($i -ge 20) { throw } }
            Start-Sleep -Milliseconds 500
        }
    }
    $sid = [Security.Principal.SecurityIdentifier]
    # Whether anybody can change this folder, or the files in it, beside the system, administrators, the
    # installer of Windows itself, and $me. S-1-3-0 is nobody: it stands for who makes a file.
    function Test-Open([string]$path, [string]$me) {
        $may = 'S-1-3-0', 'S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464', $me
        $acl = Get-Acl $path
        # Write, delete, change the rights or the owner, and the short words for them.
        $others = $acl.GetAccessRules($true, $true, $sid) | Where-Object {
            $_.AccessControlType -eq 'Allow' -and $may -notcontains $_.IdentityReference.Value -and
            ([int]$_.FileSystemRights -band 0x500D0156)
        }
        $others -or $may -notcontains $acl.GetOwner($sid).Value
    }
    # The job runs what lies there with all rights, so nobody but the system and
    # administrators may change anything there.
    function Protect-Folder {
        & icacls.exe $folder /setowner '*S-1-5-32-544' /T /C /Q | Out-Null
        & icacls.exe $folder /reset /T /C /Q | Out-Null
        foreach ($path in $folder, (Split-Path $folder)) {
            if (Test-Open $path) { throw "others than administrators can change $path." }
        }
    }
    # Every account may make a folder in ProgramData, and the account of the service may change the
    # state folder. So its rights are set in the moment it is made, and never on what is there
    # already: a link there, or a second name for a file, would lead them to something of the system.
    # Only the service, the system and administrators may read the key. iogrid.wxs does the same.
    $stateRights = New-Object Security.AccessControl.DirectorySecurity
    $stateRights.SetSecurityDescriptorSddlForm('O:BAG:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;LS)')
    function Get-Rights($acl) {
        @($acl.GetAccessRules($true, $true, $sid) | ForEach-Object {
            "$($_.AccessControlType) $($_.IdentityReference) $([int]$_.FileSystemRights) $($_.InheritanceFlags) $($_.PropagationFlags)"
        } | Sort-Object) -join '; '
    }
    # 'none'; 'ours': as it is made here; 'open': ours, but with other rights; 'theirs': another account has made it.
    function Get-State {
        $there = Get-Item $state -Force -ErrorAction SilentlyContinue
        if (-not $there) { return 'none' }
        if ($there.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw "$state is a link to another place. The key of this computer lies there, so iogrid uses no link. Take the link away, then run this again. Nothing was changed."
        }
        $acl = Get-Acl $state
        if ('S-1-5-18', 'S-1-5-32-544', 'S-1-5-19' -notcontains $acl.GetOwner($sid).Value) { return 'theirs' }
        if ((Get-Rights $acl) -eq (Get-Rights $stateRights)) { 'ours' } else { 'open' }
    }
    function New-State {
        $there = New-Object IO.DirectoryInfo $state
        if ($PSVersionTable.PSVersion.Major -ge 6) { [IO.FileSystemAclExtensions]::Create($there, $stateRights) } else { $there.Create($stateRights) }
        # Windows says nothing when somebody else was faster.
        if ((Get-State) -ne 'ours') { throw $restless }
    }
    function New-File([string]$path, [IO.FileOptions]$options = 'None') {
        New-Object IO.FileStream $path, ([IO.FileMode]::CreateNew), ([IO.FileAccess]::Write), ([IO.FileShare]::None), 4096, $options
    }
    # Where Windows has this open file, whatever links led to it.
    function Get-Place($file) {
        if (-not ('Iogrid.Place' -as [type])) {
            Add-Type -Namespace Iogrid -Name Place -MemberDefinition '[DllImport("kernel32.dll", CharSet = CharSet.Unicode)] public static extern uint GetFinalPathNameByHandle(Microsoft.Win32.SafeHandles.SafeFileHandle file, System.Text.StringBuilder path, uint size, uint flags);'
        }
        $place = New-Object Text.StringBuilder 32768
        if (-not [Iogrid.Place]::GetFinalPathNameByHandle($file.SafeFileHandle, $place, 32768, 0)) { throw "Windows does not say where $($file.Name) is." }
        "$place"
    }
    # The account of the service may give its folder another name at any moment and put a link there. Windows
    # does not let it while a file in the folder is open. So this opens one, and sees that it did not come
    # through such a link: it has to lie beside a file in the folder above.
    function Get-Hold([string]$path) {
        $name = [Guid]::NewGuid()
        $near = New-File "$path.$name" 'DeleteOnClose'
        try {
            $hold = New-File (Join-Path $path $name) 'DeleteOnClose'
            if ((Get-Place $hold) -eq (Get-Place $near).Replace(".$name", "\$name")) { return $hold }
            $hold.Close()
        } finally { $near.Close() }
        throw "Another program changes the folder $path right now."
    }
    # What is in a file, or nothing for a link and for one of two names of a file. It is open while this
    # looks, so nobody can put another one in its place.
    function Read-File([string]$path) {
        $file = [IO.File]::Open($path, 'Open', 'Read', 'ReadWrite')
        try {
            if (([IO.File]::GetAttributes($path) -band [IO.FileAttributes]::ReparsePoint) -or @(& fsutil.exe hardlink list $path).Count -ne 1) { return }
            $bytes = New-Object IO.MemoryStream
            $file.CopyTo($bytes)
            , $bytes.ToArray()
        } finally { $file.Close() }
    }
    # What has this name already goes first: it may be a second name for a file of the system.
    function Write-File([string]$path, [byte[]]$bytes) {
        [IO.File]::Delete($path)
        $file = New-File $path
        try { $file.Write($bytes, 0, $bytes.Length) } finally { $file.Close() }
    }
    # On Windows a state folder has no folders in it that iogridd needs.
    function Copy-Files($files) {
        foreach ($item in $files) {
            $bytes = Read-File $item.FullName
            if ($null -ne $bytes) { Write-File (Join-Path $state $item.Name) $bytes }
        }
    }
    # Takes a state folder away. A folder in it could become a link meanwhile, so each one is held too.
    function Remove-Folder([string]$path) {
        $ErrorActionPreference = 'Stop'
        if (-not ((Get-Item $path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            $hold = Get-Hold $path
            try {
                foreach ($item in Get-ChildItem $path -Force | Where-Object FullName -ne $hold.Name) {
                    if ($item.PSIsContainer) { Remove-Folder $item.FullName } else { [IO.File]::Delete($item.FullName) }
                }
            } finally { $hold.Close() }
        }
        # Only what is empty, and of a link only the link.
        [IO.Directory]::Delete($path)
    }
    function Test-Updates {
        # Its reason is no error of this script.
        $ErrorActionPreference = 'Continue'
        & $program update-host --can 2>&1 | Out-Null
        $LASTEXITCODE -eq 0
    }
    # Set up the job with the program that runs now, or take it away when that one does not
    # know it or the folder is not safe. The program runs already, so a step that fails is no
    # more than a line. Returns whether new versions come by themselves.
    function Set-Updates {
        $ErrorActionPreference = 'Stop'
        try {
            if (Get-ServiceEntry $job) { Stop-Service $job -Force }
            # What it has noted and saved is of the versions before.
            Remove-Soon $updates
            Remove-Soon $updater
            if (Test-Updates) {
                Protect-Folder
                Copy-Item $program $updater
                $command = "`"$updater`" update-host"
                if (-not (Get-ServiceEntry $job)) {
                    New-Service -Name $job -BinaryPathName $command -DisplayName 'iogrid updates' -Description 'Gets new versions of iogrid when nobody uses this computer.' -StartupType Automatic | Out-Null
                }
                Set-ServiceEntry $command 'LocalSystem' $job
                # It ends when a new version should do its work, and Windows starts that one.
                & sc.exe failure $job reset= 86400 actions= restart/10000/restart/10000/restart/60000 | Out-Null
                & sc.exe failureflag $job 1 | Out-Null
                Start-Service $job
                return $true
            }
        } catch {
            Say "New versions of the program will not come by themselves: $_ Run this command again, or do it from time to time."
        }
        if (Get-ServiceEntry $job) { & sc.exe delete $job | Out-Null }
        $false
    }
    # "iogridd pair". It reads the code from IOGRID_PAIR_CODE, because other programs can
    # read a command line. It prints what it says; its exit code is in $LASTEXITCODE.
    function Use-Code([string]$file, [string[]]$options = @()) {
        if ($env:IOGRID_CHANGE_ACCOUNT -eq '1') { $options += '--change-account' }
        if ($env:IOGRID_COORDINATOR_URL) { $options += '--coordinator-url', $env:IOGRID_COORDINATOR_URL }
        & $file pair @options | Out-Host
    }
    # A new file beside it and then the exchange, so that the identity is whole at every
    # moment. Nobody knows its name before. A file that did not change is not touched.
    function Restore-File([string]$path, [byte[]]$was) {
        if ((Test-Path $path) -and [Convert]::ToBase64String([IO.File]::ReadAllBytes($path)) -eq [Convert]::ToBase64String($was)) { return }
        $back = Join-Path (Split-Path $path) ([Guid]::NewGuid())
        Write-File $back $was
        try {
            if (Test-Path $path) { [IO.File]::Replace($back, $path, [NullString]::Value) } else { [IO.File]::Move($back, $path) }
        } catch { throw "$_ The file from before is $back now." }
    }

    # --- before anything changes

    if ($code -and $code -notmatch '^[A-Za-z0-9._-]+$') { throw "IOGRID_PAIR_CODE is not a code. Copy the whole command from $onboard" }
    if ($version -notmatch '^(latest|v?[0-9][0-9A-Za-z.-]*)$') { throw "IOGRID_VERSION is a version like 0.1.4, not '$version'." }
    if ($wait -and $wait -notmatch '^(0|[1-9][0-9]{0,3})$') { throw "IOGRID_WAIT is a number of minutes from 0 to 9999, not '$wait'." }
    if (-not [Environment]::Is64BitOperatingSystem) { throw 'iogrid needs a 64-bit Windows.' }

    $user = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Say 'Windows asks for your permission now, because this installs a service.'
        $env:IOGRID_PROFILE_STATE = $profileState
        $env:IOGRID_PERSON = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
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
        # 4: the program is there and runs, but the code was not used.
        $lines += "`$ends = 0; try { $source } catch { Write-Host `$_ -ForegroundColor Red; `$ends = if (`"`$_`" -like 'The program is *') { 4 } else { 1 } }"
        $lines += "Read-Host 'Press Enter to close this window'; exit `$ends"
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($lines -join "`n"))
        try {
            $window = Start-Process powershell.exe -Verb RunAs -Wait -PassThru -ArgumentList '-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $encoded
        } finally {
            if ($note) { Remove-Item $note -Force -ErrorAction SilentlyContinue }
        }
        if ($window.ExitCode -eq 4) { throw 'iogrid is installed and runs, but the code was not used. The other window said why.' }
        if ($window.ExitCode -ne 0) { throw 'iogrid was not installed. The other window said why.' }
        Say 'Done.'
        return
    }

    if (-not $from -and (Test-Path $journal) -and (Get-ServiceEntry $job).State -eq 'Running') { throw $busy }

    $stateIs = if ($from) { 'ours' } else { Get-State }
    if ($stateIs -eq 'theirs') { Say "Another account of this computer has made $state. Nothing of it is used." }

    # Others could change the folder of the program, or it leads somewhere else. Then the program
    # gets a new one: whoever holds something open in the old one keeps his rights on it.
    $open = -not $from -and (Test-Path $folder) -and (
        ((Get-Item $folder -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) -or (Test-Open $folder $user.Identity.User.Value))

    # A new version by itself is for the machine that it is: no question about that then.
    $paired = $from -or (Test-Identity $state)
    $adopt = $null
    if (-not $paired -and (Test-Identity $profileState)) {
        $adopt = $profileState
        $paired = $true
    }

    # The machine must stay the provider that it is. So each program that somebody
    # started by hand is asked for its state folder before the code is used. Only those of this person,
    # of the system and of the account of the service: any other account could give the machine its own identity.
    $before = Get-ServiceEntry
    $asked = $env:IOGRID_PERSON, $user.Identity.User.Value, 'S-1-5-18', 'S-1-5-19'
    $byHand = @(if (-not $from) {
        Get-Running | Where-Object { -not $before -or $_.ProcessId -ne $before.ProcessId } | ForEach-Object {
            $owner = (Invoke-CimMethod -InputObject $_ -MethodName GetOwnerSid -ErrorAction SilentlyContinue).Sid
            if ($owner -and $asked -contains $owner) { Add-Member -InputObject $_ -NotePropertyName Owner -NotePropertyValue $owner -PassThru }
        }
    })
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
    if (-not $from) {
        $port = 7777
        $ours = Join-Path $(if ($adopt) { $adopt } else { $state }) 'config.toml'
        if ((Test-Path $ours) -and (Get-Content -Raw $ours) -match '(?m)^ui_listen = ".*:(\d+)"') { $port = [int]$Matches[1] }
        $holder = Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($holder -and @(Get-Running | ForEach-Object ProcessId) -notcontains $holder.OwningProcess) {
            throw "Process $($holder.OwningProcess) uses port $port, which iogridd needs. If it is an iogridd, stop it. Then run this again."
        }
    }

    if (-not $paired -and -not $code) {
        throw "This machine is not paired yet, and the command has no code. Nothing was installed. Sign in at $onboard and run the command it shows."
    }

    # --- get the program

    $release = if ($version -eq 'latest') { 'latest' } else { 'v' + $version.TrimStart('v') }
    # There is one build for Windows. On an ARM machine Windows translates it.
    $url = "$releases/$release/iogridd-windows-amd64.exe"
    $sum = "$new.sha256"
    New-Item -ItemType Directory $beside | Out-Null
    $changed = $false
    $swapped = $false
    $done = $false
    $paused = $false    # the job is stopped
    $shut = $null       # where the open folder of the program is now
    $kept = $false      # the old program is still in $beside
    $refused = $false   # the code was not taken
    $made = $false      # the state folder is a new one
    $aside = $null      # where the one that was there is now
    $stateFiles = 'config.toml', 'cert.pem', 'key.pem'
    $saved = $null    # what was in them; in memory, because key.pem is a secret
    try {
        if ($from) { Copy-Item (Join-Path $from 'iogridd.exe') $new -Force } else { Say "Downloading $url" }
        # Three times: "latest" may be replaced while this runs, and for a moment
        # the program and its checksum are not from the same version.
        for ($try = 1; -not $from; $try++) {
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
        # The job has waited before it starts this.
        if (-not $from -and $paired -and (Get-Running)) { Wait-Customers $(if ($adopt) { $adopt } else { $state }) }

        # --- identity

        if (-not $from) {
            if ((Get-State) -ne $stateIs) { throw $restless }
            if ('open', 'theirs' -contains $stateIs) {
                $to = "$state.$(Get-Date -Format yyyyMMddHHmmss)"
                try { [IO.Directory]::Move($state, $to) } catch {
                    throw "Other accounts can change the folder $state, so it has to be a new one, and the old one could not be moved away: $_ Stop the program that uses it (for the service: Stop-Service $service), then run this again. Nothing was changed."
                }
                $aside = $to
            }
            if ($stateIs -ne 'ours') {
                New-State
                $made = $true
            }
            # From here to the end nobody can swap it.
            $how.Hold = Get-Hold $state
            if ((Get-State) -ne 'ours') { throw $restless }
            if ($stateIs -eq 'open') {
                # The same machine, so it gets its files.
                $files = Get-ChildItem $aside -File -Force
                $hold = Get-Hold $aside
                try { Copy-Files $files } finally { $hold.Close() }
            }
            $all = @{}
            foreach ($name in $stateFiles) {
                $path = Join-Path $state $name
                if (-not (Test-Path $path)) { continue }
                $all[$name] = Read-File $path
                # It would come back as a file that the service may read, and perhaps it may not read this one.
                if ($null -eq $all[$name]) { throw "$path is a link or a second name for another file. Put a copy there, then run this again. Nothing was changed." }
            }
            # Only when it is all of them: going back takes away what is not in it.
            $saved = $all
        }
        if ($adopt) {
            Say "Using the identity in $adopt. That folder stays until 'iogridd uninstall', and is not used any more."
            Copy-Files (Get-ChildItem $adopt -File -Force)
            Write-File (Join-Path $state 'adopted-from') ([Text.Encoding]::UTF8.GetBytes($adopt))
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
                $refused = $true
            }
        }

        # --- replace and start

        # The job may have begun while this one asked and downloaded. It puts back what it
        # has begun when it starts again.
        if (-not $from -and (Get-ServiceEntry $job).State -eq 'Running') {
            $paused = $true
            Stop-Service $job -Force
            if (Test-Path $journal) { throw $busy }
        }
        $changed = $true
        $how.Changed = $true
        foreach ($process in $byHand) { Say "Stopping a program that somebody started by hand: $($process.CommandLine)" }
        Stop-Iogridd
        if (-not $from -and (Get-Running)) { throw 'Another iogridd comes back whenever it is stopped. Stop what starts it, then run this again.' }
        for ($i = 0; $open -and -not $shut; $i++) {
            $to = "$folder.$(Get-Date -Format yyyyMMddHHmmss)"
            try { [IO.Directory]::Move($folder, $to); $shut = $to } catch {
                if ($i -ge 20) { throw "Other accounts can change the folder $folder, so it has to be a new one, and the old one could not be moved away: $_ Restart the computer, then run this again." }
                Start-Sleep -Milliseconds 500
            }
        }
        New-Item -ItemType Directory -Force $folder | Out-Null
        # Everybody can start the program again and again. One that runs cannot be written over, but it
        # can get another name.
        if (Test-Path $program) { Move-Item $program $old }
        $swapped = $true
        Move-Item $new $program

        $command = "`"$program`" run"
        if (-not $before) {
            New-Service -Name $service -BinaryPathName $command -DisplayName 'iogrid provider' -Description 'Shares what this computer does not use with iogrid.' -StartupType Automatic | Out-Null
        }
        Set-ServiceEntry $command $account
        & sc.exe failure $service reset= 86400 actions= restart/10000/restart/10000/restart/60000 | Out-Null
        & sc.exe failureflag $service 1 | Out-Null
        try { Start-Service $service } catch { throw "The program does not come up. $_" }

        $answer = Wait-Up
        $changed = $false
        $done = $true
    } finally {
        $ErrorActionPreference = 'Continue'
        if ($changed) {
            Say 'Going back to how it was.'
            Stop-Iogridd
            if ($shut) {
                try {
                    Remove-Soon $folder
                    [IO.Directory]::Move($shut, $folder)
                } catch {
                    Say "$folder could not be put back: $_ What was in it is in $shut now."
                }
            } elseif ($swapped) {
                try {
                    Retry {
                        if ((Test-Path $program) -and -not (Test-Path $new)) { [IO.File]::Move($program, $new) }
                        if (Test-Path $old) { [IO.File]::Move($old, $program) }
                    }
                } catch {
                    # Everybody may read it, and can keep its name with that. Then a copy of it goes there.
                    try { if (Test-Path $old) { [IO.File]::Copy($old, $program, $true) } } catch {
                        $kept = $true
                        Say "The old program could not be put back: $_ It is $old now."
                    }
                }
            }
        }
        if (-not $done -and ($saved -or $made -or $aside)) {
            if ($made -or $aside) {
                if ($how.Hold) { $how.Hold.Close() }
                $gone = "$state.$([Guid]::NewGuid())"
                try {
                    Retry {
                        if ($made -and (Test-Path $state) -and -not (Test-Path $gone)) { [IO.Directory]::Move($state, $gone) }
                        if ($aside) { [IO.Directory]::Move($aside, $state) }
                    }
                } catch {
                    Say "$state could not be put back: $_$(if ($aside) { " What was in it is in $aside now." })"
                }
                if (Test-Path $gone) {
                    try { Retry { Remove-Folder $gone } } catch { Say "$gone could not be taken away: $_ Nothing uses it." }
                }
            } else {
                foreach ($name in $stateFiles) {
                    $path = Join-Path $state $name
                    try {
                        if ($saved.ContainsKey($name)) { Restore-File $path $saved[$name] } else { [IO.File]::Delete($path) }
                    } catch {
                        Say "$path could not be put back: $_"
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
            # They get the rights of an administrator here, so no program of the account of the service.
            foreach ($process in $byHand | Where-Object Owner -ne 'S-1-5-19') {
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
        if (-not $kept) { try { Remove-Soon $beside } catch { } }
        # And what a run has left that was cut off. The only old program may be in there, so not before a
        # new one runs.
        Get-Item "$folder.*" | Where-Object { $done -and $_.Name -match '^iogrid\.[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' } | ForEach-Object {
            try { [IO.Directory]::Delete($_.FullName, $true) } catch { }
        }
        if ($paused -and -not $done) { Start-Service $job }
        if ((Test-Path $folder) -and -not (Get-ChildItem $folder -Force)) { Remove-Item $folder }
    }
    # The job puts the new program in its own place when it has seen that it works.
    if ($from) { return }
    $byItself = Set-Updates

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
    foreach ($pair in @($folder, $shut), @($state, $aside)) {
        if ($pair[1]) { Say "Other accounts could change the folder that was in $($pair[0]). It is in $($pair[1]) now, and nothing uses it." }
    }
    # Whoever gave a code counts on what it brings, such as a limit, so this is no success.
    if ($refused) { throw 'The program is up to date and runs as the machine that it was, but the code was not used, so nothing of it counts. The reason is above.' }
    Say $(if ($byItself) { 'Done. It starts by itself from now on, and new versions come by themselves.' } else { 'Done. It starts by itself from now on. To update it, run the same command without the code.' })
    Say "State, in an administrator window: & '$program' status    Log: $(Join-Path $state 'iogridd.log')"
}

$how = @{}
if ($Update) {
    # The version before this one makes this call. So its shape, the place of the program in
    # that folder, the numbers and "[iogrid] " stay as they are. 1: the old program goes on as
    # it was. 3: it was stopped.
    try { Install-Iogrid $Update $how } catch {
        Write-Host "[iogrid] $_"
        exit $(if ($how.Changed) { 3 } else { 1 })
    }
    exit 0
}
try { Install-Iogrid '' $how } finally { if ($how.Hold) { $how.Hold.Close() } }
