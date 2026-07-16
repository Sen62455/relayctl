[CmdletBinding()]
param(
    [string]$DatabaseUrl,
    [string]$RestoreRole,
    [string]$Destination,
    [ValidateRange(1, 3650)]
    [int]$RetentionDays = 0,
    [ValidateRange(1, 1000)]
    [int]$MinimumBackups = 0,
    [ValidateRange(0, 9)]
    [int]$Compression = 0,
    [string]$PostgresBin,
    [string]$ConfigPath
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Resolve-PgTool([string]$Name, [string]$BinDirectory) {
    if (-not [string]::IsNullOrWhiteSpace($BinDirectory)) {
        $candidate = Join-Path $BinDirectory ($Name + '.exe')
        if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) {
            $candidate = Join-Path $BinDirectory $Name
        }
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            return (Resolve-Path -LiteralPath $candidate).Path
        }
        throw "PostgreSQL tool not found: $candidate"
    }

    $command = Get-Command ($Name + '.exe') -ErrorAction SilentlyContinue
    if (-not $command) {
        $command = Get-Command $Name -ErrorAction SilentlyContinue
    }
    if ($command) {
        return $command.Source
    }

    $postgresRoot = Join-Path $env:ProgramFiles 'PostgreSQL'
    if (Test-Path -LiteralPath $postgresRoot -PathType Container) {
        $candidate = Get-ChildItem -LiteralPath $postgresRoot -Directory |
            Sort-Object { try { [version]$_.Name } catch { [version]'0.0' } } -Descending |
            ForEach-Object { Join-Path $_.FullName ('bin\' + $Name + '.exe') } |
            Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } |
            Select-Object -First 1
        if ($candidate) {
            return $candidate
        }
    }
    throw "Could not locate $Name. Add the PostgreSQL bin directory to PATH or pass -PostgresBin."
}

function Write-BackupLog([string]$LogPath, [string]$Level, [string]$Message) {
    $entry = [ordered]@{
        timestampUtc = [DateTime]::UtcNow.ToString('o')
        level = $Level
        message = $Message
    } | ConvertTo-Json -Compress
    try {
        Add-Content -LiteralPath $LogPath -Value $entry -Encoding UTF8
    }
    catch {
        Write-Warning 'Could not write the local backup history log.'
    }
}

function Protect-OperationalMessage([string]$Message) {
    if ([string]::IsNullOrWhiteSpace($Message)) { return 'operation failed' }
    $safe = [regex]::Replace($Message, '(?i)postgres(?:ql)?://[^\s''"]+', 'postgresql://[REDACTED]')
    $safe = [regex]::Replace($safe, '(?i)(password\s*=\s*)[^\s;]+', '$1[REDACTED]')
    if ($safe.Length -gt 1000) { $safe = $safe.Substring(0, 1000) }
    return $safe
}

function Invoke-MaintenanceStatement([string]$PsqlPath, [string]$ConnectionUrl, [string]$Sql, [hashtable]$Variables) {
    if ([string]::IsNullOrWhiteSpace($PsqlPath)) { return $false }
    $arguments = @('--no-psqlrc', '--quiet', '--set=ON_ERROR_STOP=1', "--dbname=$ConnectionUrl")
    foreach ($name in $Variables.Keys) {
        $arguments += "--variable=$name=$($Variables[$name])"
    }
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
    $resolvedConfigPath = (Resolve-Path -LiteralPath $ConfigPath).Path
    $config = Get-Content -Raw -LiteralPath $resolvedConfigPath | ConvertFrom-Json
}

