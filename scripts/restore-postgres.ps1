[CmdletBinding(SupportsShouldProcess = $true, ConfirmImpact = 'High')]
param(
    [Parameter(Mandatory = $true)]
    [string]$BackupPath,
    [string]$ManifestPath,
    [string]$AdminDatabaseUrl,
    [string]$ApplicationDatabaseUrl,
    [string]$RestoreRole,
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^relayctl_restore_[a-z0-9_]{4,40}$')]
    [string]$TargetDatabase,
    [Parameter(Mandatory = $true)]
    [string]$ConfirmationText,
    [string]$PostgresBin,
    [string]$ConfigPath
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
    $postgresRoot = Join-Path $env:ProgramFiles 'PostgreSQL'
    if (Test-Path -LiteralPath $postgresRoot -PathType Container) {
        $candidate = Get-ChildItem -LiteralPath $postgresRoot -Directory |
            Sort-Object { try { [version]$_.Name } catch { [version]'0.0' } } -Descending |
            ForEach-Object { Join-Path $_.FullName ('bin\' + $Name + '.exe') } |
            Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
        if ($candidate) { return $candidate }
    }
    throw "Could not locate $Name. Add the PostgreSQL bin directory to PATH or pass -PostgresBin."
}

function Set-DatabaseName([string]$DatabaseUrl, [string]$DatabaseName) {
    if ($DatabaseUrl -notmatch '^postgres(ql)?://') {
        throw 'AdminDatabaseUrl must be a postgresql:// connection URI.'
    }
    $builder = New-Object UriBuilder($DatabaseUrl)
    $builder.Path = '/' + $DatabaseName
    return $builder.Uri.AbsoluteUri
}

function Get-ConfigValue($Config, [string]$Name) {
    if (-not $Config) { return $null }
    $property = $Config.PSObject.Properties[$Name]
    if ($property) { return $property.Value }
    return $null
}

$config = $null
if (-not [string]::IsNullOrWhiteSpace($ConfigPath)) {
    $config = Get-Content -Raw -LiteralPath (Resolve-Path -LiteralPath $ConfigPath).Path | ConvertFrom-Json
}
if ([string]::IsNullOrWhiteSpace($AdminDatabaseUrl)) {
    if (Get-ConfigValue $config 'adminDatabaseUrl') { $AdminDatabaseUrl = [string](Get-ConfigValue $config 'adminDatabaseUrl') }
    elseif (Get-ConfigValue $config 'databaseUrl') { $AdminDatabaseUrl = Set-DatabaseName ([string](Get-ConfigValue $config 'databaseUrl')) 'postgres' }
}
if ([string]::IsNullOrWhiteSpace($ApplicationDatabaseUrl) -and (Get-ConfigValue $config 'databaseUrl')) {
    $ApplicationDatabaseUrl = [string](Get-ConfigValue $config 'databaseUrl')
}
if ([string]::IsNullOrWhiteSpace($PostgresBin) -and (Get-ConfigValue $config 'postgresBin')) {
    $PostgresBin = [string](Get-ConfigValue $config 'postgresBin')
}
if ([string]::IsNullOrWhiteSpace($AdminDatabaseUrl)) {
    throw 'AdminDatabaseUrl is required directly or through ConfigPath.'
}
if ([string]::IsNullOrWhiteSpace($ApplicationDatabaseUrl)) {
    throw 'ApplicationDatabaseUrl is required directly or through ConfigPath so restored access is verified without administrator credentials.'
}
if ($TargetDatabase.Length -gt 63 -or $TargetDatabase -eq 'relayctl') {
    throw 'TargetDatabase must be a new, isolated relayctl_restore_* database name.'
}
if ($ConfirmationText -cne ('RESTORE:' + $TargetDatabase)) {
    throw "ConfirmationText must exactly equal RESTORE:$TargetDatabase"
}

$resolvedBackupPath = (Resolve-Path -LiteralPath $BackupPath).Path
if (-not $ManifestPath) {
    if (-not $resolvedBackupPath.EndsWith('.dump', [StringComparison]::OrdinalIgnoreCase)) {
        throw 'BackupPath must end in .dump when ManifestPath is omitted.'
    }
    $ManifestPath = $resolvedBackupPath.Substring(0, $resolvedBackupPath.Length - 5) + '.manifest.json'
}
$resolvedManifestPath = (Resolve-Path -LiteralPath $ManifestPath).Path
$manifest = Get-Content -Raw -LiteralPath $resolvedManifestPath | ConvertFrom-Json
if ($manifest.schemaVersion -ne 1 -or $manifest.kind -ne 'relayctl-postgresql-backup') {
    throw 'Unsupported or invalid RelayCtl backup manifest.'
}
if ([string]::IsNullOrWhiteSpace($RestoreRole)) {
    if (Get-ConfigValue $config 'restoreRole') { $RestoreRole = [string](Get-ConfigValue $config 'restoreRole') }
    elseif ($manifest.PSObject.Properties['restoreRole']) { $RestoreRole = [string]$manifest.restoreRole }
}
if ([string]::IsNullOrWhiteSpace($RestoreRole) -or $RestoreRole -notmatch '^[A-Za-z_][A-Za-z0-9_$]{0,62}$') {
    throw 'RestoreRole is required and must be a simple PostgreSQL role name.'
}
if ([IO.Path]::GetFileName($resolvedBackupPath) -cne [string]$manifest.archiveFile) {
    throw 'Manifest archiveFile does not match BackupPath.'
}
$actualSize = (Get-Item -LiteralPath $resolvedBackupPath).Length
if ($actualSize -ne [int64]$manifest.sizeBytes) {
    throw "Backup size mismatch. Manifest: $($manifest.sizeBytes); actual: $actualSize."
}
$actualHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $resolvedBackupPath).Hash.ToLowerInvariant()
if ($actualHash -cne ([string]$manifest.sha256).ToLowerInvariant()) {
    throw 'Backup SHA-256 does not match its manifest.'
}

$psql = Resolve-PgTool 'psql' $PostgresBin
$createdb = Resolve-PgTool 'createdb' $PostgresBin
$pgRestore = Resolve-PgTool 'pg_restore' $PostgresBin

& $pgRestore '--list' $resolvedBackupPath *> $null
if ($LASTEXITCODE -ne 0) {
    throw 'pg_restore could not read the backup archive.'
}

$roleQuery = "SELECT rolcanlogin::text FROM pg_catalog.pg_roles WHERE rolname = '$RestoreRole';"
$roleOutput = & $psql '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$AdminDatabaseUrl" '--command' $roleQuery 2>&1
if ($LASTEXITCODE -ne 0 -or ([string]$roleOutput).Trim() -ne 'true') {
    throw "RestoreRole must exist and have LOGIN in the target PostgreSQL cluster: $RestoreRole"
}

$existsQuery = "SELECT 1 FROM pg_database WHERE datname = '$TargetDatabase';"
$existsOutput = & $psql '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$AdminDatabaseUrl" '--command' $existsQuery 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "Could not inspect target database state: $existsOutput"
}
if (-not [string]::IsNullOrWhiteSpace([string]$existsOutput)) {
    throw "Target database already exists; no data was changed: $TargetDatabase"
}

