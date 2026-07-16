[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$ServerBinary,
    [Parameter(Mandatory = $true)]
    [string]$WinSWBinary,
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[A-Fa-f0-9]{64}$')]
    [string]$WinSWBinarySha256,
    [Parameter(Mandatory = $true)]
    [string]$DatabaseUrl,
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[A-Za-z0-9._@-]{3,64}$')]
    [string]$BootstrapAdminUsername,
    [Parameter(Mandatory = $true)]
    [Security.SecureString]$BootstrapAdminPassword,
    [string]$InstallDirectory = "$env:ProgramFiles\RelayCtl",
    [string]$DataDirectory = "$env:ProgramData\RelayCtl",
    [string]$AllowedOrigins = 'http://127.0.0.1:5173,http://localhost:5173',
    [string]$TrustedProxyCidrs = '127.0.0.1/32,::1/128',
    [Parameter(Mandatory = $true)]
    [Security.SecureString]$MasterKey,
    [string]$OtlpEndpoint = '',
    [Security.SecureString]$OtlpHeaders,
    [switch]$OtlpInsecure,
    [ValidateRange(0.0, 1.0)]
    [double]$TraceSampleRatio = 0.1,
    [ValidatePattern('^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$')]
    [string]$ReleaseRepository = 'Sen62455/relayctl',
    [switch]$DisableUpgradeCheck,
    [switch]$AllowRemote,
    [switch]$SessionSecure,
    [switch]$MetricsAllowRemote,
    [switch]$EnableInProcessBackup,
    [string]$BackupDatabaseUrl = '',
    [string]$BackupVerifyDatabaseUrl = '',
    [ValidatePattern('^[A-Za-z_][A-Za-z0-9_$]{0,62}$')]
    [string]$BackupRestoreRole = 'relayctl',
    [string]$PgDumpPath = '',
    [uri]$ReadinessUrl = 'http://127.0.0.1:8080/api/v1/system/readyz',
    [ValidateRange(10, 300)]
    [int]$ReadinessTimeoutSeconds = 60
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Assert-Administrator {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Run this installer from an elevated PowerShell session.'
    }
}

function ConvertFrom-SecureValue([Security.SecureString]$Value) {
    $pointer = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($Value)
    try {
        return [Runtime.InteropServices.Marshal]::PtrToStringBSTR($pointer)
    }
    finally {
        [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($pointer)
    }
}

function Escape-XmlValue([string]$Value) {
    return [Security.SecurityElement]::Escape($Value)
}

function Set-PrivateAcl([string]$Path) {
    $aclOutput = & icacls.exe $Path '/inheritance:r' '/grant:r' '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' '*S-1-5-19:(RX)' 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "Could not restrict ACL on $Path`: $aclOutput"
    }
}

function Set-ServiceWritableAcl([string]$Path) {
    $aclOutput = & icacls.exe $Path '/inheritance:r' '/grant:r' '*S-1-5-18:(OI)(CI)(F)' '*S-1-5-32-544:(OI)(CI)(F)' '*S-1-5-19:(OI)(CI)(M)' 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "Could not grant LocalService access to $Path`: $aclOutput"
    }
}

function Set-PrivateDirectoryAcl([string]$Path) {
    $aclOutput = & icacls.exe $Path '/inheritance:r' '/grant:r' '*S-1-5-18:(OI)(CI)(F)' '*S-1-5-32-544:(OI)(CI)(F)' '*S-1-5-19:(OI)(CI)(RX)' 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "Could not restrict install directory ACL on $Path`: $aclOutput"
    }
}

function Wait-RelayCtlReady([uri]$Url, [int]$TimeoutSeconds) {
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
    do {
        try {
            $response = Invoke-WebRequest -UseBasicParsing -Uri $Url -TimeoutSec 5
            if ($response.StatusCode -eq 200) { return $true }
        }
        catch { }
        Start-Sleep -Seconds 2
    } while ([DateTime]::UtcNow -lt $deadline)
    return $false
}

Assert-Administrator

if ($ReadinessUrl.Host -notin @('127.0.0.1', 'localhost', '::1')) {
    throw 'ReadinessUrl must target the local RelayCtl service.'
}
if ($AllowRemote.IsPresent -and -not $SessionSecure.IsPresent) {
    throw 'AllowRemote requires SessionSecure. Terminate TLS at the trusted reverse proxy and pass both -AllowRemote and -SessionSecure.'
}

$serverSource = (Resolve-Path -LiteralPath $ServerBinary).Path
$winswSource = (Resolve-Path -LiteralPath $WinSWBinary).Path
if ([IO.Path]::GetExtension($serverSource) -ne '.exe' -or [IO.Path]::GetExtension($winswSource) -ne '.exe') {
    throw 'ServerBinary and WinSWBinary must both be Windows .exe files.'
}

$actualWinSWHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $winswSource).Hash
if (-not $actualWinSWHash.Equals($WinSWBinarySha256, [StringComparison]::OrdinalIgnoreCase)) {
    throw "WinSW SHA-256 mismatch. Expected $WinSWBinarySha256 but received $actualWinSWHash."
}