if ([string]::IsNullOrWhiteSpace($DatabaseUrl)) {
    if (Get-ConfigValue $config 'databaseUrl') { $DatabaseUrl = [string](Get-ConfigValue $config 'databaseUrl') }
    elseif ($env:APIM_DATABASE_URL) { $DatabaseUrl = $env:APIM_DATABASE_URL }
}
if ([string]::IsNullOrWhiteSpace($RestoreRole) -and (Get-ConfigValue $config 'restoreRole')) {
    $RestoreRole = [string](Get-ConfigValue $config 'restoreRole')
}
if ([string]::IsNullOrWhiteSpace($Destination) -and (Get-ConfigValue $config 'destination')) {
    $Destination = [string](Get-ConfigValue $config 'destination')
}
if ($RetentionDays -eq 0) {
    if (Get-ConfigValue $config 'retentionDays') { $RetentionDays = [int](Get-ConfigValue $config 'retentionDays') } else { $RetentionDays = 30 }
}
if ($MinimumBackups -eq 0) {
    if (Get-ConfigValue $config 'minimumBackups') { $MinimumBackups = [int](Get-ConfigValue $config 'minimumBackups') } else { $MinimumBackups = 7 }
}
if ($Compression -eq 0 -and $null -ne (Get-ConfigValue $config 'compression')) {
    $Compression = [int](Get-ConfigValue $config 'compression')
}
elseif ($Compression -eq 0) {
    $Compression = 6
}
if ([string]::IsNullOrWhiteSpace($PostgresBin) -and (Get-ConfigValue $config 'postgresBin')) {
    $PostgresBin = [string](Get-ConfigValue $config 'postgresBin')
}

if ([string]::IsNullOrWhiteSpace($DatabaseUrl)) {
    throw 'DatabaseUrl is required, either as a parameter, APIM_DATABASE_URL, or ConfigPath value.'
}
if ([string]::IsNullOrWhiteSpace($RestoreRole) -or $RestoreRole -notmatch '^[A-Za-z_][A-Za-z0-9_$]{0,62}$') {
    throw 'RestoreRole is required and must be a simple PostgreSQL role name.'
}
if ([string]::IsNullOrWhiteSpace($Destination)) {
    throw 'Destination is required.'
}

New-Item -ItemType Directory -Path $Destination -Force | Out-Null
$destinationRoot = (Resolve-Path -LiteralPath $Destination).Path
$logPath = Join-Path $destinationRoot 'backup-history.jsonl'
$lockPath = Join-Path $destinationRoot '.backup.lock'
$lockStream = $null
$stageDirectory = $null
$psql = $null
$maintenanceRunId = [Guid]::NewGuid().ToString()
$maintenanceRecorded = $false
$phase = 'initialize'

