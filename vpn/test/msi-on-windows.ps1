# The installer of the VPN for Windows, tried on a Windows that is thrown away afterwards, against the live service: without a
# window, by the line for PowerShell, and as a person clicks it. It changes the system and uses less than 100 MB of somebody's
# line at home, so never on a computer that is used.
#
# An administrator with a home folder runs it. Beside this folder lie old and new, which installer/windows/vpn/programs.sh has
# filled with two versions, 0.0.1 and 0.0.2, and from the repository installer and vpn/app/panel/icon.png.
# standin.exe (./test/standin) lies there too: it plays our server for the sign-in, and the VPN goes on with SIGN_IN (helpers.ps1).
# Without SIGN_IN it stays off, and everything else is tried all the same.
# at-the-screen.ps1 is the person at the screen. The pictures come in lines "PICTURE <name> <base64>".
# Each line of a check begins with "ok " or "WRONG ", and the last line is ENDED. Plain ASCII, for Windows PowerShell 5.1.
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'

$here = Split-Path -Parent $PSScriptRoot
if (-not (Test-Path (Join-Path $here 'old\iogrid-vpn.exe'))) { $here = Split-Path -Parent $here }
. (Join-Path $here 'test\helpers.ps1')
. (Join-Path $here 'test\screen.ps1')
$iogrid = Join-Path $env:ProgramFiles 'iogrid'
$old, $newer = "$dir\old\iogrid-vpn-windows-x64.msi", "$dir\new\iogrid-vpn-windows-x64.msi"

