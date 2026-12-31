# New versions come by themselves to a Windows computer (docs/adr/0030): the real install.ps1, the
# real program, its job of the system, the real providers-svc with our orders. The same steps as
# updates.sh, which says more about them.
#
# - A version that somebody else has signed does not get in.
# - One that does not start goes, and one that starts and does not answer goes too.
# - All of ours is ended in the middle of the change, as by a power cut: the old version runs
#   again, and the next try brings the new one.
# - The uninstall leaves nothing.
#
#   updates.ps1 -ProvidersSvc <providers-svc.exe> -EdgeGo <edge.exe> -Key <key.pem> -First <iogridd.exe> -Second <iogridd.exe>
#
# The programs are two versions, the second one with a last number that is higher by four. They are
# built for this test with a key of its own, as updates.sh says. The edge is edge.go: without TLS in
# front of our service iogridd says nothing to it. It takes about half an hour.
#
# Run it as administrator and only on a machine that can be thrown away. Git for Windows has the
# bash and the openssl that make a release.
param(
    [Parameter(Mandatory = $true)][string]$ProvidersSvc,
    [Parameter(Mandatory = $true)][string]$EdgeGo,
    [Parameter(Mandatory = $true)][string]$Key,
    [Parameter(Mandatory = $true)][string]$First,
    [Parameter(Mandatory = $true)][string]$Second
)
$ErrorActionPreference = 'Stop'

$folder = Join-Path $env:ProgramFiles 'iogrid'
$program = Join-Path $folder 'iogridd.exe'
$updater = Join-Path $folder 'iogrid-update.exe'
$said = Join-Path $folder 'update\update.json'
$journal = Join-Path $folder 'update\job\journal'
$state = Join-Path $env:ProgramData 'iogrid'
$file = 'iogridd-windows-amd64.exe'
$coordinator = 'http://127.0.0.1:18080'
$tls = 'https://127.0.0.1:18443'
# Where the account of the service may read it.
$ca = Join-Path $env:ProgramData 'iogrid-updates-test.crt'
$downloads = 'http://127.0.0.1:18090'
$serviceToken = 'only-for-this-test'
$owner = '00000000-0000-0000-0000-0000000e2e00'
$work = Join-Path ([IO.Path]::GetTempPath()) "iogrid-updates-$PID"
$www = Join-Path $work 'www'
$bash = Join-Path $env:ProgramFiles 'Git\bin\bash.exe'

