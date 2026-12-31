# The whole way on Windows: the real install.ps1 through "iwr | iex", the real
# program, the real providers-svc, a code from it, the Windows service. The same
# steps as e2e.sh, which says more about them.
#
#   e2e.ps1 -Iogridd <iogridd.exe> -ProvidersSvc <providers-svc.exe>
#
# A program that was built with a key for new versions gets the job for them too (docs/adr/0030),
# and any other one does not. How a new version comes by itself: updates.ps1.
#
# Run it as administrator and only on a machine that can be thrown away.
param(
    [Parameter(Mandatory = $true)][string]$Iogridd,
    [Parameter(Mandatory = $true)][string]$ProvidersSvc
)
$ErrorActionPreference = 'Stop'

$folder = Join-Path $env:ProgramFiles 'iogrid'
$program = Join-Path $folder 'iogridd.exe'
$updater = Join-Path $folder 'iogrid-update.exe'
$state = Join-Path $env:ProgramData 'iogrid'
$file = 'iogridd-windows-amd64.exe'
$coordinator = 'http://127.0.0.1:18080'
$downloads = 'http://127.0.0.1:18090'
$serviceToken = 'only-for-this-test'
$owner = '00000000-0000-0000-0000-0000000e2e00'
$otherOwner = '00000000-0000-0000-0000-0000000e2e01'
$work = Join-Path ([IO.Path]::GetTempPath()) "iogrid-e2e-$PID"
$latest = Join-Path $work 'www\latest'
$victims = Join-Path $env:ProgramFiles "iogrid-e2e-$PID"
# Where another account of this test may write.
$room = Join-Path $env:ProgramData "iogrid-e2e-$PID"
$task = "iogrid-e2e-$PID"