$masterKeyText = ConvertFrom-SecureValue $MasterKey
try {
    $decodedKey = [Convert]::FromBase64String($masterKeyText)
}
catch {
    throw 'MasterKey must be Base64.'
}
if ($decodedKey.Length -ne 32) {
    throw 'MasterKey must decode to exactly 32 bytes.'
}

$bootstrapPasswordText = ConvertFrom-SecureValue $BootstrapAdminPassword
if ($bootstrapPasswordText.Length -lt 12) {
    throw 'BootstrapAdminPassword must contain at least 12 characters.'
}
$otlpHeadersText = ''
if ($OtlpHeaders) { $otlpHeadersText = ConvertFrom-SecureValue $OtlpHeaders }

if ($EnableInProcessBackup.IsPresent) {
    if ([string]::IsNullOrWhiteSpace($BackupDatabaseUrl)) {
        throw 'EnableInProcessBackup requires BackupDatabaseUrl for a dedicated CREATEDB maintenance role.'
    }
    if ([string]::IsNullOrWhiteSpace($BackupVerifyDatabaseUrl)) {
        $BackupVerifyDatabaseUrl = $DatabaseUrl
    }
    if ([string]::IsNullOrWhiteSpace($PgDumpPath)) {
        $pgDumpCommand = Get-Command pg_dump.exe -ErrorAction SilentlyContinue
        if (-not $pgDumpCommand) {
            throw 'EnableInProcessBackup requires PgDumpPath or pg_dump.exe on PATH.'
        }
        $PgDumpPath = $pgDumpCommand.Source
    }
    $PgDumpPath = (Resolve-Path -LiteralPath $PgDumpPath).Path
}
$postgresToolDirectory = if ($PgDumpPath) { Split-Path -Parent $PgDumpPath } else { '' }
$pgRestorePath = if ($postgresToolDirectory) { Join-Path $postgresToolDirectory 'pg_restore.exe' } else { '' }
$psqlPath = if ($postgresToolDirectory) { Join-Path $postgresToolDirectory 'psql.exe' } else { '' }
$createDBPath = if ($postgresToolDirectory) { Join-Path $postgresToolDirectory 'createdb.exe' } else { '' }
$dropDBPath = if ($postgresToolDirectory) { Join-Path $postgresToolDirectory 'dropdb.exe' } else { '' }
if ($EnableInProcessBackup.IsPresent) {
    @($pgRestorePath, $psqlPath, $createDBPath, $dropDBPath) | ForEach-Object {
        if (-not (Test-Path -LiteralPath $_ -PathType Leaf)) { throw "Required PostgreSQL backup tool is missing: $_" }
    }
}

$templatePath = Join-Path $PSScriptRoot 'RelayCtl.xml'
if (-not (Test-Path -LiteralPath $templatePath -PathType Leaf)) {
    throw "Missing WinSW configuration template: $templatePath"
}

