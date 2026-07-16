[CmdletBinding(SupportsShouldProcess = $true, ConfirmImpact = 'High')]
param(
    [Parameter(Mandatory = $true)]
    [string]$DatabaseUrl,
    [Parameter(Mandatory = $true)]
    [string]$AdminDatabaseUrl,
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[A-Za-z_][A-Za-z0-9_$]{0,62}$')]
    [string]$RestoreRole,
    [Parameter(Mandatory = $true)]
    [string]$Destination,
    [string]$TaskName = 'RelayCtl PostgreSQL Backup',
    [datetime]$DailyAt = (Get-Date).Date.AddHours(2),
    [DayOfWeek]$RestoreDrillDay = [DayOfWeek]::Sunday,
    [datetime]$RestoreDrillAt = (Get-Date).Date.AddHours(4),
    [ValidateRange(1, 3650)]
    [int]$RetentionDays = 30,
    [ValidateRange(1, 1000)]
    [int]$MinimumBackups = 7,
    [ValidateRange(1, 3650)]
    [int]$RestoreDrillReportRetentionDays = 90,
    [string]$PostgresBin = '',
    [string]$InstallDirectory = "$env:ProgramData\RelayCtl\backup",
    [switch]$DisableRestoreDrill
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this installer from an elevated PowerShell session.'
}
if ($TaskName.IndexOfAny(@('\', '/')) -ge 0) { throw 'TaskName cannot contain path separators.' }
if ($InstallDirectory.Contains('"') -or $Destination.Contains('"')) { throw 'Paths cannot contain quotation marks.' }

$sourceScripts = @('backup-postgres.ps1', 'restore-postgres.ps1', 'test-restore.ps1')
foreach ($scriptName in $sourceScripts) {
    if (-not (Test-Path -LiteralPath (Join-Path $PSScriptRoot $scriptName) -PathType Leaf)) {
        throw "Missing required script: $scriptName"
    }
}

if (-not $PSCmdlet.ShouldProcess($TaskName, 'install SYSTEM backup and restore-drill scheduled tasks')) {
    return
}

New-Item -ItemType Directory -Path $InstallDirectory -Force | Out-Null
$installRoot = (Resolve-Path -LiteralPath $InstallDirectory).Path
$programDataRoot = [IO.Path]::GetFullPath($env:ProgramData).TrimEnd('\') + '\'
if ($installRoot.TrimEnd('\').Equals($env:ProgramData.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($installRoot + '\').StartsWith($programDataRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "InstallDirectory must be below ProgramData: $installRoot"
}
$aclOutput = & icacls.exe $installRoot '/inheritance:r' '/grant:r' '*S-1-5-18:(OI)(CI)(F)' '*S-1-5-32-544:(OI)(CI)(F)' 2>&1
if ($LASTEXITCODE -ne 0) { throw "Could not restrict scheduled-task configuration ACL: $aclOutput" }
New-Item -ItemType Directory -Path $Destination -Force | Out-Null
$destinationRoot = (Resolve-Path -LiteralPath $Destination).Path
$destinationVolumeRoot = [IO.Path]::GetPathRoot($destinationRoot).TrimEnd('\')
if ($destinationRoot.TrimEnd('\').Equals($destinationVolumeRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Destination must be a dedicated directory, not a filesystem root: $destinationRoot"
}
$destinationAclOutput = & icacls.exe $destinationRoot '/inheritance:r' '/grant:r' '*S-1-5-18:(OI)(CI)(M)' '*S-1-5-32-544:(OI)(CI)(F)' 2>&1
if ($LASTEXITCODE -ne 0) { throw "Could not restrict the backup destination ACL: $destinationAclOutput" }
foreach ($scriptName in $sourceScripts) {
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot $scriptName) -Destination (Join-Path $installRoot $scriptName) -Force
}

$configPath = Join-Path $installRoot 'backup-config.json'
$config = [ordered]@{
    schemaVersion = 1
    databaseUrl = $DatabaseUrl
    adminDatabaseUrl = $AdminDatabaseUrl
    restoreRole = $RestoreRole
    destination = $destinationRoot
    retentionDays = $RetentionDays
    minimumBackups = $MinimumBackups
    compression = 6
    postgresBin = $PostgresBin
}
$null = New-Item -ItemType File -Path $configPath -Force
$configAclOutput = & icacls.exe $configPath '/inheritance:r' '/grant:r' '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' 2>&1
if ($LASTEXITCODE -ne 0) { throw "Could not protect scheduled-task configuration: $configAclOutput" }
[IO.File]::WriteAllText($configPath, ($config | ConvertTo-Json -Depth 3), (New-Object Text.UTF8Encoding($false)))

$powerShellExe = Join-Path $PSHOME 'powershell.exe'
if (-not (Test-Path -LiteralPath $powerShellExe -PathType Leaf)) {
    $powerShellExe = (Get-Command powershell.exe -ErrorAction Stop).Source
}
$backupScript = Join-Path $installRoot 'backup-postgres.ps1'
$backupArguments = '-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + $backupScript + '" -ConfigPath "' + $configPath + '"'
$backupAction = New-ScheduledTaskAction -Execute $powerShellExe -Argument $backupArguments
$backupTrigger = New-ScheduledTaskTrigger -Daily -At $DailyAt
$taskPrincipal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
$taskSettings = New-ScheduledTaskSettingsSet -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Hours 4) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 15)
$backupTask = New-ScheduledTask -Action $backupAction -Trigger $backupTrigger -Principal $taskPrincipal -Settings $taskSettings -Description 'Creates verified RelayCtl PostgreSQL custom archives with SHA-256 manifests and retention.'
Register-ScheduledTask -TaskName $TaskName -InputObject $backupTask -Force | Out-Null

$drillTaskName = $TaskName + ' Restore Drill'
if ($DisableRestoreDrill.IsPresent) {
    Unregister-ScheduledTask -TaskName $drillTaskName -Confirm:$false -ErrorAction SilentlyContinue
}
else {
    $drillScript = Join-Path $installRoot 'test-restore.ps1'
    $drillArguments = '-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + $drillScript + '" -ConfigPath "' + $configPath + '" -ReportRetentionDays ' + $RestoreDrillReportRetentionDays
    $drillAction = New-ScheduledTaskAction -Execute $powerShellExe -Argument $drillArguments
    $drillTrigger = New-ScheduledTaskTrigger -Weekly -WeeksInterval 1 -DaysOfWeek $RestoreDrillDay -At $RestoreDrillAt
    $drillTask = New-ScheduledTask -Action $drillAction -Trigger $drillTrigger -Principal $taskPrincipal -Settings $taskSettings -Description 'Restores the latest RelayCtl backup into a disposable isolated database, validates it, records a report, and removes it.'
    Register-ScheduledTask -TaskName $drillTaskName -InputObject $drillTask -Force | Out-Null
}

Write-Host "Installed scheduled task: $TaskName"
if (-not $DisableRestoreDrill.IsPresent) { Write-Host "Installed scheduled task: $drillTaskName" }
Write-Host "Protected configuration: $configPath"
Write-Warning 'Do not enable APIM_BACKUP_ENABLED for the same database while this Scheduled Task owns automatic backups.'
