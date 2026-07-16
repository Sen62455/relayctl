[CmdletBinding(SupportsShouldProcess = $true, ConfirmImpact = 'High')]
param(
    [string]$InstallDirectory = "$env:ProgramFiles\RelayCtl",
    [string]$DataDirectory = "$env:ProgramData\RelayCtl",
    [switch]$RemoveApplicationFiles
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this uninstaller from an elevated PowerShell session.'
}

if (-not (Test-Path -LiteralPath $InstallDirectory -PathType Container)) {
    Write-Host 'RelayCtl install directory does not exist; nothing to uninstall.'
    return
}

$installRoot = (Resolve-Path -LiteralPath $InstallDirectory).Path
$programFilesRoot = [IO.Path]::GetFullPath($env:ProgramFiles).TrimEnd('\') + '\'
if ($installRoot.TrimEnd('\').Equals($env:ProgramFiles.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($installRoot + '\').StartsWith($programFilesRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to operate outside Program Files: $installRoot"
}

$wrapper = Join-Path $installRoot 'RelayCtlService.exe'
if (Test-Path -LiteralPath $wrapper -PathType Leaf) {
    if ($PSCmdlet.ShouldProcess('RelayCtlService', 'stop and uninstall Windows service')) {
        & $wrapper stop 2>$null | Out-Null
        & $wrapper uninstall 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) {
            throw 'WinSW could not uninstall RelayCtlService.'
        }
    }
}
else {
    Write-Warning "WinSW wrapper not found at $wrapper. Application files were not changed."
}

if ($RemoveApplicationFiles.IsPresent -and $PSCmdlet.ShouldProcess($installRoot, 'remove application files but preserve logs and backups')) {
    @('relayctl.exe', 'RelayCtlService.exe', 'RelayCtlService.xml') | ForEach-Object {
        $path = Join-Path $installRoot $_
        if (Test-Path -LiteralPath $path -PathType Leaf) {
            Remove-Item -LiteralPath $path -Force
        }
    }
    Write-Warning "Logs and backups remain under $DataDirectory and must be reviewed before manual removal."
}