function InShell([string[]]$words) {
    $said = & $shell -NoProfile -NonInteractive -ExecutionPolicy Bypass @words 2>&1
    [pscustomobject]@{ code = $LASTEXITCODE; lines = @($said) }
}
# Windows Installer without a window.
function Msi($what, $package, [string[]]$more = @()) {
    Push-Location $dir
    try { & (Join-Path $here 'installer\test\msi.ps1') $what $package -More $more -Good 1603 } catch { "$_" } finally { Pop-Location }
}
function Version_ { if (Test-Path $vpn) { (Get-Item $vpn).VersionInfo.ProductVersion } }
function NothingLeft {
    -not (Service_) -and -not (Test-Path $home_) -and -not (Test-Path 'HKLM:\SOFTWARE\ioGrid VPN') -and -not (Apps).Count -and
    -not (Get-NetAdapter -IncludeHidden -Name 'ioGrid VPN' -ErrorAction SilentlyContinue)
}
$goes = $(if ($env:SIGN_IN) { 'on' } else { 'off' })
# The sign-in goes with the package, so each time it is a new one. Where somebody sits at the screen, nobody signs in for them.
$sits = $false
function On_ {
    if ($goes -eq 'off') { Say 'NOT RUN with the VPN on: SIGN_IN is not set'; return }
    if ($sits) {
        Set-Content "$dir\typed.txt" $email, '123456' -Encoding Ascii
        Show (AtScreen 'person' "`"$vpn`" sign-in < $dir\typed.txt" 60).lines
    } else { Show (Typed $email, '123456') }
    Show (& $vpn on 2>&1)
    Check 'on' (Until 'on' 60)
}
function OldIogrid { New-Item -ItemType Directory -Force $iogrid | Out-Null; Set-Content "$iogrid\iogridd.exe" 'without a version, as it was before it knew the VPN' }
# The program itself knows an ioGrid by its service.
function OldService { OldIogrid; New-Service iogridd -BinaryPathName "`"$iogrid\iogridd.exe`"" -StartupType Manual | Out-Null }
function NoIogrid { & sc.exe delete iogridd | Out-Null; Remove-Item $iogrid -Recurse -ErrorAction SilentlyContinue }
# What a website sees from second to second, one line for each change.
function Watched($what) {
    $file = "$dir\seen.txt"
    Remove-Item $file -ErrorAction SilentlyContinue
    $job = Start-Job -ArgumentList $file -ScriptBlock {
        param($file)
        while ($true) {
            $l = (& curl.exe -s -m 2 https://www.cloudflare.com/cdn-cgi/trace 2>$null) -match '^loc='
            Add-Content $file ('{0:HH:mm:ss.f} {1}' -f (Get-Date), $(if ($l) { "in $("$l".Substring(4))" } else { 'nothing' }))
            Start-Sleep -Milliseconds 100
        }
    }
    Start-Sleep 5
    & $what
    Start-Sleep 5
    Stop-Job $job; Remove-Job $job -Force
    $last = ''
    Show (Get-Content $file | ForEach-Object { $is = $_.Substring(11); if ($is -ne $last) { "a website sees from $_" }; $last = $is })
}

Part 'where'
Say ((Get-CimInstance Win32_OperatingSystem).Caption + ' build ' + [Environment]::OSVersion.Version.Build)
# The machine hands in its text through the local network, which is closed in a network that Windows calls public.
Get-NetConnectionProfile | Set-NetConnectionProfile -NetworkCategory Private
$at = Seen
Check 'there is internet' ($at.ip -ne '')

Part 'the packages'
$tools = "$env:SystemDrive\wix"
New-Item -ItemType Directory $tools | Out-Null
$sdk = "$tools\sdk.zip"
& curl.exe -fsSL --retry 5 -o $sdk https://builds.dotnet.microsoft.com/dotnet/Sdk/8.0.428/dotnet-sdk-8.0.428-win-x64.zip
if ((Get-FileHash $sdk).Hash -ne '3528049a139fa0e336e340c82c1266532f497a4ba439747eca647078691c49c5') { Write-Output 'WRONG the tools did not come'; Write-Output 'ENDED'; return }
New-Item -ItemType Directory "$tools\dotnet" | Out-Null
& tar.exe -xf $sdk -C "$tools\dotnet"; Remove-Item $sdk
foreach ($v in @(@('DOTNET_ROOT', "$tools\dotnet"), @('DOTNET_TOOLS', "$tools\bin"), @('DOTNET_CLI_TELEMETRY_OPTOUT', '1'), @('DOTNET_NOLOGO', '1'), @('PATH', "$tools\dotnet;$env:PATH"))) { [Environment]::SetEnvironmentVariable($v[0], $v[1]) }
Show (& "$tools\dotnet\dotnet.exe" tool install wix --version 4.0.6 --tool-path "$tools\bin" 2>&1)
foreach ($v in @(@('old', '0.0.1', $old), @('new', '0.0.2', $newer))) {
    $r = InShell '-File', "$here\installer\windows\vpn\build.ps1", '-Programs', "$here\$($v[0])", '-Version', $v[1], '-OutDir', "$dir\$($v[0])"
    Check "the package $($v[1])" ($r.code -eq 0 -and (Test-Path $v[2]))
    if ($r.code) { Show $r.lines 60 }
}
if (-not (Test-Path $old) -or -not (Test-Path $newer)) { Write-Output 'ENDED'; return }
Say "LOOK its size: $([int]((Get-Item $newer).Length / 1KB)) KB; signed: $((Get-AuthenticodeSignature $newer).Status)"

Part 'without a window, and the VPN off'
Push-Location $dir
$r = InShell '-File', "$here\installer\test\vpn-msi.ps1", '-Package', $old, '-Newer', $newer, '-Iogridd', "$here\new\iogrid-vpn.exe"
Pop-Location
Show $r.lines 120
Check 'all of that' ($r.code -eq 0)
Check 'and nothing is left' (NothingLeft)

StandIns
AskAt $(if ($env:SIGN_IN) { $real } else { $played })

Part 'the line for PowerShell'
$port = 8765
$from = "http://127.0.0.1:$port"
New-Item -ItemType Directory -Force "$dir\site\latest" | Out-Null
Copy-Item "$here\installer\install-vpn.ps1" "$dir\site\vpn-win"
Set-Content "$dir\site\updated" "Set-Content '$dir\updated.txt' yes" -Encoding Ascii
function Offer($package, $sum = (Get-FileHash $package).Hash.ToLower()) {
    Copy-Item $package "$dir\site\latest\iogrid-vpn-windows-x64.msi"
    Set-Content "$dir\site\latest\iogrid-vpn-windows-x64.msi.sha256" "$sum  iogrid-vpn-windows-x64.msi" -Encoding Ascii
}
# As the website does: everything is "some file" to it.
$site = Start-Job -ArgumentList "$dir\site", "$from/" -ScriptBlock {
    param($root, $at)
    $l = New-Object Net.HttpListener
    $l.Prefixes.Add($at); $l.Start()
    while ($true) {
        $c = $l.GetContext()
        $file = Join-Path $root $c.Request.Url.AbsolutePath.Replace('/', '\')
        if (Test-Path $file -PathType Leaf) {
            $b = [IO.File]::ReadAllBytes($file)
            $c.Response.ContentType = 'application/octet-stream'; $c.Response.ContentLength64 = $b.Length
            $c.Response.OutputStream.Write($b, 0, $b.Length)
        } else { $c.Response.StatusCode = 404 }
        $c.Response.Close()
    }
}
$env:IOGRID_RELEASE_URL = $from
# As a person types it into a window that is open. In the command line of a new process Microsoft Defender calls the same words
# a trojan (Commando.C!ml), not each time, and Windows PowerShell hides that and runs something else.
Set-Content "$dir\line.ps1" "iwr -useb $from/vpn-win | iex" -Encoding Ascii
function Line_ { InShell '-File', "$dir\line.ps1" }
Start-Sleep 3
Offer $old ('0' * 64)
$r = Line_
Check 'a wrong checksum: nothing is installed' ($r.code -ne 0 -and "$($r.lines)" -match 'checksum is wrong' -and (NothingLeft)); Show $r.lines
Offer $old
OldIogrid
$r = Line_
Check 'beside an older ioGrid: "Update ioGrid first"' ($r.code -ne 0 -and "$($r.lines)" -match 'Update ioGrid first' -and (NothingLeft)); Show $r.lines
Remove-Item $iogrid -Recurse
$r = Line_
Check 'it installs' ($r.code -eq 0 -and (Service_).State -eq 'Running' -and (Version_) -eq '0.0.1' -and (State) -eq 'off'); Show $r.lines
Check 'and leaves no file of its own' (-not (Get-ChildItem $env:ProgramFiles | Where-Object { $_.Name -like 'ioGrid VPN.*' }))
On_
$place = (Status).place; $has = (Status).signed_in
Offer $newer
Watched { $r = Line_; Check 'the same line again is the update' ($r.code -eq 0 -and (Version_) -eq '0.0.2'); Show $r.lines }
Check "the VPN is $goes again, at the same place" ((Until $goes 60) -and (Status).place -eq $place)
Check "whoever was signed in still is: $has" ((Status).signed_in -eq $has)
if ($goes -eq 'on') { Check 'a website sees that country' ((Seen).country -eq $place.Substring(0, 2)) }
Watched { Check "taken away while it is $goes" ((Msi /x $newer) -in 0, 3010) }
Check 'the own internet is back' ((Seen).ip -eq $at.ip)
Check 'nothing stays, and no number' (NothingLeft)

Part 'when it fails'
# The package can be told to go on beside an older ioGrid all the same. Then the program itself refuses, after everything is
# there already.
OldService
Check 'a first installation' ((Msi /i $newer 'IOGRIDD_BESIDE_VPN=1') -eq 1603)
Check 'leaves nothing' (NothingLeft)
NoIogrid
Check 'the older one, without that' ((Msi /i $old) -eq 0)
On_
$place = (Status).place
OldService
Watched { Check 'an update' ((Msi /i $newer 'IOGRIDD_BESIDE_VPN=1') -eq 1603) }
Check 'the older one is there again, and its service runs' ((Version_) -eq '0.0.1' -and (Service_).State -eq 'Running')
Check "the VPN is $goes again, at the same place" ((Until $goes 90) -and (Status).place -eq $place)
Check 'its switch can come' ((Test-Path $app) -and (Get-Item $app).VersionInfo.ProductVersion -eq '0.0.1')
NoIogrid
Check 'taken away with its number' ((Msi /x $old 'FORGET=1') -in 0, 3010)
Check 'nothing is left' (NothingLeft)

Part 'a person at the screen'
# Most people are administrators of their own computer. What Windows asks them then is on a screen of its own, which no
# program can click: so here it says yes by itself.
$word = People
Add-LocalGroupMember -SID 'S-1-5-32-544' -Member person
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System' -Name ConsentPromptBehaviorAdmin -Value 0
if (-not (SignIn 'person' $word)) { Write-Output "WRONG nobody could be signed in at the screen: $((& query.exe session 2>&1) -join ' | ')"; Write-Output 'ENDED'; return }
$sits = $true
Start-Sleep 30 # the desktop of a new account
Copy-Item $newer "$dir\warning.msi"
Stage 'msi-warning' 150 "$dir\warning.msi"
Check 'nothing is installed by that' (NothingLeft)
OldIogrid
Stage 'msi-old' 250 $newer
Check 'nothing is installed by that either' (NothingLeft)
Remove-Item $iogrid -Recurse
Offer $newer
Stage 'line' 300
Check 'the line installs, and Windows Installer asks for the permission' ((Version_) -eq '0.0.2')
Check 'taken away' ((Msi /x $newer 'FORGET=1') -in 0, 3010)
Check 'nothing is left of it' (NothingLeft)
Stage 'msi-first' 400 $old
Check 'the older one' ((Version_) -eq '0.0.1')
On_
$place = (Status).place
Stage 'msi-update' 300 $newer
Check "the newer one, and the VPN is $goes again at the same place" ((Version_) -eq '0.0.2' -and (Until $goes 60) -and (Status).place -eq $place)
$keys = Devices $env:IOGRID_VPN_SERVER
Stage 'msi-away' 400 $newer
Check 'nothing is left' (NothingLeft)
Check 'nothing is left in the home of the person' (-not (Test-Path "$env:SystemDrive\Users\person\AppData\Local\ioGrid VPN"))
if ($goes -eq 'on') { Check "nor in the account: $keys, then $(Devices $env:IOGRID_VPN_SERVER)" ((Devices $env:IOGRID_VPN_SERVER) -lt $keys) }
Check 'the older one once more' ((Msi /i $old) -eq 0)
On_
Stage 'line' 300
Check "the line is the update too, and the VPN is $goes" ((Version_) -eq '0.0.2' -and (Until $goes 60))
Check 'taken away' ((Msi /x $newer 'FORGET=1') -in 0, 3010)
Check 'nothing is left of that' (NothingLeft)
Check 'the own internet is back' ((Seen).ip -eq $at.ip)
Stop-Job $site; Remove-Job $site -Force
$kept = @(Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Windows Defender/Operational'; Id = 1006, 1007, 1116, 1117, 1121 } -ErrorAction SilentlyContinue)
Check 'Microsoft Defender has found nothing in all of that' (-not $kept)
Show ($kept | ForEach-Object { "$($_.Id) $(($_.Message -replace '\s+', ' ') -replace '^(.{700}).*', '$1')" })

Part 'pictures'
Pictures
Write-Output 'ENDED'
