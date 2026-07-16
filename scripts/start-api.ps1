[CmdletBinding()]
param(
    [ValidateSet('postgres', 'memory')]
    [string]$Store = 'postgres',
    [string]$DatabaseUrl = 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable',
    [string]$Address = '127.0.0.1:8080',
    [switch]$DemoData,
    [switch]$DisableScheduler
)

$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot

$env:APIM_STORE = $Store
$env:APIM_ADDRESS = $Address
$env:APIM_DEMO_DATA = $DemoData.IsPresent.ToString().ToLowerInvariant()
$env:APIM_SCHEDULER_ENABLED = (!$DisableScheduler.IsPresent -and !$DemoData.IsPresent -and $Store -eq 'postgres').ToString().ToLowerInvariant()

if ($Store -eq 'postgres') {
    $env:APIM_DATABASE_URL = $DatabaseUrl
    if ([string]::IsNullOrWhiteSpace($env:APIM_MASTER_KEY)) {
        $secretDirectory = Join-Path $projectRoot '.relayctl'
        $keyPath = Join-Path $secretDirectory 'master-key'
        New-Item -ItemType Directory -Path $secretDirectory -Force | Out-Null

        if (Test-Path -LiteralPath $keyPath) {
            $masterKey = (Get-Content -Raw -LiteralPath $keyPath).Trim()
        }
        else {
            $bytes = New-Object byte[] 32
            $random = [Security.Cryptography.RandomNumberGenerator]::Create()
            try {
                $random.GetBytes($bytes)
            }
            finally {
                $random.Dispose()
            }
            $masterKey = [Convert]::ToBase64String($bytes)
            [IO.File]::WriteAllText($keyPath, $masterKey)
            Write-Host "Created local master key at $keyPath"
        }

        $identity = [Security.Principal.WindowsIdentity]::GetCurrent().Name
        $grant = "${identity}:(F)"
        $aclOutput = & icacls.exe $keyPath '/inheritance:r' '/grant:r' $grant 2>&1
        if ($LASTEXITCODE -ne 0) {
            throw "Could not restrict the local master-key ACL: $aclOutput"
        }

        try {
            $decoded = [Convert]::FromBase64String($masterKey)
        }
        catch {
            throw "The local master key is not valid Base64: $keyPath"
        }
        if ($decoded.Length -ne 32) {
            throw "The local master key must decode to exactly 32 bytes: $keyPath"
        }
        $env:APIM_MASTER_KEY = $masterKey
    }
}

Set-Location $projectRoot
go run ./cmd/server