function Step([string]$text) { Write-Host "`n=== $text" }
function Same($got, $want, [string]$what) { if ("$got" -ne "$want") { throw "FAIL: ${what}: expected '$want', got '$got'" } }
function Offer([string]$path) {
    Copy-Item $path (Join-Path $latest $file) -Force
    $hash = (Get-FileHash -Algorithm SHA256 $path).Hash.ToLower()
    Set-Content (Join-Path $latest "$file.sha256") "$hash  $file" -Encoding ascii
}
function Invoke-Rpc([string]$method, $body) {
    Invoke-RestMethod -Method Post -Uri "$coordinator/iogrid.providers.v1.ProviderRegistrationService/$method" `
        -Headers @{ Authorization = "Bearer $serviceToken" } -ContentType 'application/json' -Body ($body | ConvertTo-Json)
}
function Get-Code([string]$account = $owner) { (Invoke-Rpc 'IssuePairingToken' @{ owner_user_id = @{ value = $account } }).pairingToken }
# The ids of the machines of an account.
function Get-Machines([string]$account = $owner) {
    @((Invoke-Rpc 'ListProviders' @{ owner_user_id = @{ value = $account } }).providers | Where-Object { $_ } | ForEach-Object { $_.id.value }) -join ' '
}
function Get-Readers([string]$path) {
    @((Get-Acl $path).Access | ForEach-Object { $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } | Sort-Object -Unique) -join ' '
}
# Where the installer has put a state folder that it does not use.
function Get-Aside {
    $all = @(Get-Item "$state.*")
    Same $all.Count 1 'state folders that were moved away'
    $all[0].FullName
}
function Get-Files { @('config.toml', 'cert.pem', 'key.pem' | ForEach-Object { (Get-FileHash (Join-Path $state $_)).Hash }) -join ' ' }
# What the installer needs for the time of its work is gone after it.
function Test-NothingBeside([string]$when) { Same (@(Get-Item "$folder.*") -join ' ') '' "folders beside the program $when" }
function Test-Nothing {
    Test-NothingBeside 'when nothing is installed'
    if ((Test-Path $program) -or (Test-Path $updater) -or (Test-Path $state) -or (Get-Service iogridd, iogrid-update -ErrorAction SilentlyContinue)) { throw 'FAIL: something was installed' }
}
# Who can change this file or folder, or the files in it, beside the system, administrators and the
# installer of Windows. S-1-3-0 stands for who makes a file.
function Get-Others([string]$path) {
    @((Get-Acl $path).GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier]) | Where-Object {
        $_.AccessControlType -eq 'Allow' -and ([int]$_.FileSystemRights -band 0x500D0156)
    } | ForEach-Object { $_.IdentityReference.Value } | Where-Object { $_ -notmatch '^S-1-(3-0|5-(18|32-544|80-956008885-.*))$' }) -join ' '
}
# A folder with a file, as only administrators can make it. Nothing that the installer does may change
# who can write there.
function New-Victim([string]$name) {
    $path = Join-Path $victims $name
    New-Item -ItemType Directory $path | Out-Null
    Set-Content (Join-Path $path 'file.txt') 'of the system' -Encoding ascii
    $path
}
function Get-Rights([string]$path) { @($path, (Join-Path $path 'file.txt') | ForEach-Object { (Get-Acl $_).Sddl }) -join ' ' }
# A state folder with the rights that the installer gives it.
function New-OurState {
    New-Item -ItemType Directory $state | Out-Null
    & icacls.exe $state /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-19:(OI)(CI)M' /Q | Out-Null
    & icacls.exe $state /setowner '*S-1-5-32-544' /Q | Out-Null
    Same $LASTEXITCODE 0 'the state folder is made'
}
# Takes away every state folder. A link goes, and not what it leads to.
function Remove-States {
    foreach ($path in @(Get-Item $state, "$state.*" -Force -ErrorAction SilentlyContinue | ForEach-Object FullName)) {
        if ((Get-Item $path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { [IO.Directory]::Delete($path) } else { Remove-Item $path -Recurse -Force }
    }
}
function New-Program([string]$path, [string]$text) {
    $source = Join-Path $work 'program.cs'
    Set-Content $source $text
    & (Join-Path $env:windir 'Microsoft.NET\Framework64\v4.0.30319\csc.exe') /nologo "/out:$path" $source
    Same $LASTEXITCODE 0 "$path is built"
}
# Starts a program in an account of Windows itself that has few rights, LOCALSERVICE or NETWORKSERVICE.
# It is at work when this file is there.
function Start-As([string]$account, [string]$file, [string]$arguments, [string]$ready) {
    $what = @{
        TaskName  = $task
        Action    = New-ScheduledTaskAction -Execute $file -Argument $arguments
        Principal = New-ScheduledTaskPrincipal -UserId $account -LogonType ServiceAccount
        Settings  = New-ScheduledTaskSettingsSet -Priority 4
    }
    Register-ScheduledTask @what -Force | Out-Null
    Start-ScheduledTask $task
    for ($i = 0; $ready -and -not (Test-Path $ready); $i++) { if ($i -ge 60) { throw "FAIL: $file does not start in the account $account" }; Start-Sleep 1 }
}
function Stop-As {
    if (-not (Get-ScheduledTask $task -ErrorAction SilentlyContinue)) { return }
    Stop-ScheduledTask $task
    for ($i = 0; $i -lt 30 -and (Get-ScheduledTask $task).State -eq 'Running'; $i++) { Start-Sleep 1 }
    Unregister-ScheduledTask $task -Confirm:$false
}
# The job for new versions is there if this program can use it, and nobody else can change what
# the job runs with all rights.
function Test-TheJob([string]$when) {
    $entry = Get-CimInstance Win32_Service -Filter "Name='iogrid-update'"
    & $program update-host --can 2>&1 | Write-Host
    if ($LASTEXITCODE -ne 0) {
        if ($entry -or (Test-Path $updater)) { throw "FAIL: there is a job for new versions $when, and this program knows nothing of it" }
        return
    }
    Same $entry.State 'Running' "the job for new versions $when"
    Same $entry.StartName 'LocalSystem' "account of the job $when"
    Same $entry.StartMode 'Auto' "start of the job $when"
    Same $entry.PathName "`"$updater`" update-host" "command of the job $when"
    Same (Get-FileHash $updater).Hash (Get-FileHash $program).Hash "program of the job $when"
    $log = Join-Path $folder 'update\update.log'
    for ($i = 0; -not (Test-Path $log); $i++) { if ($i -ge 30) { throw "FAIL: the job does nothing $when" }; Start-Sleep 1 }
    foreach ($path in $folder, $program, $updater, (Join-Path $folder 'update'), (Join-Path $folder 'update\job')) {
        Same (Get-Others $path) '' "who else can change $path $when"
    }
}
# The window breaks the lines of an error where it likes.
function Test-Said([string]$words) { if (-not ($out -replace '\s').Contains(($words -replace '\s'))) { throw "FAIL: it does not say '$words'" } }
# Runs the installer as a person does, in Windows PowerShell. $script:rc is not 0
# if it stopped with an error. The options are in its environment and not in the text of the
# command: that text has once arrived without the first of them, and the installer went on.
function Install-With([hashtable]$options = @{}) {
    $given = @{ IOGRID_RELEASE_URL = $downloads; IOGRID_COORDINATOR_URL = $coordinator } + $options
    foreach ($name in $given.Keys) { if (-not $given[$name]) { throw "FAIL: $name is empty" } }
    try {
        foreach ($name in $given.Keys) { Set-Item "Env:$name" $given[$name] }
        powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "iwr -useb $downloads/install | iex" 2>&1 | Out-String | Tee-Object -Variable text | Write-Host
        $script:rc = $LASTEXITCODE
        $script:out = $text
    } finally { foreach ($name in $given.Keys) { Remove-Item "Env:$name" -ErrorAction SilentlyContinue } }
}
function Get-ProviderId { (Select-String -Path (Join-Path $state 'config.toml') -Pattern '^provider_id = "(.*)"').Matches[0].Groups[1].Value }
function Wait-Up([string]$when, [string]$folder = $state) {
    for ($i = 0; $i -lt 30; $i++) {
        & $program --state-dir $folder status | Write-Host
        if ($LASTEXITCODE -eq 0) { return }
        Start-Sleep 1
    }
    Get-Content (Join-Path $state 'iogridd.log') -Tail 30 -ErrorAction SilentlyContinue | Write-Host
    throw "FAIL: the program is not up $when"
}
# As a person does it: the file of the release, in a folder of its own.
function Start-ByHand([string[]]$arguments) {
    Stop-Service iogridd
    $script:hand = Join-Path $work "by hand\$file"
    New-Item -ItemType Directory -Force (Split-Path $hand) | Out-Null
    Copy-Item $Iogridd $hand -Force
    Start-Process $hand -ArgumentList $arguments -WindowStyle Hidden
    Wait-Up 'started by hand'
}
function Get-HandProcess { Get-CimInstance Win32_Process -Filter "Name='$file'" }
function Test-OnlyTheService([string]$when) {
    Same (@(Get-Process iogridd, iogridd-windows-* -ErrorAction SilentlyContinue | ForEach-Object Id) -join ' ') (Get-CimInstance Win32_Service -Filter "Name='iogridd'").ProcessId "running programs $when"
}

