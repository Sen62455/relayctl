[CmdletBinding(SupportsShouldProcess = $true, ConfirmImpact = 'High')]
param(
    [string]$InstallDirectory = "$env:ProgramFiles\RelayCtl"
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this command from an elevated PowerShell session.'
}

$installRoot = (Resolve-Path -LiteralPath $InstallDirectory).Path
$programFilesRoot = [IO.Path]::GetFullPath($env:ProgramFiles).TrimEnd('\') + '\'
if ($installRoot.TrimEnd('\').Equals($env:ProgramFiles.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($installRoot + '\').StartsWith($programFilesRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to edit a service configuration outside Program Files: $installRoot"
}
$configPath = Join-Path $installRoot 'RelayCtlService.xml'
$wrapperPath = Join-Path $installRoot 'RelayCtlService.exe'
if (-not (Test-Path -LiteralPath $configPath -PathType Leaf) -or -not (Test-Path -LiteralPath $wrapperPath -PathType Leaf)) {
    throw 'RelayCtlService.xml or RelayCtlService.exe is missing.'
}
if (-not $PSCmdlet.ShouldProcess('RelayCtlService', 'remove bootstrap credentials from service configuration and restart')) {
    return
}

[xml]$xml = Get-Content -Raw -LiteralPath $configPath
$matched = 0
foreach ($environmentEntry in @($xml.service.env)) {
    if ($environmentEntry.name -eq 'APIM_BOOTSTRAP_ADMIN_USERNAME' -or $environmentEntry.name -eq 'APIM_BOOTSTRAP_ADMIN_PASSWORD') {
        $environmentEntry.value = ''
        $matched++
    }
}
if ($matched -ne 2) {
    throw 'The WinSW configuration does not contain both bootstrap credential entries.'
}

$temporaryPath = $configPath + '.new'
$null = New-Item -ItemType File -Path $temporaryPath -Force
$aclOutput = & icacls.exe $temporaryPath '/inheritance:r' '/grant:r' '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' '*S-1-5-19:(RX)' 2>&1
if ($LASTEXITCODE -ne 0) {
    Remove-Item -LiteralPath $temporaryPath -Force
    throw "Could not protect the temporary service configuration: $aclOutput"
}
$settings = New-Object Xml.XmlWriterSettings
$settings.Encoding = New-Object Text.UTF8Encoding($false)
$settings.Indent = $true
$writer = [Xml.XmlWriter]::Create($temporaryPath, $settings)
try { $xml.Save($writer) } finally { $writer.Dispose() }

Move-Item -LiteralPath $temporaryPath -Destination $configPath -Force
& $wrapperPath restart 2>&1 | Out-Host
if ($LASTEXITCODE -ne 0) { throw 'WinSW could not restart RelayCtlService.' }
Write-Host 'Bootstrap credentials were removed from RelayCtlService.xml.'
