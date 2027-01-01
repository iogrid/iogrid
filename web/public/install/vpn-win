# Installs or updates the VPN of ioGrid for this whole computer, Windows 10 and 11:
#
#   iwr -useb https://iogrid.org/install/vpn-win | iex
#
# It gets the same .msi as a person who clicks, compares its checksum and installs it without a question of its own. A VPN
# that is on goes on. Options: IOGRID_VERSION and IOGRID_RELEASE_URL, as for install.ps1.
#
# Plain ASCII and no "exit": the text runs inside the window of a person, in Windows PowerShell 5.1 too.

function Install-IogridVpn {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'    # Windows PowerShell downloads very slowly with it
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    $releases = if ($env:IOGRID_RELEASE_URL) { $env:IOGRID_RELEASE_URL } else { 'https://releases.iogrid.org' }
    $version = if ($env:IOGRID_VERSION) { $env:IOGRID_VERSION } else { 'latest' }
    $programs = if ($env:ProgramW6432) { $env:ProgramW6432 } else { $env:ProgramFiles }
    function Say([string]$text) { Write-Host "[iogrid] $text" }

    if ($version -notmatch '^(latest|v?[0-9][0-9A-Za-z.-]*)$') { throw "IOGRID_VERSION is a version like 0.1.4, not '$version'." }
    # The .msi looks at all of this too, but without a window it can only say a number.
    if ([Environment]::OSVersion.Version.Major -lt 10) { throw 'The VPN needs Windows 10 or 11.' }
    $processor = (Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment').PROCESSOR_ARCHITECTURE
    if ($processor -ne 'AMD64') { throw "The VPN is there for computers with a 64-bit processor of Intel or AMD so far, and this one is $processor." }
    $iogridd = Join-Path $programs 'iogrid\iogridd.exe'
    if ((Test-Path $iogridd) -and -not (Get-Item $iogridd).VersionInfo.ProductName) {
        throw 'Update ioGrid first. The one on this computer is an older version, which would have no internet while the VPN is on: iwr -useb https://iogrid.org/install/win | iex'
    }

    $user = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Say 'Windows asks for your permission now, because all of the internet of this computer goes through the VPN while it is on.'
        $lines = @(Get-ChildItem Env:IOGRID_* | ForEach-Object { "`$env:$($_.Name)='$($_.Value -replace "'", "''")'" })
        $source = if ($PSCommandPath) { "& '$($PSCommandPath -replace "'", "''")'" } else { 'iwr -useb https://iogrid.org/install/vpn-win | iex' }
        $lines += "`$ends = 0; try { $source } catch { Write-Host `$_ -ForegroundColor Red; `$ends = 1 }"
        $lines += "Read-Host 'Press Enter to close this window'; exit `$ends"
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($lines -join "`n"))
        $window = Start-Process powershell.exe -Verb RunAs -Wait -PassThru -ArgumentList '-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $encoded
        if ($window.ExitCode -ne 0) { throw 'The VPN was not installed. The other window said why.' }
        Say 'Done.'
        return
    }

    # Only administrators write here, so nobody puts another file there after its checksum was compared.
    $beside = Join-Path $programs "ioGrid VPN.$([Guid]::NewGuid())"
    New-Item -ItemType Directory $beside | Out-Null
    try {
        $name = 'iogrid-vpn-windows-x64.msi'
        $msi = Join-Path $beside $name
        $release = if ($version -eq 'latest') { 'latest' } else { 'v' + $version.TrimStart('v') }
        $url = "$releases/$release/$name"
        Say "Downloading $url"
        # Three times: "latest" may be replaced while this runs, and for a moment the file and its checksum are not from the
        # same version.
        for ($try = 1; ; $try++) {
            try {
                Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $msi
                Invoke-WebRequest -UseBasicParsing -Uri "$url.sha256" -OutFile "$msi.sha256"
                $want = "$(Get-Content "$msi.sha256" -TotalCount 1)".Split(' ')[0].Trim().ToLower()
                $got = (Get-FileHash -Algorithm SHA256 $msi).Hash.ToLower()
                if ($want -eq $got) { break }
                $problem = "The checksum is wrong: the file has $got, expected was $want."
            } catch {
                $problem = "The download or its checksum failed: $_"
            }
            if ($try -eq 3) { throw "$problem Nothing was changed." }
            Start-Sleep -Seconds 3
        }
        Say 'Installing'
        $log = Join-Path $env:TEMP 'iogrid-vpn-install.log'
        $run = Start-Process msiexec.exe -Wait -PassThru -ArgumentList '/i', "`"$msi`"", '/qn', '/l*v', "`"$log`""
        # 3010 and 1641: a file goes only at the next start of the computer.
        if (0, 3010, 1641 -notcontains $run.ExitCode) {
            throw "Windows Installer has stopped with $($run.ExitCode), and everything is as it was before. What it did is in $log"
        }
    } finally {
        Remove-Item $beside -Recurse -Force -ErrorAction SilentlyContinue
    }
    $state = "$(& (Join-Path $programs 'ioGrid VPN\iogrid-vpn.exe') status)".Trim()
    Say "The VPN is installed. $state"
    Say 'Its sign is beside the clock now, maybe behind the small arrow there. Click it, and there is the switch.'
    Say 'Or in a new window: iogrid-vpn on'
    Say 'Who sees what while it is on: https://iogrid.org/vpn#who-sees-what'
}
Install-IogridVpn
