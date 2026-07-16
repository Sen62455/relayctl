[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^v?[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$')]
    [string]$CurrentVersion,
    [Parameter(Mandatory = $true)]
    [uri]$ReleasesApiUrl
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

if ($ReleasesApiUrl.Scheme -ne 'https') {
    throw 'ReleasesApiUrl must use HTTPS.'
}

$headers = @{ Accept = 'application/vnd.github+json'; 'User-Agent' = 'RelayCtl-Upgrade-Check' }
$release = Invoke-RestMethod -Method Get -Uri $ReleasesApiUrl -Headers $headers -TimeoutSec 15
$latestVersion = ([string]$release.tag_name).Trim()
if ($latestVersion -notmatch '^v?([0-9]+)\.([0-9]+)\.([0-9]+)([-+].*)?$') {
    throw "The release API returned an invalid semantic version: $latestVersion"
}
$latestCore = [version](('{0}.{1}.{2}' -f $Matches[1], $Matches[2], $Matches[3]))
$latestQualifier = [string]$Matches[4]

$currentMatch = [regex]::Match($CurrentVersion, '^v?([0-9]+)\.([0-9]+)\.([0-9]+)([-+].*)?$')
$currentCore = [version](('{0}.{1}.{2}' -f $currentMatch.Groups[1].Value, $currentMatch.Groups[2].Value, $currentMatch.Groups[3].Value))
$currentQualifier = [string]$currentMatch.Groups[4].Value
$updateAvailable = $latestCore -gt $currentCore
if ($latestCore -eq $currentCore -and $currentQualifier.StartsWith('-') -and -not $latestQualifier.StartsWith('-')) {
    $updateAvailable = $true
}

[PSCustomObject]@{
    CurrentVersion = $CurrentVersion
    LatestVersion = $latestVersion
    UpdateAvailable = $updateAvailable
    PublishedUtc = if ($release.published_at) { [DateTime]$release.published_at } else { $null }
    ReleaseUrl = [string]$release.html_url
    ReleaseName = [string]$release.name
    CheckedUtc = [DateTime]::UtcNow
}
