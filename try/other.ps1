# The control: a package of somebody else, whose program runs as a service too. Put there and taken away as often as ours.
param([int]$Round)
$env:SAYS = "$($Round -le 1)".ToLower()
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\watch.ps1"
New-Item -ItemType Directory -Force logs | Out-Null
$msi = (Get-Item other\*.msi | Select-Object -First 1).FullName
$n = 0
foreach ($pair in 1..5) {
    foreach ($what in '/i', '/x') {
        $n++
        $name = "round $Round no $n $what other"
        Set-Phase $name
        $clock = [Diagnostics.Stopwatch]::StartNew()
        $run = Start-Process msiexec.exe -PassThru -ArgumentList $what, "`"$msi`"", '/qn', '/l*v', "logs\$Round-$n.log"
        $null = $run.Handle
        $ended = $run.WaitForExit(90000)
        Write-Host "$([DateTime]::UtcNow.ToString('HH:mm:ss')) ${name}: $(if ($ended) { "ended with $($run.ExitCode)" } else { 'DID NOT END' }) after $([int]$clock.Elapsed.TotalSeconds) s, service: $((Get-Service windows_exporter -ErrorAction SilentlyContinue).Status)"
        if (-not $ended -or $run.ExitCode) { throw $name }
    }
}
Set-Phase "round $Round is done"
$global:LASTEXITCODE = 0
