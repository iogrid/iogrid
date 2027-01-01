# For e2e.ps1 and updates.ps1: runs the installer as a person does, in Windows PowerShell.
# $script:rc is not 0 if it stopped with an error, $script:out is what it said, and $script:line
# is its command line as Windows gives it.
#
# When Windows refuses a start, PowerShell 7 tries it a second time, with the path of the program as the
# first argument (FindExecutable in its NativeCommandProcessor.cs). Windows PowerShell then takes the whole
# line from that path on for its command, and without the quotes. So this command means the same in both
# cases: the first statement is one that may run in another Windows PowerShell, and the second one has
# no quotes and no variables. The options are in the environment.
function Install-With([hashtable]$options = @{}) {
    $given = @{ IOGRID_RELEASE_URL = $downloads; IOGRID_COORDINATOR_URL = $coordinator } + $options
    foreach ($name in $given.Keys) { if (-not $given[$name]) { throw "FAIL: $name is empty" } }
    try {
        foreach ($name in $given.Keys) { Set-Item "Env:$name" $given[$name] }
        $said = @(powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "[Environment]::CommandLine; iwr -useb $downloads/install | iex" 2>&1)
        $script:rc = $LASTEXITCODE
    } finally { foreach ($name in $given.Keys) { Remove-Item "Env:$name" -ErrorAction SilentlyContinue } }
    $script:line = "$($said | Select-Object -First 1)"
    $script:out = $said | Select-Object -Skip 1 | Out-String
    Write-Host $out
}