if ((Test-Path $program) -or (Test-Path $state)) { throw 'This machine has iogrid already; the test would remove it.' }
New-Item -ItemType Directory -Force $latest | Out-Null
# The installer of this test does not know where the real programs are: nothing answers at port 9.
$real = "'https://releases.iogrid.org'"
$text = [IO.File]::ReadAllText((Join-Path $PSScriptRoot '..\install.ps1'))
if (-not $text.Contains($real)) { throw "FAIL: install.ps1 does not name $real any more; change this test" }
[IO.File]::WriteAllText((Join-Path $work 'www\install'), $text.Replace($real, "'http://127.0.0.1:9'"))
Offer $Iogridd
$env:LISTEN_ADDR = '127.0.0.1:18080'
$env:IOGRID_SERVICE_TOKEN = $serviceToken
$servers = @(
    (Start-Process python -PassThru -WindowStyle Hidden -ArgumentList '-m', 'http.server', '18090', '--bind', '127.0.0.1', '--directory', (Join-Path $work 'www')),
    (Start-Process $ProvidersSvc -PassThru -WindowStyle Hidden)
)
try {
    foreach ($url in "$downloads/install", "$coordinator/readyz") {
        for ($i = 0; ; $i++) {
            try { Invoke-WebRequest -UseBasicParsing $url | Out-Null; break } catch { if ($i -ge 30) { throw }; Start-Sleep 1 }
        }
    }

    Step 'No code and not paired: nothing is installed'
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    if ($out -notmatch 'iogrid\.org/onboard') { throw 'FAIL: it does not say where to get the command' }
    Test-Nothing

    Step 'Not an administrator: the code is on no command line'
    # The real script, which takes itself for one without the rights, and in place of
    # the window that Windows opens a function that looks at what it is told.
    $question = '-not $user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)'
    $text = [IO.File]::ReadAllText((Join-Path $work 'www\install'))
    if (-not $text.Contains($question)) { throw 'FAIL: install.ps1 asks for its rights in another way; change this step' }
    function Start-Process([string]$file, [string]$Verb, [switch]$Wait, [switch]$PassThru, [string[]]$ArgumentList) {
        $script:asked = [Text.Encoding]::Unicode.GetString([Convert]::FromBase64String($ArgumentList[-1]))
        $env:IOGRID_PAIR_CODE = ''
        if ($asked -match "(?m)^(.*ReadAllText\('(.*?)'\).*)$") {
            $first, $note = $Matches[1], $Matches[2]
            $script:readers = Get-Readers $note
            Invoke-Expression $first
            $script:left = Test-Path $note
        }
        $script:given = $env:IOGRID_PAIR_CODE
        [pscustomobject]@{ ExitCode = $ends }
    }
    # What the first window says when the other one has ended with this number.
    function Get-Words([int]$ends) {
        $env:IOGRID_PAIR_CODE = 'the-code-of-this-test'
        try { Invoke-Expression $text.Replace($question, '$true') | Out-Null; '' } catch { "$_" }
    }
    Same ((Get-Words 1) -like 'iogrid was not installed.*') $true 'the words when nothing was installed'
    Same ((Get-Words 4) -like '*the code was not used.*') $true 'the words when only the code was not used'
    Same (Get-Words 0) '' 'the words when all is well'
    # And with which number the other window ends.
    $end = @($asked -split "`n" -like '$ends = 0; try *')[0]
    foreach ($case in @('The program is up to date', 4), @('The program does not come up.', 1)) {
        Invoke-Expression ($end -replace 'try \{ .*? \} catch', "try { throw '$($case[0])' } catch")
        Same $ends $case[1] "the number for '$($case[0])'"
    }
    Remove-Item function:Start-Process, Env:IOGRID_PAIR_CODE
    if ($asked -match 'the-code-of-this-test') { throw 'FAIL: others can read the code in the command line' }
    Same $given 'the-code-of-this-test' 'code in the new window'
    Same $left $false 'the file with the code is still there'
    $me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    Same $readers (@($me, 'S-1-5-18', 'S-1-5-32-544' | Sort-Object -Unique) -join ' ') 'who may read the file'

    Step 'Wrong code: nothing is installed, and it says what the server says'
    Install-With @{ IOGRID_PAIR_CODE = '0123456789abcdef' }
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    if ($out -notmatch 'this code is wrong, was used by another machine or has expired') { throw 'FAIL: it does not say why' }
    Test-Nothing

    Step 'A link where the state folder goes, or in it: no right behind it changes'
    # Everybody may make a folder in ProgramData, and the service may change its own one. All ways are
    # tried before this fails, so that one run says which of them are open. The code is a wrong one.
    $faults = @()
    New-Item -ItemType Directory $victims | Out-Null

    # The state folder itself leads somewhere else.
    $victim = New-Victim 'junction'
    $rights = Get-Rights $victim
    New-Item -ItemType Junction -Path $state -Target $victim | Out-Null
    Install-With @{ IOGRID_PAIR_CODE = '0123456789abcdef' }
    if ($rc -eq 0) { $faults += 'a link as the state folder: it says that all is well' }
    if ((Get-Rights $victim) -ne $rights) { $faults += "a link as the state folder: $rights became $(Get-Rights $victim)" }
    [IO.Directory]::Delete($state)    # the link, and not what it leads to
    Same (Test-Path (Join-Path $victim 'file.txt')) $true 'the file behind the link is there'

    # A folder of somebody else, and one that is as the installer makes it, each with a second name for
    # a file and with a link to a folder. The first one has an identity too.
    foreach ($whose in 'somebody else', 'us') {
        $file1, $folder1 = (New-Victim "file of $whose"), (New-Victim "folder of $whose")
        $rights = "$(Get-Rights $file1) $(Get-Rights $folder1)"
        if ($whose -eq 'us') { New-OurState } else {
            New-Item -ItemType Directory $state | Out-Null
            foreach ($name in 'key.pem', 'cert.pem') { Set-Content (Join-Path $state $name) 'of somebody else' -Encoding ascii }
            & icacls.exe $state /setowner '*S-1-5-32-545' /T /Q | Out-Null
            Same $LASTEXITCODE 0 "the state folder of $whose is made"
        }
        New-Item -ItemType HardLink -Path (Join-Path $state 'notes.txt') -Target (Join-Path $file1 'file.txt') | Out-Null
        New-Item -ItemType Junction -Path (Join-Path $state 'more') -Target $folder1 | Out-Null
        if ("$(Get-Rights $file1) $(Get-Rights $folder1)" -ne $rights) { throw 'FAIL: this test has changed the rights itself' }
        Install-With @{ IOGRID_PAIR_CODE = '0123456789abcdef' }
        if ($rc -eq 0) { $faults += "a state folder of ${whose}: it says that all is well" }
        if ($out -match 'paired already') { $faults += "a state folder of ${whose}: it takes the identity that lies there" }
        $now = "$(Get-Rights $file1) $(Get-Rights $folder1)"
        if ($now -ne $rights) { $faults += "links in a state folder of ${whose}: $rights became $now" }
        if (Test-Path (Join-Path $state 'more')) { [IO.Directory]::Delete((Join-Path $state 'more')) }
        Remove-Item $state -Recurse -Force
    }
    if ($faults) { throw "FAIL: $($faults -join "`n      ")" }
    Test-Nothing

    Step 'The first installation fails: nothing stays, and the code is still good'
    # The server takes its code, but it does not come up. It also says who is here, once with each line
    # of a file.
    $broken = Join-Path $work 'broken.exe'
    $here = Join-Path $work 'here.txt'
    New-Program $broken @"
using System;
using System.Diagnostics;
using System.IO;
class P {
    static int Main(string[] a) {
        if (a.Length == 3 && a[2] == "free" && File.Exists(@"$here")) {
            var here = File.ReadAllLines(@"$here");
            if (here.Length == 0) return 0;
            File.WriteAllText(@"$here", string.Join("\n", here, 1, here.Length - 1));
            Console.WriteLine(here[0]);
            return 5;
        }
        if (a.Length == 0 || (a[0] != "version" && a[0] != "pair")) return 1;
        var p = Process.Start(new ProcessStartInfo(@"$Iogridd", string.Join(" ", a)) { UseShellExecute = false });
        p.WaitForExit();
        return p.ExitCode;
    }
}
"@
    Offer $broken
    $code = Get-Code
    Install-With @{ IOGRID_PAIR_CODE = $code }
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Test-Nothing
    Same (Get-Machines) '' 'machines on the server'

    Step 'The account of the service swaps the state folder for a link while the installer works: nothing is written behind it'
    # Once while the files come into a new folder, and once while the installer goes back. In both cases the
    # new program does not come up. Both are tried before this fails.
    $faults = @()
    New-Item -ItemType Directory $room | Out-Null
    & icacls.exe $room /grant '*S-1-5-19:(OI)(CI)M' /Q | Out-Null
    $attack = Join-Path $victims 'attack.ps1'
    Set-Content $attack -Encoding ascii @'
param([string]$moment, [string]$state, [string]$program, [string]$victim, [string]$out)
$ErrorActionPreference = 'Stop'
# The first link of a process takes longer.
New-Item -ItemType Junction -Path "$out\first" -Target $victim | Out-Null
[IO.Directory]::Delete("$out\first")
Set-Content "$out\said.txt" 'ready'
while (-not $(if ($moment -eq 'new') { (Test-Path "$state.*") -and (Test-Path $state) } else { Test-Path $program })) { }
if ($moment -eq 'back') { Set-Content "$state\config.toml" 'of the attack' }
for ($i = 1; ; $i++) {
    try {
        [IO.Directory]::Move($state, "$out\taken")
        New-Item -ItemType Junction -Path $state -Target $victim | Out-Null
        Add-Content "$out\said.txt" "the link is there after $i tries"
        break
    } catch {
        if ($i -eq 1) { Add-Content "$out\said.txt" "the first try: $_" }
    }
}
'@
    foreach ($moment in 'new', 'back') {
        $victim = New-Victim "swap $moment"
        $place = Join-Path $room $moment
        New-Item -ItemType Directory $place | Out-Null
        if ($moment -eq 'back') { New-OurState } else {
            New-Item -ItemType Directory $state | Out-Null
            foreach ($i in 1..300) { Set-Content (Join-Path $state "$i.txt") 'one of many' -Encoding ascii }
            Set-Content (Join-Path $state 'version.dll') 'of the attack' -Encoding ascii
        }
        foreach ($name in 'config.toml', 'cert.pem', 'key.pem') { Set-Content (Join-Path $state $name) 'of this machine' -Encoding ascii }
        if ($moment -eq 'new') { & icacls.exe $state /setowner '*S-1-5-19' /T /Q | Out-Null }
        Start-As 'LOCALSERVICE' 'powershell.exe' "-NoProfile -ExecutionPolicy Bypass -File `"$attack`" $moment `"$state`" `"$program`" `"$victim`" `"$place`"" (Join-Path $place 'said.txt')
        Install-With
        if ($rc -eq 0) { $faults += "${moment}: it says that all is well" }
        Start-Sleep 2
        Stop-As
        $said = Get-Content (Join-Path $place 'said.txt')
        $said | Write-Host
        if (@($said).Count -lt 2) { $faults += "${moment}: the attack of this test did not try anything" }
        $behind = @(Get-ChildItem $victim -Recurse -Force | ForEach-Object Name | Sort-Object) -join ' '
        if ($behind -ne 'file.txt') { $faults += "${moment}: behind the link there is now $behind" }
        if ((Get-Content (Join-Path $victim 'file.txt')) -ne 'of the system') { $faults += "${moment}: the file behind the link is another one" }
        if ($moment -eq 'back') {
            # The link may come when the installer has ended.
            $now = @((Join-Path $place 'taken'), $state | Where-Object { Test-Path $_ })[0]
            $text = Get-Content (Join-Path $now 'config.toml')
            if ($text -ne 'of this machine') { $faults += "${moment}: the settings from before are not back, but '$text'" }
        }
        Remove-States
    }
    if ($faults) { throw "FAIL: $($faults -join "`n      ")" }
    Test-Nothing
    Offer $Iogridd

    Step 'First installation, with that code, and somebody else has put a state folder there'
    New-Item -ItemType Directory $state | Out-Null
    foreach ($name in 'key.pem', 'cert.pem', 'notes.txt') { Set-Content (Join-Path $state $name) 'of somebody else' -Encoding ascii }
    & icacls.exe $state /setowner '*S-1-5-32-545' /T /Q | Out-Null
    Install-With @{ IOGRID_PAIR_CODE = $code }
    Same $rc 0 'exit code'
    Same (Test-Path (Join-Path $state 'notes.txt')) $false 'the files of somebody else are in the new folder'
    Same (Get-Content (Join-Path (Get-Aside) 'key.pem')) 'of somebody else' 'the file in the folder that was moved away'
    Remove-Item (Get-Aside) -Recurse -Force
    Wait-Up 'after the installation'
    Test-OnlyTheService 'after the installation'
    $id = Get-ProviderId
    $key = (Get-FileHash (Join-Path $state 'key.pem')).Hash
    Same (Get-Machines) $id 'machines on the server'
    Same (Get-CimInstance Win32_Service -Filter "Name='iogridd'").StartName 'NT AUTHORITY\LocalService' 'account of the service'
    Same (Get-Readers (Join-Path $state 'key.pem')) 'S-1-5-18 S-1-5-19 S-1-5-32-544' 'who may read the key'
    Test-TheJob 'after the installation'

    Step 'Restart: up, same identity'
    Restart-Service iogridd
    Wait-Up 'after a restart'
    Same (Get-ProviderId) $id 'provider id'

    Step 'Somebody has opened the files of the program to all, and the new one does not come up: all is as it was'
    # Only the files that are in it: the folder itself looks closed.
    & icacls.exe $folder /grant '*S-1-5-32-545:(OI)(IO)M' /Q | Out-Null
    $theirs = Join-Path $folder 'theirs.txt'
    Set-Content $theirs 'of somebody else' -Encoding ascii
    Offer $broken
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Wait-Up 'after going back'
    Same (Test-Path $theirs) $true 'the file that was there'
    Same (Get-FileHash $program).Hash (Get-FileHash $Iogridd).Hash 'installed program'
    Test-NothingBeside 'after going back'

    Step 'Update without a code: new program in a new folder, same identity'
    $second = Join-Path $work 'second.exe'
    [IO.File]::WriteAllBytes($second, [IO.File]::ReadAllBytes($Iogridd) + [byte]0)
    Offer $second
    Install-With
    Same $rc 0 'exit code'
    Same (Test-Path $theirs) $false 'the file of somebody else is beside the new program'
    $away = @(Get-Item "$folder.*")
    Same $away.Count 1 'program folders that were moved away'
    Same (Test-Path (Join-Path $away[0].FullName 'theirs.txt')) $true 'the file in the folder that was moved away'
    Remove-Item $away[0].FullName -Recurse -Force
    Wait-Up 'after the update'
    Test-TheJob 'after the update'
    Test-OnlyTheService 'after the update'
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'
    Same (Get-FileHash (Join-Path $state 'key.pem')).Hash $key 'key'
    Same (@(Get-Item "$state.*").Count) 0 'state folders that were moved away'

    Step 'Somebody has opened the state folder to all: the same machine, in a new folder'
    Stop-Service iogridd
    & icacls.exe $state /grant '*S-1-5-32-545:(OI)(CI)M' /Q | Out-Null
    Install-With
    Same $rc 0 'exit code'
    Wait-Up 'in the new folder'
    Same (Get-ProviderId) $id 'provider id'
    Same (Get-FileHash (Join-Path $state 'key.pem')).Hash $key 'key'
    foreach ($path in $state, (Join-Path $state 'key.pem')) { Same (Get-Readers $path) 'S-1-5-18 S-1-5-19 S-1-5-32-544' "who may read $path" }
    Remove-Item (Get-Aside) -Recurse -Force

    Step 'The same command once more: the same machine'
    Install-With @{ IOGRID_PAIR_CODE = $code }
    Same $rc 0 'exit code'
    Same (Get-Machines) $id 'machines on the server'

    Step 'A bad code on a paired machine: the update is done, and the end is an error that says so'
    Offer $Iogridd
    Install-With @{ IOGRID_PAIR_CODE = '0123456789abcdef' }
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Test-Said 'the code was not used'
    if ($out -match '\[iogrid\] Done') { throw 'FAIL: it says that all is done' }
    Wait-Up 'after a bad code'
    Same (Get-FileHash $program).Hash (Get-FileHash $Iogridd).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'

    Step 'A code of another account: nothing changes without an explicit word'
    $files = Get-Files
    $process = (Get-CimInstance Win32_Service -Filter "Name='iogridd'").ProcessId
    $code = Get-Code $otherOwner
    Install-With @{ IOGRID_PAIR_CODE = $code }
    if ($rc -eq 0 -or $out -notmatch 'IOGRID_CHANGE_ACCOUNT') { throw 'FAIL: it does not ask' }
    Same (Get-Files) $files 'identity and settings'
    Same (Get-CimInstance Win32_Service -Filter "Name='iogridd'").ProcessId $process 'process of the service'
    Offer $broken
    Install-With @{ IOGRID_PAIR_CODE = $code; IOGRID_CHANGE_ACCOUNT = '1' }
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Same (Get-Files) $files 'identity and settings after going back'
    Same (Get-Machines $otherOwner) '' 'machines of the other account'
    Offer $second
    Install-With @{ IOGRID_PAIR_CODE = $code; IOGRID_CHANGE_ACCOUNT = '1' }
    Same $rc 0 'exit code with the word'
    Wait-Up 'in the other account'
    Same (Get-Machines $otherOwner) (Get-ProviderId) 'machines of the other account'
    Install-With @{ IOGRID_PAIR_CODE = Get-Code; IOGRID_CHANGE_ACCOUNT = '1' }
    Same $rc 0 'exit code of the way back'
    Same (Get-ProviderId) $id 'provider id in the first account'

    Step 'Wrong checksum: refused, the old program stays'
    Offer $Iogridd
    Set-Content (Join-Path $latest "$file.sha256") "$('0' * 64)  $file" -Encoding ascii
    Install-With
    if ($rc -eq 0 -or $out -notmatch 'checksum') { throw 'FAIL: a wrong checksum was accepted' }
    Remove-Item (Join-Path $latest "$file.sha256")
    Install-With
    if ($rc -eq 0) { throw 'FAIL: a missing checksum was accepted' }
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Wait-Up 'after a wrong checksum'

    Step 'New program does not come up: the old one is back, and nobody touched the key'
    $written = (Get-Item (Join-Path $state 'key.pem')).LastWriteTimeUtc.Ticks
    Offer $broken
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Wait-Up 'after going back'
    Test-TheJob 'after going back'
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'
    Same (Get-Item (Join-Path $state 'key.pem')).LastWriteTimeUtc.Ticks $written 'time of the key'

    Test-NothingBeside 'after going back'

    Step 'Somebody works on this computer: nothing changes before his end, or before the owner says so'
    $files = Get-Files
    $process = (Get-CimInstance Win32_Service -Filter "Name='iogridd'").ProcessId
    foreach ($case in @('soon', "from 0 to 9999, not 'soon'."), @('1', 'This has waited for 1 min, and this computer still works')) {
        [IO.File]::WriteAllLines($here, [string[]](@('one app build') * 100))
        Install-With @{ IOGRID_WAIT = $case[0] }
        if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
        Test-Said $case[1]
        Same (Get-CimInstance Win32_Service -Filter "Name='iogridd'").ProcessId $process 'process of the service'
        Same (Get-Files) $files 'identity and settings'
        Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
        Test-NothingBeside 'after a wait for nothing'
    }
    # In both cases it goes on then, with the program that does not come up.
    Install-With @{ IOGRID_WAIT = '0' }
    Test-Said 'This cuts what runs on this computer for customers: one app build.'
    Test-Said 'Going back'
    Wait-Up 'after no wait'
    [IO.File]::WriteAllLines($here, [string[]]('one app build, one phone', 'one app build, one phone', 'one phone'))
    Install-With @{ IOGRID_WAIT = '5' }
    Test-Said 'This computer works for customers right now: one app build, one phone. This waits until nothing of it runs, for up to 5 minutes.'
    Test-Said 'Still running for customers: one phone.'
    Test-Said 'Nothing runs for a customer any more. The installation goes on.'
    Test-Said 'Going back'
    Wait-Up 'after the wait'
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'
    Remove-Item $here

    Step 'Somebody holds the old program open, and the new one does not come up: the old one is back'
    $reader = Join-Path $victims 'reader.ps1'
    $said = Join-Path $room 'reader.txt'
    Set-Content $reader -Encoding ascii @'
param([string]$old, [string]$said)
$ErrorActionPreference = 'Stop'
Set-Content $said 'ready'
while (-not ($found = Get-Item $old -ErrorAction SilentlyContinue)) { }
# Others may read it too, but nobody can give it another name.
$held = [IO.File]::Open($found.FullName, 'Open', 'Read', 'Read')
Add-Content $said 'holds it'
Start-Sleep 600
'@
    Start-As 'LOCALSERVICE' 'powershell.exe' "-NoProfile -ExecutionPolicy Bypass -File `"$reader`" `"$folder.*\iogridd.old.exe`" `"$said`"" $said
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Same (@(Get-Content $said)[-1]) 'holds it' 'what the reader did'
    Wait-Up 'after going back beside a reader'
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'
    Stop-As

    Step 'Another account runs a program with this name: nobody asks it, and it is not started again'
    $stranger = Join-Path $victims 'stranger\iogridd.exe'
    New-Item -ItemType Directory (Split-Path $stranger) | Out-Null
    New-Program $stranger 'class P { static void Main() { System.Threading.Thread.Sleep(-1); } }'
    Start-As 'NETWORKSERVICE' $stranger '--vpn-svc=http://127.0.0.1:9 run'
    function Get-Stranger { Get-CimInstance Win32_Process -Filter "Name='iogridd.exe'" | Where-Object ExecutablePath -eq $stranger }
    for ($i = 0; -not (Get-Stranger); $i++) { if ($i -ge 60) { throw 'FAIL: the program of the other account does not start' }; Start-Sleep 1 }
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    if ($out -notmatch 'Going back') { throw 'FAIL: a program of another account holds the update back' }
    Wait-Up 'after going back'
    Same (@(Get-Stranger).Count) 0 'programs of the other account'
    Stop-As

    Step 'Started by hand, and the new program does not come up: it runs again'
    Start-ByHand 'run'
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Wait-Up 'after going back'
    Same (Get-HandProcess).ExecutablePath $hand 'the program that runs'
    Offer $Iogridd

    Step 'A program that somebody started by hand is replaced'
    Install-With
    Same $rc 0 'exit code'
    Wait-Up 'after a start by hand'
    Test-OnlyTheService 'after a start by hand'
    # Also what the reader has kept there.
    Test-NothingBeside 'after an update'

    Step 'Started by hand with another state folder: the machine stays the same'
    Stop-Service iogridd
    $other = Join-Path $work 'other state'
    Copy-Item $state $other -Recurse
    Remove-Item $state -Recurse -Force
    Start-Process $program -ArgumentList '--state-dir', "`"$other`"", 'run' -WindowStyle Hidden
    Wait-Up 'with another folder' $other
    Install-With @{ IOGRID_PAIR_CODE = Get-Code }
    Same $rc 0 'exit code'
    Wait-Up 'after a start with another folder'
    Test-OnlyTheService 'after a start with another folder'
    Same (Get-ProviderId) $id 'provider id'
    Same (Get-FileHash (Join-Path $state 'key.pem')).Hash $key 'key'

    Step 'A VPN exit that somebody started by hand is not changed'
    Start-ByHand '--vpn-svc', 'http://127.0.0.1:9', 'run'
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Same (@(Get-HandProcess).Count) 1 'programs that run'
    Get-HandProcess | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
    Start-Sleep 2
    Start-Service iogridd
    Wait-Up 'as a service again'

    Step 'A machine that iogrid has suspended: it says so, and does not ask for a new code'
    $code = Get-Code
    Invoke-Rpc 'DeactivateProvider' @{ provider_id = @{ value = $id }; reason = 'test' } | Out-Null
    Install-With @{ IOGRID_PAIR_CODE = $code }
    if ($out -notmatch 'suspended or deactivated by iogrid') { throw 'FAIL: it does not say why' }
    if ($out -match 'new command') { throw 'FAIL: it sends the person for a new command' }

    Step 'Uninstall'
    & $program uninstall
    Same $LASTEXITCODE 0 'exit code'
    for ($i = 0; $i -lt 20 -and (Get-Service iogridd, iogrid-update -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
    if (Get-Service iogridd, iogrid-update -ErrorAction SilentlyContinue) { throw 'FAIL: a service is still there' }
    foreach ($path in $state, $updater, (Join-Path $folder 'update')) { if (Test-Path $path) { throw "FAIL: $path is still there" } }
    Write-Host "`nPASS"
} finally {
    $servers | Stop-Process -Force -ErrorAction SilentlyContinue
    Stop-As
    Remove-Item $work, $victims, $room -Recurse -Force -ErrorAction SilentlyContinue
}
