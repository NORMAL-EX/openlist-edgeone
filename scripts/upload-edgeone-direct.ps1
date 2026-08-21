param(
    [Parameter(Mandatory = $true)]
    [string]$ZipPath,
    [string]$RemoteName,
    [string]$SourceAddress,
    [string]$DnsServer
)

$ErrorActionPreference = "Stop"

$repositoryRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$resolvedZip = (Resolve-Path -LiteralPath $ZipPath).Path
if ([string]::IsNullOrWhiteSpace($RemoteName)) {
    $RemoteName = [System.IO.Path]::GetFileName($resolvedZip)
}

if ([string]::IsNullOrWhiteSpace($SourceAddress)) {
    $route = Get-NetRoute -AddressFamily IPv4 -DestinationPrefix "0.0.0.0/0" |
        Where-Object { $_.NextHop -notlike "198.18.*" -and $_.NextHop -ne "0.0.0.0" } |
        Sort-Object RouteMetric, InterfaceMetric |
        Select-Object -First 1
    if ($null -eq $route) {
        throw "No non-tunnel IPv4 default route was found"
    }
    $SourceAddress = (Get-NetIPAddress -AddressFamily IPv4 -InterfaceIndex $route.InterfaceIndex |
        Where-Object { $_.IPAddress -notlike "169.254.*" -and -not $_.SkipAsSource } |
        Select-Object -First 1).IPAddress
    if ([string]::IsNullOrWhiteSpace($DnsServer)) {
        $DnsServer = (Get-DnsClientServerAddress -AddressFamily IPv4 -InterfaceIndex $route.InterfaceIndex).ServerAddresses |
            Select-Object -First 1
        if ([string]::IsNullOrWhiteSpace($DnsServer)) {
            $DnsServer = $route.NextHop
        }
    }
}
if ([string]::IsNullOrWhiteSpace($DnsServer)) {
    throw "DnsServer is required when SourceAddress is supplied"
}

$prepared = node (Join-Path $PSScriptRoot "edgeone-deploy-api.mjs") prepare $RemoteName | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) {
    throw "Failed to prepare EdgeOne upload"
}
$uploadUri = [uri]$prepared.uploadURL
$directIP = (Resolve-DnsName -Name $uploadUri.Host -Type A -Server $DnsServer -DnsOnly).IPAddress |
    Select-Object -First 1
if ([string]::IsNullOrWhiteSpace($directIP)) {
    throw "Direct DNS did not return an IPv4 address for $($uploadUri.Host)"
}

$resolve = "$($uploadUri.Host):443:$directIP"
$transfer = & curl.exe --noproxy "*" --interface $SourceAddress --resolve $resolve `
    --fail --show-error --silent --retry 3 --retry-all-errors `
    --connect-timeout 30 --max-time 1200 --upload-file $resolvedZip `
    --write-out "http=%{http_code} bytes=%{size_upload} seconds=%{time_total} local=%{local_ip} remote=%{remote_ip}" `
    $prepared.uploadURL
if ($LASTEXITCODE -ne 0) {
    throw "Direct EdgeOne upload failed with exit code $LASTEXITCODE"
}

[pscustomobject]@{
    targetPath = $prepared.targetPath
    transfer = $transfer
    sourceAddress = $SourceAddress
    directIP = $directIP
} | ConvertTo-Json -Compress
