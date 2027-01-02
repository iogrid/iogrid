# What the package of the VPN for Windows does without a word to anybody: it refuses beside an older ioGrid, installs, updates,
# repairs, and goes with and without the number of the computer. An administrator runs it where no ioGrid is. Plain ASCII.
#
# The VPN stays off: on, it would cut this machine off from whoever reads along. vpn/test/msi-on-windows.ps1 has the rest.
#
#   -Package   iogrid-vpn-windows-x64.msi
#   -Newer     the same with a higher version
#   -Iogridd   an iogridd.exe that knows the VPN
param([string]$Package, [string]$Newer, [string]$Iogridd)
$ErrorActionPreference = 'Stop'
$Package, $Newer, $Iogridd = $Package, $Newer, $Iogridd | ForEach-Object { (Resolve-Path $_).Path }
$msi = Join-Path $PSScriptRoot 'msi.ps1'
$own = Join-Path $env:ProgramFiles 'ioGrid VPN'
$data = Join-Path $own 'Data'
$iogrid = Join-Path $env:ProgramFiles 'iogrid'
$run = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run'
if ((Test-Path $own) -or (Test-Path $iogrid)) { throw 'there is something of ioGrid here already' }

$faults = @()
function Check([string]$what, [bool]$is) {
    if ($is) { Write-Host "ok $what" } else { Write-Host "WRONG $what"; $script:faults += $what }
}
# Windows PowerShell gives a single thing without its list, and that has no Count.
function Entry { @(Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*' | Where-Object { $_.PSObject.Properties['DisplayName'] -and $_.DisplayName -eq 'ioGrid VPN' }) }
function Version([string]$file) { $v = (Get-Item $file).VersionInfo; "$($v.ProductMajorPart).$($v.ProductMinorPart).$($v.ProductBuildPart)" }
function Path_ { @([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | Where-Object { $_.TrimEnd('\') -eq $own }).Count }
function Sign_ { [bool](Get-ItemProperty $run).PSObject.Properties['ioGrid VPN'] }
function Number { (Get-Content "$data\state.json" -Raw | ConvertFrom-Json).number }
function Off {
    for ($i = 0; $i -lt 30; $i++) {
        # Windows PowerShell takes what a program says to its second output for an error of its own.
        $ErrorActionPreference = 'Continue'
        $state = (& "$own\iogrid-vpn.exe" status --json 2>$null | Out-String | ConvertFrom-Json).state
        if ($state -eq 'off') { return $true }
        Start-Sleep 1
    }
    Write-Host "the service says '$state'"
    $false
}
# Who can do more there than read.
function Writers([string]$folder) {
    @((Get-Acl $folder).Access | Where-Object { $_.AccessControlType -eq 'Allow' -and ([int]$_.FileSystemRights -band 0x500D0156) } |
        ForEach-Object { $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } | Sort-Object -Unique)
}
function There([string]$when, [string]$version) {
    Check "${when}: the service runs, and the VPN is off" ((Get-Service iogrid-vpn -ErrorAction SilentlyContinue).Status -eq 'Running' -and (Off))
    Check "${when}: one entry in the settings of Windows, with its version" (@(Entry).Count -eq 1 -and @(Entry)[0].DisplayVersion -eq $version)
    Check "${when}: its folder is once in the PATH, and its sign comes at the sign-in" ((Path_) -eq 1 -and (Sign_))
    # The system, administrators, the installer of Windows, and whoever has made a thing what he has made.
    $may = Writers $own | Where-Object { $_ -notin 'S-1-5-18', 'S-1-5-32-544', 'S-1-3-0', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464' }
    Check "${when}: nobody else writes there $may" (-not $may)
    Check "${when}: and the number is for the system alone" (((Get-Acl $data).Access | ForEach-Object { $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } | Sort-Object -Unique) -join ' ' -eq 'S-1-5-18 S-1-5-32-544')
}
function Gone([string]$when, [string[]]$rest) {
    Check "${when}: no service, no entry, no PATH, no sign" (-not (Get-Service iogrid-vpn -ErrorAction SilentlyContinue) -and -not @(Entry).Count -and -not (Path_) -and -not (Sign_) -and -not (Test-Path 'HKLM:\SOFTWARE\ioGrid VPN'))
    Check "${when}: no program of ours runs" (-not (Get-Process iogrid-vpn, iogrid-vpn-app -ErrorAction SilentlyContinue))
    $left = @(if (Test-Path $own) { Get-ChildItem $own -Recurse -Force | ForEach-Object { $_.FullName.Substring($own.Length + 1) } })
    Check "${when}: what is left: '$($left -join ', ')'" (($left -join '|') -eq ($rest -join '|') -and ($rest -or -not (Test-Path $own)))
}
# The version of a package is what it says in the settings of Windows.
function Said([string]$file) {
    $installer = New-Object -ComObject WindowsInstaller.Installer
    $book = $installer.GetType().InvokeMember('OpenDatabase', 'InvokeMethod', $null, $installer, @($file, 0))
    $view = $book.GetType().InvokeMember('OpenView', 'InvokeMethod', $null, $book, @("SELECT ``Value`` FROM ``Property`` WHERE ``Property`` = 'ProductVersion'"))
    $view.GetType().InvokeMember('Execute', 'InvokeMethod', $null, $view, $null) | Out-Null
    $row = $view.GetType().InvokeMember('Fetch', 'InvokeMethod', $null, $view, $null)
    $row.GetType().InvokeMember('StringData', 'GetProperty', $null, $row, @(1))
    $view.GetType().InvokeMember('Close', 'InvokeMethod', $null, $view, $null) | Out-Null
}
$first, $second = $Package, $Newer | ForEach-Object { Said $_ }
Write-Host "version $first, and then $second"

New-Item -ItemType Directory $iogrid | Out-Null
Set-Content "$iogrid\iogridd.exe" 'without a version, as it was before it knew the VPN'
Check 'beside an older ioGrid: refused' ((& $msi /i $Package -Good 1603) -eq 1603)
Gone 'beside an older ioGrid' @()

Copy-Item $Iogridd "$iogrid\iogridd.exe" -Force
Check 'beside one that knows the VPN: installed' ((& $msi /i $Package) -eq 0)
There 'installed' $first
Check 'its programs say their version' ((Version "$own\iogrid-vpn.exe") -eq (Version "$own\iogrid-vpn-app.exe") -and (Version "$own\iogrid-vpn.exe") -ne '0.0.0')
$number = Number

Check 'the newer one over it' ((& $msi /i $Newer) -eq 0)
There 'updated' $second
Check 'updated: the same number' ((Number) -eq $number)
Check 'the older one over the newer one: refused' ((& $msi /i $Package -Good 1603) -eq 1603)
There 'still the newer one' $second

Remove-Item "$own\wintun.dll"
Check 'repaired' ((& $msi /fa $Newer) -eq 0)
There 'repaired' $second
Check 'repaired: what was missing is there, and the same number' ((Test-Path "$own\wintun.dll") -and (Number) -eq $number)

# A month that was paid before there were accounts belongs to the number. Our server would say that there is none, so the
# service does not run while the file says it.
Stop-Service iogrid-vpn
$state = Get-Content "$data\state.json" -Raw | ConvertFrom-Json
$state | Add-Member -Force -NotePropertyName paid -NotePropertyValue '2999-01-01T00:00:00Z'
[IO.File]::WriteAllText("$data\state.json", ($state | ConvertTo-Json -Compress))
Check 'taken away' ((& $msi /x $Newer) -eq 0)
Gone 'taken away while a month is paid' @('Data', 'Data\state.json')
Check 'and installed again' ((& $msi /i $Newer) -eq 0)
There 'installed again' $second
Check 'installed again: the same number' ((Number) -eq $number)
Check 'taken away with the number' ((& $msi /x $Newer -More 'FORGET=1') -eq 0)
Gone 'with the number' @()
Check 'installed where no month is' ((& $msi /i $Newer) -eq 0)
Check 'and taken away' ((& $msi /x $Newer) -eq 0)
Gone 'where no month is' @()

Remove-Item $iogrid -Recurse -Force
if ($faults) { throw "$($faults.Count) wrong: $($faults -join '; ')" }
$global:LASTEXITCODE = 0
