# The whole way on Windows: the real install.ps1 through "iwr | iex", the real
# program, the real providers-svc, a code from it, the Windows service. The same
# steps as e2e.sh, which says more about them.
#
#   e2e.ps1 -Iogridd <iogridd.exe> -ProvidersSvc <providers-svc.exe>
#
# Run it as administrator and only on a machine that can be thrown away.
param(
    [Parameter(Mandatory = $true)][string]$Iogridd,
    [Parameter(Mandatory = $true)][string]$ProvidersSvc
)
$ErrorActionPreference = 'Stop'

$program = Join-Path $env:ProgramFiles 'iogrid\iogridd.exe'
$state = Join-Path $env:ProgramData 'iogrid'
$file = 'iogridd-windows-amd64.exe'
$coordinator = 'http://127.0.0.1:18080'
$downloads = 'http://127.0.0.1:18090'
$serviceToken = 'only-for-this-test'
$owner = '00000000-0000-0000-0000-0000000e2e00'
$work = Join-Path ([IO.Path]::GetTempPath()) "iogrid-e2e-$PID"
$latest = Join-Path $work 'www\latest'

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
function Get-Code { (Invoke-Rpc 'IssuePairingToken' @{ owner_user_id = @{ value = $owner } }).pairingToken }
# Runs the installer as a person does, in Windows PowerShell. $script:rc is not 0
# if it stopped with an error.
function Install-With([hashtable]$options = @{}) {
    $lines = @("`$env:IOGRID_RELEASE_URL='$downloads'", "`$env:IOGRID_COORDINATOR_URL='$coordinator'")
    foreach ($name in $options.Keys) { $lines += "`$env:$name='$($options[$name])'" }
    $lines += "iwr -useb $downloads/install | iex"
    powershell.exe -NoProfile -ExecutionPolicy Bypass -Command ($lines -join '; ') 2>&1 | Out-String | Tee-Object -Variable text | Write-Host
    $script:rc = $LASTEXITCODE
    $script:out = $text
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
Copy-Item (Join-Path $PSScriptRoot '..\install.ps1') (Join-Path $work 'www\install')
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
    if ((Test-Path $program) -or (Test-Path $state)) { throw 'FAIL: something was installed' }

    Step 'Wrong code: no program, no service'
    Install-With @{ IOGRID_PAIR_CODE = '0123456789abcdef' }
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    if ((Test-Path $program) -or (Test-Path $state) -or (Get-Service iogridd -ErrorAction SilentlyContinue)) { throw 'FAIL: something was installed' }

    Step 'The first installation fails after the pairing: only the identity stays'
    # It pairs, but it does not come up.
    $broken = Join-Path $work 'broken.exe'
    $source = Join-Path $work 'broken.cs'
    Set-Content $source @"
using System.Diagnostics;
class P {
    static int Main(string[] a) {
        if (a.Length == 0 || (a[0] != "version" && a[0] != "pair")) return 1;
        var p = Process.Start(new ProcessStartInfo(@"$Iogridd", string.Join(" ", a)) { UseShellExecute = false });
        p.WaitForExit();
        return p.ExitCode;
    }
}
"@
    & (Join-Path $env:windir 'Microsoft.NET\Framework64\v4.0.30319\csc.exe') /nologo "/out:$broken" $source
    Offer $broken
    Install-With @{ IOGRID_PAIR_CODE = Get-Code }
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    if ((Test-Path $program) -or (Get-Service iogridd -ErrorAction SilentlyContinue)) { throw 'FAIL: something was installed' }
    if (-not (Test-Path (Join-Path $state 'key.pem'))) { throw 'FAIL: the code is used up, and the identity is gone' }
    if ($out -notmatch 'code was accepted') { throw 'FAIL: it does not say how to go on' }
    Offer $Iogridd
    Install-With
    Same $rc 0 'exit code of the second try'
    Wait-Up 'after the second try'
    & $program uninstall
    for ($i = 0; $i -lt 20 -and (Get-Process iogridd -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
    Remove-Item $program

    Step 'First installation'
    $code = Get-Code
    Install-With @{ IOGRID_PAIR_CODE = $code }
    Same $rc 0 'exit code'
    Wait-Up 'after the installation'
    Test-OnlyTheService 'after the installation'
    $id = Get-ProviderId
    $key = (Get-FileHash (Join-Path $state 'key.pem')).Hash
    $listed = (Invoke-Rpc 'ListProviders' @{ owner_user_id = @{ value = $owner } }).providers.id.value
    if ($listed -notcontains $id) { throw 'FAIL: the machine is not in the list of its owner' }
    Same (Get-CimInstance Win32_Service -Filter "Name='iogridd'").StartName 'NT AUTHORITY\LocalService' 'account of the service'
    $readers = (Get-Acl (Join-Path $state 'key.pem')).Access | ForEach-Object { $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } | Sort-Object -Unique
    Same ($readers -join ' ') 'S-1-5-18 S-1-5-19 S-1-5-32-544' 'who may read the key'

    Step 'Restart: up, same identity'
    Restart-Service iogridd
    Wait-Up 'after a restart'
    Same (Get-ProviderId) $id 'provider id'

    Step 'Update without a code: new program, same identity'
    $second = Join-Path $work 'second.exe'
    [IO.File]::WriteAllBytes($second, [IO.File]::ReadAllBytes($Iogridd) + [byte]0)
    Offer $second
    Install-With
    Same $rc 0 'exit code'
    Wait-Up 'after the update'
    Test-OnlyTheService 'after the update'
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'
    Same (Get-FileHash (Join-Path $state 'key.pem')).Hash $key 'key'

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

    Step 'New program does not come up: the old one is back'
    Offer $broken
    Install-With
    if ($rc -eq 0) { throw 'FAIL: it says that all is well' }
    Wait-Up 'after going back'
    Same (Get-FileHash $program).Hash (Get-FileHash $second).Hash 'installed program'
    Same (Get-ProviderId) $id 'provider id'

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

    Step 'Uninstall'
    & $program uninstall
    Same $LASTEXITCODE 0 'exit code'
    for ($i = 0; $i -lt 20 -and (Get-Service iogridd -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
    if (Get-Service iogridd -ErrorAction SilentlyContinue) { throw 'FAIL: the service is still there' }
    if (Test-Path $state) { throw "FAIL: $state is still there" }
    Write-Host "`nPASS"
} finally {
    $servers | Stop-Process -Force -ErrorAction SilentlyContinue
    Remove-Item $work -Recurse -Force -ErrorAction SilentlyContinue
}