if (-not $PSCmdlet.ShouldProcess($TargetDatabase, "create isolated database and restore $($manifest.archiveFile)")) {
    return
}

$createOutput = & $createdb "--maintenance-db=$AdminDatabaseUrl" '--template=template0' '--encoding=UTF8' "--owner=$RestoreRole" $TargetDatabase 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "createdb failed: $createOutput"
}

$targetUrl = Set-DatabaseName $AdminDatabaseUrl $TargetDatabase
$restoreOutput = & $pgRestore "--dbname=$targetUrl" "--role=$RestoreRole" '--no-owner' '--no-privileges' '--exit-on-error' '--single-transaction' $resolvedBackupPath 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "pg_restore failed. The isolated database was retained for inspection: $restoreOutput"
}

$applicationTargetUrl = Set-DatabaseName $ApplicationDatabaseUrl $TargetDatabase
$verifyQuery = "SELECT count(*)::text || E'\t' || coalesce(max(version), 0)::text FROM public.schema_migrations;"
$verifyOutput = & $psql '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$applicationTargetUrl" '--command' $verifyQuery 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "Restored database does not contain a readable migration history: $verifyOutput"
}
$verifyParts = ([string]$verifyOutput).Trim() -split "`t"
if ($verifyParts.Count -ne 2 -or [int64]$verifyParts[0] -lt 1) {
    throw 'Restored database has an empty or malformed migration history.'
}

[PSCustomObject]@{
    TargetDatabase = $TargetDatabase
    RestoreRole = $RestoreRole
    BackupPath = $resolvedBackupPath
    Sha256 = $actualHash
    MigrationCount = [int64]$verifyParts[0]
    LatestMigration = [int64]$verifyParts[1]
    RestoredUtc = [DateTime]::UtcNow
}
