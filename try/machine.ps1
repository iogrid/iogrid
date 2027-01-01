# One line about the machine itself: its processor, and whether Windows runs on a hypervisor of its own inside the one of Azure.
$ErrorActionPreference = 'SilentlyContinue'
$cpu = Get-ItemProperty 'HKLM:\HARDWARE\DESCRIPTION\System\CentralProcessor\0'
$board = (Get-ItemProperty 'HKLM:\HARDWARE\DESCRIPTION\System\BIOS').BaseBoardVersion
$guard = Get-CimInstance -Namespace root\Microsoft\Windows\DeviceGuard Win32_DeviceGuard
$launch = (bcdedit /enum '{current}' | Select-String 'hypervisorlaunchtype') -replace '\s+', ' '
$own = (Get-Service hvservice, vmcompute, vmms, HvHost | ForEach-Object { "$($_.Name)=$($_.Status)" }) -join ' '
"$($cpu.ProcessorNameString.Trim()) | $($cpu.Identifier -replace 'Intel64 Family|AMD64 Family', 'F') | $board | vbs $($guard.VirtualizationBasedSecurityStatus) | $launch | $own"