try {
    try {
        $lockStream = New-Object IO.FileStream($lockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    }
    catch {
        throw "Another RelayCtl backup is already using $destinationRoot."
    }

    $stalePartialCutoff = [DateTime]::UtcNow.AddDays(-1)
    Get-ChildItem -LiteralPath $destinationRoot -Directory -Filter '.partial-*' |
        Where-Object { $_.Name -match '^\.partial-[a-f0-9]{32}$' -and $_.LastWriteTimeUtc -lt $stalePartialCutoff } |
        ForEach-Object {
            $partialPath = [IO.Path]::GetFullPath($_.FullName)
            if ((Split-Path -Parent $partialPath).Equals($destinationRoot, [StringComparison]::OrdinalIgnoreCase)) {
                Remove-Item -LiteralPath $partialPath -Recurse -Force
                Write-BackupLog $logPath 'info' "Removed stale partial backup directory $($_.Name)."
            }
        }

    $pgDump = Resolve-PgTool 'pg_dump' $PostgresBin
    $pgRestore = Resolve-PgTool 'pg_restore' $PostgresBin
    $psql = Resolve-PgTool 'psql' $PostgresBin

    $maintenanceRecorded = Invoke-MaintenanceStatement $psql $DatabaseUrl @'
INSERT INTO maintenance_runs (id, run_type, status, result, started_at)
VALUES (:'run_id'::uuid, 'backup', 'running', '{"source":"powershell"}'::jsonb, now());
'@ @{ run_id = $maintenanceRunId }
    if (-not $maintenanceRecorded) {
        Write-BackupLog $logPath 'warning' 'Could not create the backup maintenance history row; backup will continue.'
    }

    $phase = 'read_identity'
    $identityQuery = "SELECT current_database() || E'\t' || current_setting('server_version_num') || E'\t' || pg_is_in_recovery()::text;"
    $identityOutput = & $psql '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$DatabaseUrl" '--command' $identityQuery 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "Could not read PostgreSQL identity: $identityOutput"
    }
    $identityParts = ([string]$identityOutput).Trim() -split "`t"
    if ($identityParts.Count -ne 3) {
        throw 'PostgreSQL returned an unexpected identity response.'
    }
    $roleQuery = "SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = '$RestoreRole';"
    $roleOutput = & $psql '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$DatabaseUrl" '--command' $roleQuery 2>&1
    if ($LASTEXITCODE -ne 0 -or ([string]$roleOutput).Trim() -ne '1') {
        throw "RestoreRole does not exist in the source PostgreSQL cluster: $RestoreRole"
    }

    $createdUtc = [DateTime]::UtcNow
    $backupStem = 'relayctl-' + $createdUtc.ToString('yyyyMMddTHHmmssfffZ')
    $dumpName = $backupStem + '.dump'
    $manifestName = $backupStem + '.manifest.json'
    $finalDumpPath = Join-Path $destinationRoot $dumpName
    $finalManifestPath = Join-Path $destinationRoot $manifestName
    if ((Test-Path -LiteralPath $finalDumpPath) -or (Test-Path -LiteralPath $finalManifestPath)) {
        throw "Backup name collision: $backupStem"
    }

    $stageDirectory = Join-Path $destinationRoot ('.partial-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $stageDirectory | Out-Null
    $stageDumpPath = Join-Path $stageDirectory $dumpName
    $stageManifestPath = Join-Path $stageDirectory $manifestName

    $phase = 'create_archive'
    Write-BackupLog $logPath 'info' "Starting backup $dumpName."
    $dumpOutput = & $pgDump "--dbname=$DatabaseUrl" '--format=custom' "--compress=$Compression" '--no-owner' '--no-privileges' "--file=$stageDumpPath" 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "pg_dump failed: $dumpOutput"
    }
    if (-not (Test-Path -LiteralPath $stageDumpPath -PathType Leaf) -or (Get-Item -LiteralPath $stageDumpPath).Length -eq 0) {
        throw 'pg_dump did not create a non-empty archive.'
    }

    $phase = 'verify_archive'
    & $pgRestore '--list' $stageDumpPath *> $null
    if ($LASTEXITCODE -ne 0) {
        throw 'pg_restore could not read the new archive.'
    }

    $dumpItem = Get-Item -LiteralPath $stageDumpPath
    $sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $stageDumpPath).Hash.ToLowerInvariant()
    $manifest = [ordered]@{
        schemaVersion = 1
        kind = 'relayctl-postgresql-backup'
        createdAt = $createdUtc.ToString('o')
        completedAt = [DateTime]::UtcNow.ToString('o')
        archiveFile = $dumpName
        archiveFormat = 'postgresql-custom'
        sizeBytes = $dumpItem.Length
        sha256 = $sha256
        databaseName = $identityParts[0]
        restoreRole = $RestoreRole
        retentionDays = $RetentionDays
        minimumBackups = $MinimumBackups
        application = 'relayctl'
        serverVersionNum = $identityParts[1]
        sourceInRecovery = [bool]::Parse($identityParts[2])
        compression = $Compression
        pgDumpVersion = ((& $pgDump '--version' 2>&1) -join ' ').Trim()
    }
    [IO.File]::WriteAllText($stageManifestPath, ($manifest | ConvertTo-Json -Depth 4), (New-Object Text.UTF8Encoding($false)))

    $phase = 'publish_archive'
    [IO.File]::Move($stageDumpPath, $finalDumpPath)
    [IO.File]::Move($stageManifestPath, $finalManifestPath)
    Write-BackupLog $logPath 'info' "Published backup $dumpName with SHA-256 $sha256."

    $phase = 'apply_retention'
    $cutoff = [DateTime]::UtcNow.AddDays(-$RetentionDays)
    $manifests = @(Get-ChildItem -LiteralPath $destinationRoot -Filter 'relayctl-*.manifest.json' -File | Sort-Object LastWriteTimeUtc -Descending)
    $retentionCandidates = @()
    foreach ($item in $manifests) {
        try {
            $oldManifest = Get-Content -Raw -LiteralPath $item.FullName | ConvertFrom-Json
            $archiveName = [string]$oldManifest.archiveFile
            $expectedManifestName = if ($archiveName.EndsWith('.dump', [StringComparison]::Ordinal)) { $archiveName.Substring(0, $archiveName.Length - 5) + '.manifest.json' } else { '' }
            if ($oldManifest.schemaVersion -ne 1 -or $oldManifest.kind -ne 'relayctl-postgresql-backup' -or
                $archiveName -notmatch '^relayctl-[0-9]{8}T[0-9]{9}Z\.dump$' -or $item.Name -cne $expectedManifestName) {
                Write-BackupLog $logPath 'warning' "Skipped retention for malformed manifest $($item.Name)."
                continue
            }
            $archivePath = Join-Path $destinationRoot $archiveName
            if (-not (Test-Path -LiteralPath $archivePath -PathType Leaf)) {
                Write-BackupLog $logPath 'warning' "Skipped retention for incomplete backup pair $($item.Name)."
                continue
            }
            $retentionCandidates += [PSCustomObject]@{ Manifest = $item; ArchiveName = $archiveName; ArchivePath = $archivePath }
        }
        catch {
            Write-BackupLog $logPath 'warning' (Protect-OperationalMessage "Retention could not process $($item.Name): $($_.Exception.Message)")
        }
    }
    for ($index = 0; $index -lt $retentionCandidates.Count; $index++) {
        $candidate = $retentionCandidates[$index]
        if ($index -lt $MinimumBackups -or $candidate.Manifest.LastWriteTimeUtc -ge $cutoff) { continue }
        try {
            Remove-Item -LiteralPath $candidate.ArchivePath -Force
            Remove-Item -LiteralPath $candidate.Manifest.FullName -Force
            Write-BackupLog $logPath 'info' "Retention removed $($candidate.ArchiveName)."
        }
        catch {
            Write-BackupLog $logPath 'warning' (Protect-OperationalMessage "Retention could not remove $($candidate.Manifest.Name): $($_.Exception.Message)")
        }
    }

    $phase = 'record_success'
    if ($maintenanceRecorded) {
        $maintenanceResult = [ordered]@{
            source = 'powershell'
            manifestFile = $manifestName
            archiveVerified = $true
            retentionDays = $RetentionDays
            minimumBackups = $MinimumBackups
        } | ConvertTo-Json -Compress
        $recordedSuccess = Invoke-MaintenanceStatement $psql $DatabaseUrl @'
UPDATE maintenance_runs
SET status = 'succeeded', artifact_name = :'artifact_name', artifact_bytes = :'artifact_bytes'::bigint,
    checksum_sha256 = :'checksum', result = :'result_json'::jsonb, error_code = NULL, finished_at = now()
WHERE id = :'run_id'::uuid AND run_type = 'backup' AND status = 'running';
'@ @{
            run_id = $maintenanceRunId
            artifact_name = $dumpName
            artifact_bytes = [string]$dumpItem.Length
            checksum = $sha256
            result_json = $maintenanceResult
        }
        if (-not $recordedSuccess) {
            Write-BackupLog $logPath 'warning' 'Could not complete the backup maintenance history row.'
        }
    }

    [PSCustomObject]@{
        BackupPath = $finalDumpPath
        ManifestPath = $finalManifestPath
        Sha256 = $sha256
        SizeBytes = $dumpItem.Length
        CreatedUtc = $createdUtc
    }
}
catch {
    $safeError = Protect-OperationalMessage $_.Exception.Message
    if ($destinationRoot) {
        Write-BackupLog $logPath 'error' $safeError
    }
    if ($maintenanceRecorded -and $psql) {
        $failureResult = [ordered]@{ source = 'powershell'; phase = $phase } | ConvertTo-Json -Compress
        Invoke-MaintenanceStatement $psql $DatabaseUrl @'
UPDATE maintenance_runs
SET status = 'failed', result = :'result_json'::jsonb, error_code = 'backup_failed', finished_at = now()
WHERE id = :'run_id'::uuid AND run_type = 'backup' AND status = 'running';
'@ @{ run_id = $maintenanceRunId; result_json = $failureResult } | Out-Null
    }
    throw $safeError
}
finally {
    if ($stageDirectory -and (Test-Path -LiteralPath $stageDirectory -PathType Container)) {
        Remove-Item -LiteralPath $stageDirectory -Recurse -Force
    }
    if ($lockStream) {
        $lockStream.Dispose()
    }
}