New-Item -ItemType Directory -Path $InstallDirectory -Force | Out-Null
$installRoot = (Resolve-Path -LiteralPath $InstallDirectory).Path
New-Item -ItemType Directory -Path $DataDirectory -Force | Out-Null
$dataRoot = (Resolve-Path -LiteralPath $DataDirectory).Path
$programFilesRoot = [IO.Path]::GetFullPath($env:ProgramFiles).TrimEnd('\') + '\'
$programDataRoot = [IO.Path]::GetFullPath($env:ProgramData).TrimEnd('\') + '\'
if ($installRoot.TrimEnd('\').Equals($env:ProgramFiles.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($installRoot + '\').StartsWith($programFilesRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "InstallDirectory must be below Program Files: $installRoot"
}
if ($dataRoot.TrimEnd('\').Equals($env:ProgramData.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($dataRoot + '\').StartsWith($programDataRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "DataDirectory must be below ProgramData: $dataRoot"
}
$serviceWrapper = Join-Path $installRoot 'RelayCtlService.exe'
$serviceConfig = Join-Path $installRoot 'RelayCtlService.xml'
if (Get-Service -Name 'RelayCtl' -ErrorAction SilentlyContinue) {
    throw 'RelayCtlService is already installed. Uninstall it before replacing the service files.'
}
Set-PrivateDirectoryAcl $installRoot
if (Test-Path -LiteralPath $serviceConfig -PathType Leaf) {
    Set-PrivateAcl $serviceConfig
}

Copy-Item -LiteralPath $serverSource -Destination (Join-Path $installRoot 'relayctl.exe') -Force
Copy-Item -LiteralPath $winswSource -Destination $serviceWrapper -Force
$logsDirectory = Join-Path $dataRoot 'logs'
$backupsDirectory = Join-Path $dataRoot 'backups'
New-Item -ItemType Directory -Path $logsDirectory -Force | Out-Null
New-Item -ItemType Directory -Path $backupsDirectory -Force | Out-Null
Set-ServiceWritableAcl $logsDirectory
Set-ServiceWritableAcl $backupsDirectory

$xml = Get-Content -Raw -LiteralPath $templatePath
$replacements = @{
    '__APIM_DATABASE_URL__' = Escape-XmlValue $DatabaseUrl
    '__APIM_MASTER_KEY__' = Escape-XmlValue $masterKeyText
    '__APIM_ALLOWED_ORIGINS__' = Escape-XmlValue $AllowedOrigins
    '__APIM_ALLOW_REMOTE__' = $AllowRemote.IsPresent.ToString().ToLowerInvariant()
    '__APIM_TRUSTED_PROXY_CIDRS__' = Escape-XmlValue $TrustedProxyCidrs
    '__APIM_BOOTSTRAP_ADMIN_USERNAME__' = Escape-XmlValue $BootstrapAdminUsername
    '__APIM_BOOTSTRAP_ADMIN_PASSWORD__' = Escape-XmlValue $bootstrapPasswordText
    '__APIM_SESSION_SECURE__' = $SessionSecure.IsPresent.ToString().ToLowerInvariant()
    '__APIM_METRICS_ALLOW_REMOTE__' = $MetricsAllowRemote.IsPresent.ToString().ToLowerInvariant()
    '__APIM_OTEL_EXPORTER_OTLP_ENDPOINT__' = Escape-XmlValue $OtlpEndpoint
    '__APIM_OTEL_EXPORTER_OTLP_HEADERS__' = Escape-XmlValue $otlpHeadersText
    '__APIM_OTEL_EXPORTER_OTLP_INSECURE__' = $OtlpInsecure.IsPresent.ToString().ToLowerInvariant()
    '__APIM_OTEL_TRACE_SAMPLE_RATIO__' = $TraceSampleRatio.ToString([Globalization.CultureInfo]::InvariantCulture)
    '__APIM_UPGRADE_CHECK_ENABLED__' = (!$DisableUpgradeCheck.IsPresent).ToString().ToLowerInvariant()
    '__APIM_RELEASE_REPOSITORY__' = Escape-XmlValue $ReleaseRepository
    '__APIM_BACKUP_ENABLED__' = $EnableInProcessBackup.IsPresent.ToString().ToLowerInvariant()
    '__APIM_BACKUP_DATABASE_URL__' = Escape-XmlValue $BackupDatabaseUrl
    '__APIM_BACKUP_VERIFY_DATABASE_URL__' = Escape-XmlValue $BackupVerifyDatabaseUrl
    '__APIM_BACKUP_RESTORE_ROLE__' = Escape-XmlValue $BackupRestoreRole
    '__APIM_BACKUP_DIR__' = Escape-XmlValue $backupsDirectory
    '__APIM_LOG_DIR__' = Escape-XmlValue $logsDirectory
    '__APIM_PG_DUMP_PATH__' = Escape-XmlValue $PgDumpPath
    '__APIM_PG_RESTORE_PATH__' = Escape-XmlValue $pgRestorePath
    '__APIM_PSQL_PATH__' = Escape-XmlValue $psqlPath
    '__APIM_CREATEDB_PATH__' = Escape-XmlValue $createDBPath
    '__APIM_DROPDB_PATH__' = Escape-XmlValue $dropDBPath
}
foreach ($placeholder in $replacements.Keys) {
    $xml = $xml.Replace($placeholder, [string]$replacements[$placeholder])
}
$null = New-Item -ItemType File -Path $serviceConfig -Force
Set-PrivateAcl $serviceConfig
[IO.File]::WriteAllText($serviceConfig, $xml, (New-Object Text.UTF8Encoding($false)))
Set-PrivateAcl $serviceConfig

try {
    $installOutput = & $serviceWrapper install 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "WinSW install failed: $installOutput"
    }
    $startOutput = & $serviceWrapper start 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "WinSW start failed: $startOutput"
    }
    if (-not (Wait-RelayCtlReady $ReadinessUrl $ReadinessTimeoutSeconds)) {
        throw "RelayCtl did not become ready within $ReadinessTimeoutSeconds seconds."
    }
}
catch {
    & $serviceWrapper stop 2>$null | Out-Null
    & $serviceWrapper uninstall 2>$null | Out-Null
    throw
}
finally {
    $bootstrapPasswordText = $null
    $masterKeyText = $null
    $otlpHeadersText = $null
}

Write-Host "RelayCtlService installed in $installRoot"
Write-Host "RelayCtl runtime data is stored in $dataRoot"
Write-Warning 'After the first successful login, remove APIM_BOOTSTRAP_ADMIN_USERNAME and APIM_BOOTSTRAP_ADMIN_PASSWORD from RelayCtlService.xml, then restart the service.'
if ($EnableInProcessBackup.IsPresent) {
    Write-Warning 'In-process restore drills use BackupDatabaseUrl. Its role needs CREATEDB and permission to SET ROLE to BackupRestoreRole; do not grant it SUPERUSER and do not also install the Windows backup Scheduled Task for this database.'
}
