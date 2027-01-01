# What both packages for Windows need (build.ps1, vpn/build.ps1): WiX, and the signature. Windows PowerShell 5.1 can read it.

# WiX 4.0.x is the last line that is free without a yearly fee. GitHub's machines have a newer one on the PATH, which asks for
# that fee and stops, so ours is called by its full path.
$wixVersion = '4.0.6'
$wixExtensions = "WixToolset.UI.wixext/$wixVersion", "WixToolset.Util.wixext/$wixVersion"

# Builds $msi from the .wxs files in $folder. What they name lies there too.
function Build-Package([string]$folder, [string[]]$sources, [string]$arch, [hashtable]$values, [string]$msi) {
    $tools = if ($env:DOTNET_TOOLS) { $env:DOTNET_TOOLS } else { Join-Path $env:USERPROFILE '.dotnet\tools' }
    $wix = Join-Path $tools 'wix.exe'
    if (-not (Test-Path $wix)) { throw "There is no $wix. To get it: dotnet tool install --global wix --version $wixVersion" }
    foreach ($extension in $wixExtensions) { & $wix extension add -g $extension | Out-Host }    # a second time does nothing
    $words = @('build') + $sources + @('-arch', $arch, '-out', $msi)
    foreach ($extension in $wixExtensions) { $words += '-ext', $extension }
    foreach ($name in $values.Keys) { $words += '-d', "$name=$($values[$name])" }
    Push-Location $folder
    try { & $wix @words | Out-Host } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { throw "wix build ended with $LASTEXITCODE" }
    Write-Host "Built: $msi"
}

# Signs the files when the certificate is there: $env:WINDOWS_CERT_PFX_BASE64 and $env:WINDOWS_CERT_PASSWORD, secrets of the
# repository. Without them, as in a pull request, they stay unsigned.
function Add-Signature([string[]]$files) {
    if (-not $env:WINDOWS_CERT_PFX_BASE64 -or -not $env:WINDOWS_CERT_PASSWORD) {
        Write-Host "Not signed, because WINDOWS_CERT_PFX_BASE64 is not set: $files"
        return
    }
    $pfx = Join-Path $env:TEMP "iogrid-$([Guid]::NewGuid()).pfx"
    [IO.File]::WriteAllBytes($pfx, [Convert]::FromBase64String($env:WINDOWS_CERT_PFX_BASE64))
    try {
        & signtool sign /fd SHA256 /f $pfx /p $env:WINDOWS_CERT_PASSWORD /tr http://timestamp.digicert.com /td SHA256 $files | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'signtool failed' }
    } finally {
        Remove-Item -Force $pfx -ErrorAction SilentlyContinue
    }
}
