[CmdletBinding(SupportsShouldProcess = $true, ConfirmImpact = 'High')]
param(
    [Parameter(Mandatory = $true)]
    [string]$CandidateBinary,
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[A-Fa-f0-9]{64}$')]
    [string]$CandidateSha256,
    [string]$DatabaseUrl,
    [string]$InstallDirectory = "$env:ProgramFiles\RelayCtl",
    [string]$DataDirectory = "$env:ProgramData\RelayCtl",
    [string]$PostgresBin = '',
    [uri]$ReadinessUrl = 'http://127.0.0.1:8080/api/v1/system/readyz',
    [ValidateRange(10, 300)]
    [int]$ReadinessTimeoutSeconds = 60
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Resolve-Psql([string]$BinDirectory) {
    if (-not [string]::IsNullOrWhiteSpace($BinDirectory)) {
        $candidate = Join-Path $BinDirectory 'psql.exe'
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { return (Resolve-Path -LiteralPath $candidate).Path }
        throw "psql.exe was not found in $BinDirectory"
    }
    $command = Get-Command psql.exe -ErrorAction SilentlyContinue
    if ($command) { return $command.Source }
    throw 'psql.exe is required on PATH or through PostgresBin.'
}

function Get-MigrationVersion([string]$PsqlPath, [string]$ConnectionUrl) {
    $output = & $PsqlPath '--no-psqlrc' '--tuples-only' '--no-align' '--set=ON_ERROR_STOP=1' "--dbname=$ConnectionUrl" '--command' 'SELECT coalesce(max(version), 0) FROM public.schema_migrations;' 2>&1
    if ($LASTEXITCODE -ne 0) { throw "Could not read schema migration version: $output" }
    return [int64]([string]$output).Trim()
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

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this command from an elevated PowerShell session.'
}
if ($ReadinessUrl.Host -notin @('127.0.0.1', 'localhost', '::1')) {
    throw 'ReadinessUrl must target the local RelayCtl service.'
}

$candidatePath = (Resolve-Path -LiteralPath $CandidateBinary).Path
if ([IO.Path]::GetExtension($candidatePath) -ne '.exe') { throw 'CandidateBinary must be a Windows .exe file.' }
$actualHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $candidatePath).Hash
if (-not $actualHash.Equals($CandidateSha256, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Candidate SHA-256 mismatch. Expected $CandidateSha256 but received $actualHash."
}

$installRoot = (Resolve-Path -LiteralPath $InstallDirectory).Path
$programFilesRoot = [IO.Path]::GetFullPath($env:ProgramFiles).TrimEnd('\') + '\'
if ($installRoot.TrimEnd('\').Equals($env:ProgramFiles.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($installRoot + '\').StartsWith($programFilesRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to upgrade outside Program Files: $installRoot"
}
$dataRoot = [IO.Path]::GetFullPath($DataDirectory)
$programDataRoot = [IO.Path]::GetFullPath($env:ProgramData).TrimEnd('\') + '\'
if ($dataRoot.TrimEnd('\').Equals($env:ProgramData.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -or -not ($dataRoot.TrimEnd('\') + '\').StartsWith($programDataRoot, [StringComparison]::OrdinalIgnoreCase)) {
    throw "DataDirectory must be below ProgramData: $dataRoot"
}
$wrapper = Join-Path $installRoot 'RelayCtlService.exe'
$server = Join-Path $installRoot 'relayctl.exe'
$serviceConfig = Join-Path $installRoot 'RelayCtlService.xml'
$previous = Join-Path $installRoot 'relayctl.previous.exe'
$staged = Join-Path $installRoot 'relayctl.next.exe'
if (-not (Test-Path -LiteralPath $wrapper -PathType Leaf) -or -not (Test-Path -LiteralPath $server -PathType Leaf) -or -not (Test-Path -LiteralPath $serviceConfig -PathType Leaf)) {
    throw 'RelayCtlService.exe, RelayCtlService.xml, or relayctl.exe is missing.'
}
if ($candidatePath.Equals($server, [StringComparison]::OrdinalIgnoreCase)) {
    throw 'CandidateBinary must not be the currently installed relayctl.exe.'
}
if ([string]::IsNullOrWhiteSpace($DatabaseUrl)) {
    [xml]$serviceXml = Get-Content -Raw -LiteralPath $serviceConfig
    $databaseEntry = @($serviceXml.service.env) | Where-Object { $_.name -eq 'APIM_DATABASE_URL' } | Select-Object -First 1
    if (-not $databaseEntry -or [string]::IsNullOrWhiteSpace([string]$databaseEntry.value)) {
        throw 'RelayCtlService.xml does not contain APIM_DATABASE_URL.'
    }
    $DatabaseUrl = [string]$databaseEntry.value
}
$psql = Resolve-Psql $PostgresBin
$migrationBefore = Get-MigrationVersion $psql $DatabaseUrl
if (-not $PSCmdlet.ShouldProcess('RelayCtlService', "install candidate SHA-256 $($actualHash.ToLowerInvariant()) with automatic rollback")) {
    return
}

Copy-Item -LiteralPath $candidatePath -Destination $staged -Force
$upgradeSucceeded = $false
$migrationAfter = $migrationBefore
$previousCaptured = $false
$binaryReplaced = $false
$serviceStopped = $false
try {
    & $wrapper stop 2>&1 | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'WinSW could not stop RelayCtlService.' }
    $serviceStopped = $true

    Copy-Item -LiteralPath $server -Destination $previous -Force
    $previousCaptured = $true
    Move-Item -LiteralPath $staged -Destination $server -Force
    $binaryReplaced = $true
    & $wrapper start 2>&1 | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'WinSW could not start the upgraded RelayCtlService.' }
    $serviceStopped = $false

    $upgradeSucceeded = Wait-RelayCtlReady $ReadinessUrl $ReadinessTimeoutSeconds
    if (-not $upgradeSucceeded) { throw "RelayCtl did not become ready within $ReadinessTimeoutSeconds seconds." }
}
catch {
    $upgradeError = $_
    if ($binaryReplaced) {
        & $wrapper stop 2>$null | Out-Null
        $serviceStopped = $true
    }
    try {
        $migrationAfter = Get-MigrationVersion $psql $DatabaseUrl
    }
    catch {
        throw "Upgrade failed, migration state could not be verified, and automatic binary rollback was refused. RelayCtlService remains stopped. Original error: $($upgradeError.Exception.Message)"
    }
    if ($migrationAfter -eq $migrationBefore -and $previousCaptured -and (Test-Path -LiteralPath $previous -PathType Leaf)) {
        Copy-Item -LiteralPath $previous -Destination $server -Force
        $rollbackOutput = & $wrapper start 2>&1
        if ($LASTEXITCODE -ne 0) {
            throw "Upgrade failed before the schema changed, but WinSW could not restart the restored binary: $rollbackOutput"
        }
        $serviceStopped = $false
        if (-not (Wait-RelayCtlReady $ReadinessUrl $ReadinessTimeoutSeconds)) {
            throw "Upgrade failed before the schema changed; the previous binary was restored but did not become ready within $ReadinessTimeoutSeconds seconds."
        }
        throw "Upgrade failed before the schema changed; the previous binary was restored: $($upgradeError.Exception.Message)"
    }
    if ($migrationAfter -eq $migrationBefore) {
        if ($serviceStopped) {
            $restartOutput = & $wrapper start 2>&1
            if ($LASTEXITCODE -ne 0) {
                throw "Upgrade failed before the candidate binary was installed; the existing binary is unchanged but WinSW could not start it: $restartOutput"
            }
            if (-not (Wait-RelayCtlReady $ReadinessUrl $ReadinessTimeoutSeconds)) {
                throw "Upgrade failed before the candidate binary was installed; the existing binary restarted but did not become ready within $ReadinessTimeoutSeconds seconds."
            }
        }
        throw "Upgrade failed before the candidate binary was installed; the existing binary was left unchanged: $($upgradeError.Exception.Message)"
    }
    throw "Upgrade failed after schema migration advanced from $migrationBefore to $migrationAfter. Automatic binary rollback was refused; restore the verified pre-upgrade database backup before rolling back the binary."
}
finally {
    if (Test-Path -LiteralPath $staged -PathType Leaf) { Remove-Item -LiteralPath $staged -Force }
}

$migrationAfter = Get-MigrationVersion $psql $DatabaseUrl

New-Item -ItemType Directory -Path (Join-Path $dataRoot 'logs') -Force | Out-Null
$historyPath = Join-Path (Join-Path $dataRoot 'logs') 'upgrade-history.jsonl'
$history = [ordered]@{
    upgradedUtc = [DateTime]::UtcNow.ToString('o')
    candidateSha256 = $actualHash.ToLowerInvariant()
    previousBinary = [IO.Path]::GetFileName($previous)
    migrationBefore = $migrationBefore
    migrationAfter = $migrationAfter
    readinessUrl = $ReadinessUrl.AbsoluteUri
    succeeded = $true
} | ConvertTo-Json -Compress
Add-Content -LiteralPath $historyPath -Value $history -Encoding UTF8
Write-Host 'RelayCtlService upgrade completed and readiness passed. The previous binary remains available for manual rollback.'
