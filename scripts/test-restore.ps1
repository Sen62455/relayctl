[CmdletBinding()]
param(
    [string]$BackupPath,
    [string]$AdminDatabaseUrl,
    [string]$ApplicationDatabaseUrl,
    [string]$RestoreRole,
    [string]$PostgresBin,
    [string]$ConfigPath,
    [ValidateRange(1, 3650)]
    [int]$ReportRetentionDays = 90
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Resolve-PgTool([string]$Name, [string]$BinDirectory) {
    if (-not [string]::IsNullOrWhiteSpace($BinDirectory)) {
        $candidate = Join-Path $BinDirectory ($Name + '.exe')
        if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) { $candidate = Join-Path $BinDirectory $Name }
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { return (Resolve-Path -LiteralPath $candidate).Path }
        throw "PostgreSQL tool not found: $candidate"
    }
    $command = Get-Command ($Name + '.exe') -ErrorAction SilentlyContinue
    if (-not $command) { $command = Get-Command $Name -ErrorAction SilentlyContinue }
    if ($command) { return $command.Source }
    throw "Could not locate $Name. Add the PostgreSQL bin directory to PATH or pass -PostgresBin."
}

function Set-DatabaseName([string]$DatabaseUrl, [string]$DatabaseName) {
    if ($DatabaseUrl -notmatch '^postgres(ql)?://') { throw 'AdminDatabaseUrl must be a postgresql:// connection URI.' }
    $builder = New-Object UriBuilder($DatabaseUrl)
    $builder.Path = '/' + $DatabaseName
    return $builder.Uri.AbsoluteUri
}

function Protect-OperationalMessage([string]$Message) {
    if ([string]::IsNullOrWhiteSpace($Message)) { return 'operation failed' }
    $safe = [regex]::Replace($Message, '(?i)postgres(?:ql)?://[^\s''"]+', 'postgresql://[REDACTED]')
    $safe = [regex]::Replace($safe, '(?i)(password\s*=\s*)[^\s;]+', '$1[REDACTED]')
    if ($safe.Length -gt 1000) { $safe = $safe.Substring(0, 1000) }
    return $safe
}

function Invoke-MaintenanceStatement([string]$PsqlPath, [string]$ConnectionUrl, [string]$Sql, [hashtable]$Variables) {
    if ([string]::IsNullOrWhiteSpace($PsqlPath) -or [string]::IsNullOrWhiteSpace($ConnectionUrl)) { return $false }
    $arguments = @('--no-psqlrc', '--quiet', '--set=ON_ERROR_STOP=1', "--dbname=$ConnectionUrl")
    foreach ($name in $Variables.Keys) { $arguments += "--variable=$name=$($Variables[$name])" }
    $null = $Sql | & $PsqlPath @arguments 2>$null
    return ($LASTEXITCODE -eq 0)
}

function Get-ConfigValue($Config, [string]$Name) {
    if (-not $Config) { return $null }
    $property = $Config.PSObject.Properties[$Name]
    if ($property) { return $property.Value }
    return $null
}

$config = $null
if (-not [string]::IsNullOrWhiteSpace($ConfigPath)) {
    $ConfigPath = (Resolve-Path -LiteralPath $ConfigPath).Path
    $config = Get-Content -Raw -LiteralPath $ConfigPath | ConvertFrom-Json
}
if ([string]::IsNullOrWhiteSpace($PostgresBin) -and (Get-ConfigValue $config 'postgresBin')) { $PostgresBin = [string](Get-ConfigValue $config 'postgresBin') }
if ([string]::IsNullOrWhiteSpace($AdminDatabaseUrl)) {
    if (Get-ConfigValue $config 'adminDatabaseUrl') { $AdminDatabaseUrl = [string](Get-ConfigValue $config 'adminDatabaseUrl') }
    elseif (Get-ConfigValue $config 'databaseUrl') { $AdminDatabaseUrl = Set-DatabaseName ([string](Get-ConfigValue $config 'databaseUrl')) 'postgres' }
}
if ([string]::IsNullOrWhiteSpace($ApplicationDatabaseUrl) -and (Get-ConfigValue $config 'databaseUrl')) {
    $ApplicationDatabaseUrl = [string](Get-ConfigValue $config 'databaseUrl')
}
if ([string]::IsNullOrWhiteSpace($BackupPath)) {
    if (-not (Get-ConfigValue $config 'destination')) { throw 'BackupPath or a ConfigPath with destination is required.' }
    $latestManifest = Get-ChildItem -LiteralPath ([string](Get-ConfigValue $config 'destination')) -Filter 'relayctl-*.manifest.json' -File |
        Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
    if (-not $latestManifest) { throw 'No RelayCtl backup manifest was found for the restore drill.' }
    $latest = Get-Content -Raw -LiteralPath $latestManifest.FullName | ConvertFrom-Json
    $BackupPath = Join-Path ([string](Get-ConfigValue $config 'destination')) ([string]$latest.archiveFile)
}
if ([string]::IsNullOrWhiteSpace($AdminDatabaseUrl)) { throw 'AdminDatabaseUrl is required directly or through ConfigPath.' }
if ([string]::IsNullOrWhiteSpace($ApplicationDatabaseUrl)) { throw 'ApplicationDatabaseUrl is required directly or through ConfigPath.' }

