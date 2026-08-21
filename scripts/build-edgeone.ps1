param(
    [string]$OutputDirectory = "dist/edgeone"
)

$ErrorActionPreference = "Stop"

$repositoryRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([System.IO.Path]::IsPathRooted($OutputDirectory)) {
    $outputRoot = [System.IO.Path]::GetFullPath($OutputDirectory)
} else {
    $outputRoot = [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $OutputDirectory))
}

$functionOutput = Join-Path $outputRoot ".edgeone/cloud-functions/api-go"
$gatewayOutput = Join-Path $outputRoot ".edgeone/cloud-functions/api-node"
New-Item -ItemType Directory -Force -Path $functionOutput | Out-Null
New-Item -ItemType Directory -Force -Path $gatewayOutput | Out-Null

if ([string]::IsNullOrWhiteSpace($env:EDGEONE_GATEWAY_URL)) {
    throw "EDGEONE_GATEWAY_URL is required"
}
$gatewaySecret = $env:EDGEONE_GATEWAY_SECRET
if ([string]::IsNullOrWhiteSpace($gatewaySecret)) {
    $gatewaySecretFile = Join-Path $repositoryRoot "dist/edgeone-gateway-secret"
    if (Test-Path -LiteralPath $gatewaySecretFile) {
        $gatewaySecret = (Get-Content -LiteralPath $gatewaySecretFile -Raw).Trim()
    }
}
if ([string]::IsNullOrWhiteSpace($gatewaySecret)) {
    throw "EDGEONE_GATEWAY_SECRET or dist/edgeone-gateway-secret is required"
}
$gatewayBuildRoot = $env:EDGEONE_GATEWAY_BUILD_ROOT
if ([string]::IsNullOrWhiteSpace($gatewayBuildRoot)) {
    $gatewayBuildRoot = Join-Path $repositoryRoot "dist/edgeone-gateway-source"
}
$gatewayBundle = Join-Path $gatewayBuildRoot ".edgeone/cloud-functions/api-node/index.mjs"
if (-not (Test-Path -LiteralPath $gatewayBundle)) {
    throw "EdgeOne gateway bundle was not found at $gatewayBundle"
}

Copy-Item -LiteralPath (Join-Path $repositoryRoot "edgeone.json") -Destination (Join-Path $outputRoot "edgeone.json") -Force
Copy-Item -LiteralPath (Join-Path $repositoryRoot "cloud-functions/edgeone.config.json") -Destination (Join-Path $functionOutput "config.json") -Force
Copy-Item -LiteralPath $gatewayBundle -Destination (Join-Path $gatewayOutput "index.mjs") -Force
Copy-Item -LiteralPath (Join-Path $repositoryRoot "edgeone-gateway/edgeone.config.json") -Destination (Join-Path $gatewayOutput "config.json") -Force

$previousGOOS = $env:GOOS
$previousGOARCH = $env:GOARCH
$previousCGOEnabled = $env:CGO_ENABLED

try {
    $env:GOOS = "linux"
    $env:GOARCH = "amd64"
    $env:CGO_ENABLED = "0"

    Push-Location $repositoryRoot
    try {
        $linkerFlags = "-s -w"
        $linkerFlags += " -X main.embeddedGatewayURL=$($env:EDGEONE_GATEWAY_URL)"
        $linkerFlags += " -X main.embeddedGatewaySecret=$gatewaySecret"
        & go build "-trimpath" "-tags=jsoniter" "-ldflags=$linkerFlags" "-o" (Join-Path $functionOutput "server") "./cloud-functions"
        if ($LASTEXITCODE -ne 0) {
            throw "Go build failed with exit code $LASTEXITCODE"
        }
    } finally {
        Pop-Location
    }
} finally {
    $env:GOOS = $previousGOOS
    $env:GOARCH = $previousGOARCH
    $env:CGO_ENABLED = $previousCGOEnabled
}

$server = Get-Item -LiteralPath (Join-Path $functionOutput "server")
Write-Output "EdgeOne package: $outputRoot"
Write-Output ("Server size: {0:N2} MiB" -f ($server.Length / 1MB))