function Step([string]$text) { Write-Host "`n=== $(Get-Date -Format HH:mm) $text" }
function Fail([string]$text) {
    foreach ($name in $said, $journal) { Get-Content $name -ErrorAction SilentlyContinue | Write-Host }
    foreach ($log in (Join-Path $folder 'update\update.log'), (Join-Path $state 'iogridd.log')) {
        Write-Host "--- $log"
        Get-Content $log -Tail 40 -ErrorAction SilentlyContinue | Write-Host
    }
    Get-ChildItem $folder -Recurse -ErrorAction SilentlyContinue | Out-String | Write-Host
    Get-CimInstance Win32_Service -Filter "Name LIKE 'iogrid%'" | Format-List Name, State, StartMode, StartName, PathName, ProcessId, ExitCode | Out-String | Write-Host
    throw "FAIL: $text"
}
function Same($got, $want, [string]$what) { if ("$got" -ne "$want") { Fail "${what}: expected '$want', got '$got'" } }
function Slash([string]$path) { $path.Replace('\', '/') }
function Get-Entry([string]$name) { Get-CimInstance Win32_Service -Filter "Name='$name'" }
function Get-ProviderId { (Select-String -Path (Join-Path $state 'config.toml') -Pattern '^provider_id = "(.*)"').Matches[0].Groups[1].Value }
function Invoke-Service([string]$path, $body) {
    $how = @{ Uri = "$coordinator$path"; Headers = @{ Authorization = "Bearer $serviceToken" } }
    if ($body) { $how += @{ Method = 'Post'; ContentType = 'application/json'; Body = ConvertTo-Json $body } }
    Invoke-RestMethod @how
}

# --- the versions

# With our list and our signature. The package for Macs is what providers-svc looks for.
function New-Release([string]$version, [string]$path, [string]$signs) {
    $release = Join-Path $www "v$version"
    New-Item -ItemType Directory -Force $release | Out-Null
    Copy-Item $path (Join-Path $release $file)
    New-Item -ItemType File (Join-Path $release 'iogrid.pkg') | Out-Null
    & $bash -c 'set -euo pipefail; bash "$0" "$1" "$2" >"$2/iogridd.json"; openssl pkeyutl -sign -rawin -inkey "$3" -in "$2/iogridd.json" | base64 -w 0 >"$2/iogridd.json.sig"' `
        (Slash $list) $version (Slash $release) (Slash $signs)
    if ($LASTEXITCODE -ne 0) { throw "the release of $version could not be made" }
}
# A version that is not good: it says and gives what every one does, and then does not run, or runs
# and is not to be heard.
function New-Bad([string]$version, [bool]$starts) {
    $source = Join-Path $work "$version.cs"
    $path = Join-Path $work "$version.exe"
    Set-Content $source @"
using System;
using System.Reflection;
using System.ServiceProcess;
class Bad : ServiceBase {
    static int Main(string[] a) {
        string what = a.Length == 0 ? "" : a[0];
        if (what == "version") { Console.WriteLine("iogridd $version (test)"); return 0; }
        if (what == "update-host") return a.Length == 2 && a[1] == "--can" ? 0 : 1;
        if (what == "installer") {
            using (var to = Console.OpenStandardOutput())
                Assembly.GetExecutingAssembly().GetManifestResourceStream("installer").CopyTo(to);
            return 0;
        }
        if (what == "run" && $($starts.ToString().ToLower())) { ServiceBase.Run(new Bad()); return 0; }
        return 1;
    }
}
"@
    & (Join-Path $env:windir 'Microsoft.NET\Framework64\v4.0.30319\csc.exe') /nologo /reference:System.ServiceProcess.dll `
        "/resource:$(Join-Path $PSScriptRoot '..\install.ps1'),installer" "/out:$path" $source | Write-Host
    if ($LASTEXITCODE -ne 0) { throw "$version could not be built" }
    $path
}

# --- what is looked at

# Until the job says this of that version. Nothing else starts our program meanwhile: the installer
# ends each one that runs.
function Wait-Says([int]$minutes, [string]$version, [string]$word, [string]$when) {
    for ($until = (Get-Date).AddMinutes($minutes); (Get-Date) -lt $until; Start-Sleep 2) {
        $text = try { [IO.File]::ReadAllText($said) } catch { '' }
        if ($text.Contains("`"version`":`"$version`",`"step`":`"$word`"")) {
            Write-Host "$(Get-Date -Format HH:mm) $text"
            return ($text | ConvertFrom-Json).why
        }
    }
    Fail "${when}: the job does not say '$word' of $version"
}
# This version is the program of the service, the service is set as always, and the program is up.
function Wait-Up([string]$version, [string]$when) {
    for ($i = 0; ; $i++) {
        $words = "$(& $program version)"
        & $program status | Write-Host
        $entry = Get-Entry 'iogridd'
        if ($LASTEXITCODE -eq 0 -and $words.StartsWith("iogridd $version ") -and $entry.State -eq 'Running') { break }
        if ($i -ge 40) { Fail "${when}: $version is not up, there is '$words'" }
        Start-Sleep 3
    }
    Same $entry.StartName 'NT AUTHORITY\LocalService' "account of the service $when"
    Same $entry.StartMode 'Auto' "start of the service $when"
    Same $entry.PathName "`"$program`" run" "command of the service $when"
    Same (Get-ProviderId) $id "identity $when"
}
# Nothing is left of a change, and the job is there for the next one.
function Wait-Quiet([string]$when) {
    for ($i = 0; (Test-Path $journal) -or (Get-Entry 'iogrid-update').State -ne 'Running'; $i++) {
        if ($i -ge 60) { Fail "${when}: the job is still at the change, or gone" }
        Start-Sleep 2
    }
    # It is always the program that runs, and not the one of a version that has gone.
    Same (Get-FileHash $updater).Hash (Get-FileHash $program).Hash "program of the job $when"
}
# What we want on this computer. It comes without a word of its owner.
function Send-Order([string]$version) {
    $order = @{ by = $owner; reason = 'a test'; version = $version; what = 'A test.'; way = 'self'; machines = @($id) }
    Invoke-Service '/internal/v1/programs/orders' $order | Out-String | Write-Host
}
# What our service knows of it, and so what its owner reads on his page.
function Wait-Read([string]$word, [string]$version) {
    for ($i = 0; ; $i++) {
        $it = (Invoke-Service "/internal/v1/programs?owner=$owner").machines | Where-Object provider_id -eq $id
        if ($it.state -eq $word -and $it.version -eq $version -and $it.can) { return }
        # It looks once a minute whether the job is there, and speaks to us once a minute.
        if ($i -ge 80) { Fail "we do not read '$word' and $version but: $($it | ConvertTo-Json -Compress)" }
        Start-Sleep 3
    }
}

if ((Test-Path $program) -or (Test-Path $state)) { throw 'This machine has iogrid already; the test would remove it.' }
New-Item -ItemType Directory -Force (Join-Path $www 'latest') | Out-Null
$old = "$(& $First version)".Split(' ')[1]
$new = "$(& $Second version)".Split(' ')[1]
$parts = $old.Split('.')
$foreign, $crashes, $silent, $next = 1..4 | ForEach-Object { "$($parts[0]).$($parts[1]).$([int]$parts[2] + $_)" }
Same $new $next 'the second version'

# The installer of this test does not know where the real programs are: nothing answers at port 9.
$real = "'https://releases.iogrid.org'"
$text = [IO.File]::ReadAllText((Join-Path $PSScriptRoot '..\install.ps1'))
if (-not $text.Contains($real)) { throw "install.ps1 does not name $real any more; change this test" }
[IO.File]::WriteAllText((Join-Path $www 'install'), $text.Replace($real, "'http://127.0.0.1:9'"))
Copy-Item $First (Join-Path $www "latest\$file")
Set-Content (Join-Path $www "latest\$file.sha256") "$((Get-FileHash $First).Hash.ToLower())  $file" -Encoding ascii
# Git may have given it the line ends of Windows, which bash does not read.
$list = Join-Path $work 'list.sh'
[IO.File]::WriteAllText($list, [IO.File]::ReadAllText((Join-Path $PSScriptRoot '..\list.sh')).Replace("`r`n", "`n"))
$otherKey = Join-Path $work 'other.pem'
& $bash -c 'openssl genpkey -algorithm ed25519 -out "$0"' (Slash $otherKey)
New-Release $foreign $Second $otherKey
New-Release $crashes (New-Bad $crashes $false) $Key
New-Release $silent (New-Bad $silent $true) $Key
New-Release $new $Second $Key

Set-Content (Join-Path $work 'tls.conf') "[req]`ndistinguished_name=dn`nprompt=no`n[dn]`nCN=127.0.0.1" -Encoding ascii
& $bash -c 'set -euo pipefail; cd "$0"; export MSYS_NO_PATHCONV=1; tls() { openssl req -x509 -config tls.conf -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 "$@"; }; tls -subj "/CN=of this test" -addext basicConstraints=critical,CA:TRUE -keyout ca.key -out ca.crt; tls -CA ca.crt -CAkey ca.key -addext subjectAltName=IP:127.0.0.1 -addext basicConstraints=critical,CA:FALSE -keyout edge.key -out edge.crt' (Slash $work)
if ($LASTEXITCODE -ne 0) { throw 'the certificate of this test could not be made' }
[IO.File]::WriteAllText($ca, [IO.File]::ReadAllText((Join-Path $work 'ca.crt')))
$env:EDGE_CERT = Join-Path $work 'edge.crt'
$env:EDGE_KEY = Join-Path $work 'edge.key'

$env:LISTEN_ADDR = '127.0.0.1:18080'
$env:IOGRID_SERVICE_TOKEN = $serviceToken
$env:PROGRAM_RELEASES = "$downloads/v"
$servers = @(
    (Start-Process python -PassThru -WindowStyle Hidden -ArgumentList '-m', 'http.server', '18090', '--bind', '127.0.0.1', '--directory', $www),
    (Start-Process $ProvidersSvc -PassThru -WindowStyle Hidden),
    (Start-Process $EdgeGo -PassThru -WindowStyle Hidden -ArgumentList '127.0.0.1:18443', $coordinator, 'http://127.0.0.1:9')
)
try {
    foreach ($url in "$downloads/install", "$coordinator/readyz") {
        for ($i = 0; ; $i++) {
            try { Invoke-WebRequest -UseBasicParsing $url | Out-Null; break } catch { if ($i -ge 30) { throw }; Start-Sleep 1 }
        }
    }
    # Nobody who asks for a computer is let in without its credential.
    $stranger = @{ Uri = "$tls/api/v1/providers/00000000-0000-0000-0000-000000000000/program"; Method = 'Post'; Body = '{}' }
    for ($i = 0; ; $i++) {
        try { $answer = Invoke-WebRequest @stranger -SkipCertificateCheck -SkipHttpErrorCheck; break } catch { if ($i -ge 30) { throw }; Start-Sleep 1 }
    }
    Same $answer.StatusCode 401 'the edge to a stranger'

    Step "A new computer, and the one command: $old"
    $code = (Invoke-Service '/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken' @{ owner_user_id = @{ value = $owner } }).pairingToken
    # In its environment and not in the text of the command, see Install-With in e2e.ps1.
    $given = @{ IOGRID_RELEASE_URL = $downloads; IOGRID_COORDINATOR_URL = $coordinator; IOGRID_PAIR_CODE = $code }
    foreach ($name in $given.Keys) { if (-not $given[$name]) { Fail "$name is empty" }; Set-Item "Env:$name" $given[$name] }
    powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "iwr -useb $downloads/install | iex" | Tee-Object -Variable words | Write-Host
    Same $LASTEXITCODE 0 'exit code of the command'
    foreach ($name in $given.Keys) { Remove-Item "Env:$name" }
    if ("$words" -notmatch 'new versions come by themselves') { Fail 'the installer does not say that new versions come by themselves' }
    $id = Get-ProviderId
    # Where the versions of this test are, for the job.
    New-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Services\iogrid-update' -Name Environment -PropertyType MultiString -Value @(
        "IOGRID_KIT_RELEASES=$downloads"
        "IOGRID_KIT_SERVICE=$coordinator/api/v1/providers/00000000-0000-0000-0000-000000000000/program"
    ) | Out-Null
    # As at every home, iogridd speaks with our service over TLS.
    $config = Join-Path $state 'config.toml'
    $text = [IO.File]::ReadAllText($config)
    if (-not $text.Contains($coordinator)) { Fail "$config does not say $coordinator" }
    [IO.File]::WriteAllText($config, $text.Replace($coordinator, $tls))
    New-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Services\iogridd' -Name Environment -PropertyType MultiString -Value "IOGRID_TEST_CA=$ca" | Out-Null
    Restart-Service iogrid-update, iogridd
    Wait-Up $old 'after the installation'
    Wait-Quiet 'after the installation'
    Wait-Read 'current' $old

    Step 'Nobody but the account of the service can make the pipe that the job asks'
    # Microsoft describes this rule of Windows nowhere.
    $pipe = 'ProtectedPrefix\LocalService\iogridd-'
    $listens = [IO.Directory]::GetFiles('\\.\pipe\') | Where-Object { $_.EndsWith("\$pipe$((Get-Entry 'iogridd').ProcessId)") }
    Same (@($listens).Count) 1 'pipes of iogridd'
    $can = $true
    try { (New-Object IO.Pipes.NamedPipeServerStream "${pipe}1").Dispose() } catch { Write-Host "$_"; $can = $false }
    Same $can $false 'an administrator can make one'

    Step "Somebody else has signed ${foreign}: it does not get in"
    $process = (Get-Entry 'iogridd').ProcessId
    Send-Order $foreign
    Same (Wait-Says 10 $foreign 'refused' 'signed by somebody else') 'its list is not signed by us' 'the reason'
    Same (Get-Entry 'iogridd').ProcessId $process 'process of the service'
    Wait-Read 'failed' $old

    Step "$crashes does not start: the old one is back"
    Send-Order $crashes
    $why = Wait-Says 15 $crashes 'failed' 'a version that does not start'
    if ($why -notmatch 'does not come up') { Fail "it gives another reason: $why" }
    Wait-Up $old 'after a version that does not start'
    Wait-Quiet 'after a version that does not start'
    Wait-Read 'failed' $old

    Step "$silent runs and does not answer, and the service is not as it was: the old one is back"
    Send-Order $silent
    Wait-Says 15 $silent 'installing' 'a version that does not answer' | Out-Null
    for ($i = 0; "$(Get-Content $journal -ErrorAction SilentlyContinue)" -notmatch '"in_place":true'; $i++) {
        if ($i -ge 300) { Fail 'the version that does not answer is not in its place' }
        Start-Sleep 1
    }
    Same (Get-Entry 'iogridd').State 'Running' 'the version that does not answer'
    & sc.exe config iogridd start= demand | Out-Null
    Wait-Says 25 $silent 'failed' 'a version that does not answer' | Out-Null
    Wait-Up $old 'after a version that does not answer'
    Wait-Quiet 'after a version that does not answer'
    Wait-Read 'failed' $old

    Step "All of ours is ended while $new is put in, as by a power cut"
    $before = (Get-Item $program).LastWriteTimeUtc
    Send-Order $new
    for ($i = 0; ; $i++) {
        $now = (Get-Item $program -ErrorAction SilentlyContinue).LastWriteTimeUtc
        if ($now -and $now -ne $before -and (Test-Path $journal)) { break }
        if ($i -ge 9000) { Fail "the change to $new does not begin" }
        Start-Sleep -Milliseconds 100
    }
    Stop-Process -Name iogrid-update -Force
    Stop-Process -Name iogridd -Force -ErrorAction SilentlyContinue
    Write-Host "ended, the journal says $(Get-Content $journal)"
    Start-Sleep 3
    if (Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | Where-Object CommandLine -match 'ReadAllText.* -Update ') { Fail 'the installer goes on without the job' }
    $why = Wait-Says 20 $new 'later' 'after the cut'
    if ($why -notmatch 'went off in the middle') { Fail "it gives another reason: $why" }
    Wait-Up $old 'after the cut'
    Wait-Quiet 'after the cut'

    Step "The next try: $new"
    # Somebody without any rights runs a program of his own that has the name of ours.
    $theirs = Join-Path $work 'of somebody else\iogridd.exe'
    New-Item -ItemType Directory (Split-Path $theirs) | Out-Null
    Set-Content (Join-Path $work 'theirs.cs') 'class P { static void Main() { System.Threading.Thread.Sleep(-1); } }' -Encoding ascii
    & (Join-Path $env:windir 'Microsoft.NET\Framework64\v4.0.30319\csc.exe') /nologo "/out:$theirs" (Join-Path $work 'theirs.cs') | Write-Host
    if ($LASTEXITCODE -ne 0) { throw 'the program of somebody else could not be built' }
    $other = Start-Process $theirs -PassThru -WindowStyle Hidden
    # It waits ten minutes before that.
    (Get-Item $said).LastWriteTime = (Get-Date).AddHours(-1)
    Wait-Says 25 $new 'done' 'the second try' | Out-Null
    Same $other.HasExited $false 'the program of somebody else was ended'
    Stop-Process $other -Force
    # Also the try that was cut off has left something there.
    Same (@(Get-Item "$folder.*") -join ' ') '' 'folders beside the program'
    Wait-Up $new 'after the second try'
    Wait-Quiet 'after the second try'
    Wait-Read 'current' $new
    # The new version does the job, and nothing of the old one is left in the folder.
    $usual = 'iogridd.exe', 'iogrid-update.exe', 'update.json', 'update.log'
    for ($i = 0; ; $i++) {
        $takes = Select-String -Path (Join-Path $folder 'update\update.log') -SimpleMatch "$new looks for new versions" -Quiet
        $left = Get-ChildItem $folder -Recurse -File | Where-Object Name -notin $usual
        if ($takes -and -not $left) { break }
        if ($i -ge 40) { Fail "the old version does the job still, or something is left: $left" }
        Start-Sleep 3
    }

    Step 'Uninstall'
    & $program uninstall
    Same $LASTEXITCODE 0 'exit code'
    for ($i = 0; $i -lt 20 -and (Get-Service iogridd, iogrid-update -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
    foreach ($name in 'iogridd', 'iogrid-update') { if (Get-Entry $name) { Fail "the service $name is still there" } }
    foreach ($path in $updater, (Join-Path $folder 'update'), $state) { if (Test-Path $path) { Fail "$path is still there" } }
    Write-Host "`nPASS"
} finally {
    $servers | Stop-Process -Force -ErrorAction SilentlyContinue
    Remove-Item $work, $ca -Recurse -Force -ErrorAction SilentlyContinue
}