$resolvedBackupPath = (Resolve-Path -LiteralPath $BackupPath).Path
$manifestPath = $resolvedBackupPath.Substring(0, $resolvedBackupPath.Length - 5) + '.manifest.json'
$manifest = Get-Content -Raw -LiteralPath (Resolve-Path -LiteralPath $manifestPath).Path | ConvertFrom-Json
if ([string]::IsNullOrWhiteSpace($RestoreRole)) {
    if (Get-ConfigValue $config 'restoreRole') { $RestoreRole = [string](Get-ConfigValue $config 'restoreRole') }
    elseif ($manifest.PSObject.Properties['restoreRole']) { $RestoreRole = [string]$manifest.restoreRole }
}
if ([string]::IsNullOrWhiteSpace($RestoreRole) -or $RestoreRole -notmatch '^[A-Za-z_][A-Za-z0-9_$]{0,62}$') {
    throw 'RestoreRole is required and must be a simple PostgreSQL role name.'
}
$historyDatabaseUrl = $null
if (-not [string]::IsNullOrWhiteSpace($ApplicationDatabaseUrl)) {
    $historyDatabaseUrl = $ApplicationDatabaseUrl
}
elseif ([string]$manifest.databaseName -match '^[A-Za-z0-9_-]{1,63}$') {
    $historyDatabaseUrl = Set-DatabaseName $AdminDatabaseUrl ([string]$manifest.databaseName)
}
$backupRoot = Split-Path -Parent $resolvedBackupPath
$reportRoot = Join-Path $backupRoot 'restore-drills'
New-Item -ItemType Directory -Path $reportRoot -Force | Out-Null
$targetDatabase = 'relayctl_restore_drill_' + [DateTime]::UtcNow.ToString('yyyyMMddHHmmss') + '_' + ([Guid]::NewGuid().ToString('N').Substring(0, 6))
$restoreScript = Join-Path $PSScriptRoot 'restore-postgres.ps1'
$dropdb = Resolve-PgTool 'dropdb' $PostgresBin
$psql = Resolve-PgTool 'psql' $PostgresBin
$startedUtc = [DateTime]::UtcNow
$maintenanceRunId = [Guid]::NewGuid().ToString()
$maintenanceRecorded = Invoke-MaintenanceStatement $psql $historyDatabaseUrl @'
INSERT INTO maintenance_runs (id, run_type, status, artifact_name, result, started_at)
VALUES (:'run_id'::uuid, 'restore_drill', 'running', :'artifact_name', '{"source":"powershell"}'::jsonb, now());
'@ @{ run_id = $maintenanceRunId; artifact_name = [IO.Path]::GetFileName($resolvedBackupPath) }
if (-not $maintenanceRecorded) {
    Write-Warning 'Could not create the restore-drill maintenance history row; the drill will continue.'
}
$result = $null
$failure = $null
$cleanupFailure = $null
$tableCount = 0

try {
    $restoreParameters = @{
        BackupPath = $resolvedBackupPath
        AdminDatabaseUrl = $AdminDatabaseUrl
        ApplicationDatabaseUrl = $ApplicationDatabaseUrl
        RestoreRole = $RestoreRole
        TargetDatabase = $targetDatabase
        ConfirmationText = 'RESTORE:' + $targetDatabase
        Confirm = $false
    }
    if ($PostgresBin) { $restoreParameters.PostgresBin = $PostgresBin }
    $result = & $restoreScript @restoreParameters

    $targetApplicationUrl = Set-DatabaseName $ApplicationDatabaseUrl $targetDatabase
    $tableQuery = "SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = 'public';"
    $tableOutput = & $psql '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$targetApplicationUrl" '--command' $tableQuery 2>&1
    if ($LASTEXITCODE -ne 0) { throw "Could not inspect restored public tables: $tableOutput" }
    $tableCount = [int64]([string]$tableOutput).Trim()
    if ($tableCount -lt 2) { throw "Restore drill found only $tableCount public tables." }
}
catch {
    $failure = $_
}
finally {
    if ($targetDatabase -match '^relayctl_restore_drill_[0-9]{14}_[a-f0-9]{6}$') {
        $dropOutput = & $dropdb "--maintenance-db=$AdminDatabaseUrl" '--if-exists' '--force' $targetDatabase 2>&1
        if ($LASTEXITCODE -ne 0) {
            $cleanupFailure = "Could not remove isolated drill database $targetDatabase`: $dropOutput"
        }
    }
    else {
        $cleanupFailure = "Refused to remove unexpected drill database name: $targetDatabase"
    }
}

$succeeded = ($null -eq $failure -and $null -eq $cleanupFailure)
$report = [ordered]@{
    schemaVersion = 1
    kind = 'relayctl-postgresql-restore-drill'
    startedAt = $startedUtc.ToString('o')
    completedAt = [DateTime]::UtcNow.ToString('o')
    succeeded = $succeeded
    sourceArchive = [IO.Path]::GetFileName($resolvedBackupPath)
    sourceSha256 = if ($result) { $result.Sha256 } else { $null }
    isolatedDatabase = $targetDatabase
    restoreRole = $RestoreRole
    isolatedDatabaseRemoved = ($null -eq $cleanupFailure)
    migrationCount = if ($result) { $result.MigrationCount } else { 0 }
    latestMigration = if ($result) { $result.LatestMigration } else { 0 }
    publicTableCount = $tableCount
    errorCode = if ($failure -or $cleanupFailure) { 'restore_drill_failed' } else { $null }
    error = if ($failure) { Protect-OperationalMessage $failure.Exception.Message } elseif ($cleanupFailure) { Protect-OperationalMessage $cleanupFailure } else { $null }
}
$reportPath = Join-Path $reportRoot ('restore-drill-' + $startedUtc.ToString('yyyyMMddTHHmmssfffZ') + '.json')
$reportWritten = $false
try {
    [IO.File]::WriteAllText($reportPath, ($report | ConvertTo-Json -Depth 4), (New-Object Text.UTF8Encoding($false)))
    $reportWritten = $true
}
catch {
    if (-not $failure) { $failure = $_ }
}
$succeeded = ($null -eq $failure -and $null -eq $cleanupFailure -and $reportWritten)

$reportCutoff = [DateTime]::UtcNow.AddDays(-$ReportRetentionDays)
try {
    Get-ChildItem -LiteralPath $reportRoot -Filter 'restore-drill-*.json' -File |
        Where-Object { $_.LastWriteTimeUtc -lt $reportCutoff } |
        Remove-Item -Force
}
catch {
    Write-Warning 'Could not apply restore-drill report retention.'
}

if ($maintenanceRecorded) {
    if ($succeeded) {
        $maintenanceResult = [ordered]@{
            source = 'powershell'
            reportFile = [IO.Path]::GetFileName($reportPath)
            archiveVerified = $true
            migrationCount = $result.MigrationCount
            latestMigration = $result.LatestMigration
            publicTableCount = $tableCount
            isolatedDatabaseRemoved = $true
            reportWritten = $true
        } | ConvertTo-Json -Compress
        $maintenanceCompleted = Invoke-MaintenanceStatement $psql $historyDatabaseUrl @'
UPDATE maintenance_runs
SET status = 'succeeded', artifact_bytes = :'artifact_bytes'::bigint, checksum_sha256 = :'checksum',
    result = :'result_json'::jsonb, error_code = NULL, finished_at = now()
WHERE id = :'run_id'::uuid AND run_type = 'restore_drill' AND status = 'running';
'@ @{
            run_id = $maintenanceRunId
            artifact_bytes = [string](Get-Item -LiteralPath $resolvedBackupPath).Length
            checksum = $result.Sha256
            result_json = $maintenanceResult
        }
    }
    else {
        $maintenanceResult = [ordered]@{
            source = 'powershell'
            reportFile = [IO.Path]::GetFileName($reportPath)
            reportWritten = $reportWritten
            isolatedDatabaseRemoved = ($null -eq $cleanupFailure)
        } | ConvertTo-Json -Compress
        $maintenanceCompleted = Invoke-MaintenanceStatement $psql $historyDatabaseUrl @'
UPDATE maintenance_runs
SET status = 'failed', result = :'result_json'::jsonb, error_code = 'restore_drill_failed', finished_at = now()
WHERE id = :'run_id'::uuid AND run_type = 'restore_drill' AND status = 'running';
'@ @{ run_id = $maintenanceRunId; result_json = $maintenanceResult }
    }
    if (-not $maintenanceCompleted) { Write-Warning 'Could not complete the restore-drill maintenance history row.' }
}

if ($failure) { throw (Protect-OperationalMessage $failure.Exception.Message) }
if ($cleanupFailure) { throw (Protect-OperationalMessage $cleanupFailure) }

[PSCustomObject]@{
    Succeeded = $true
    ReportPath = $reportPath
    BackupPath = $resolvedBackupPath
    MigrationCount = $result.MigrationCount
    LatestMigration = $result.LatestMigration
    PublicTableCount = $tableCount
}
