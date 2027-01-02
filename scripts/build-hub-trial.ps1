param(
    [Parameter(Mandatory=$true)][ValidatePattern('^\d+\.\d+\.\d+-hub\.\d+$')][string]$Version,
    [string]$SigningKeyPath,
    [string]$OutputDirectory
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$workspace = Split-Path -Parent $repo
if (!$SigningKeyPath) { $SigningKeyPath = Join-Path $workspace '.hub-update-signing\mygo-update.key' }
if (!$OutputDirectory) { $OutputDirectory = $workspace }
$resources = Join-Path $repo 'resources\windows-amd64'
$runtimePath = Join-Path $resources 'connect-runtime'
$buildPath = Join-Path $repo ('build\signed-' + $Version)
$portable = Join-Path $OutputDirectory ('Cloudy-' + $Version + '-windows-x64')
$zipPath = $portable + '.zip'
if ((Test-Path -LiteralPath $buildPath) -or (Test-Path -LiteralPath $portable) -or (Test-Path -LiteralPath $zipPath)) { throw 'Output already exists; use a new trial version.' }
if (!(Test-Path -LiteralPath (Join-Path $runtimePath 'node.exe'))) { throw 'First prepare the Windows x64 runtime with scripts/connect-runtime.sh.' }
$priorKey = $env:MYGO_UPDATER_PRIVATE_KEY
if (!$priorKey -and !(Test-Path -LiteralPath $SigningKeyPath)) { throw 'Hub update signing key missing; use the existing private key.' }
Push-Location $repo
try {
    if (!$priorKey) { $env:MYGO_UPDATER_PRIVATE_KEY = [IO.File]::ReadAllText($SigningKeyPath).Trim() }
    $env:CGO_ENABLED = '0'
    & go build -trimpath -o (Join-Path $resources 'CloudyHub.exe') ./cmd/cloudy-hub
    if ($LASTEXITCODE -ne 0) { throw 'CloudyHub build failed.' }
    Copy-Item -LiteralPath 'internal\connect\sidecar\controller.mjs','internal\plugin\netease_native_fm.js' -Destination $runtimePath -Force
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $bundle = [IO.Compression.ZipFile]::OpenRead((Join-Path $repo 'internal\app\bundled\netease.zip'))
    try { [IO.Compression.ZipFileExtensions]::ExtractToFile($bundle.GetEntry('index.js'), (Join-Path $runtimePath 'index.js'), $true) } finally { $bundle.Dispose() }
    Copy-Item -Path (Join-Path $PSScriptRoot 'connect-hub\*') -Destination $resources -Force
    Copy-Item -LiteralPath 'LICENSE' -Destination $resources -Force
    & go tool mygo build -platform windows/amd64 -skip-installer -version $Version -o $buildPath
    if ($LASTEXITCODE -ne 0) { throw 'Signed Cloudy build failed.' }
    $manifest = @(Get-ChildItem -LiteralPath $buildPath -Recurse -File -Filter 'update-windows-amd64.json')
    if ($manifest.Count -ne 1) { throw 'Signed update manifest was not generated.' }
    $update = Get-Content -LiteralPath $manifest[0].FullName -Raw | ConvertFrom-Json
    if ($update.version -ne $Version -or !$update.signature2) { throw 'Update manifest is unsigned or has the wrong version.' }
    $archiveName = [Uri]::UnescapeDataString(([Uri]$update.url).Segments[-1])
    $archive = @(Get-ChildItem -LiteralPath $buildPath -Recurse -File -Filter $archiveName)
    if ($archive.Count -ne 1 -or $archive[0].Length -ne $update.size) { throw 'Signed update archive is incomplete.' }
    $stage = Join-Path $buildPath 'windows-amd64'
    $entries = Get-Content -LiteralPath (Join-Path $stage '.mygo-files')
    foreach ($entry in @('Cloudy.exe','CloudyHub.exe','connect-runtime','Start-Hub.cmd','Setup-Hub.cmd')) {
        if ($entries -notcontains $entry) { throw "The update omits $entry" }
    }
    foreach ($entry in @('cloudy-hub.json','home-cloudy-hub.json','hub-server.json')) {
        if (Test-Path -LiteralPath (Join-Path $stage $entry)) { throw 'A pairing file must not be packaged.' }
    }
    New-Item -ItemType Directory -Path $portable | Out-Null
    foreach ($entry in $entries) {
        Copy-Item -LiteralPath (Join-Path $stage $entry) -Destination $portable -Recurse
    }
    Copy-Item -LiteralPath (Join-Path $stage '.mygo-files') -Destination $portable
    $commit = & git rev-parse HEAD
    @('Source commit: ' + $commit, 'Windows x64 signed hub trial ' + $Version) | Set-Content -LiteralPath (Join-Path $portable 'BuildInfo.txt') -Encoding UTF8
    $sevenZip = Get-Command 7z.exe -ErrorAction SilentlyContinue
    $sevenPath = if ($sevenZip) { $sevenZip.Source } elseif (Test-Path -LiteralPath 'D:\7-Zip\7z.exe') { 'D:\7-Zip\7z.exe' } else { $null }
    if ($sevenPath) {
        & $sevenPath a -tzip -mx=5 $zipPath $portable
        if ($LASTEXITCODE -ne 0) { throw 'Portable ZIP creation failed.' }
        & $sevenPath t $zipPath
        if ($LASTEXITCODE -ne 0) { throw 'Portable ZIP validation failed.' }
    } else { [IO.Compression.ZipFile]::CreateFromDirectory($portable, $zipPath, [IO.Compression.CompressionLevel]::Optimal, $true) }
    Write-Host 'Publish the following three files together:'
    Get-Item -LiteralPath $zipPath,$manifest[0].FullName,$archive[0].FullName | Select-Object FullName,Length
} finally {
    $env:MYGO_UPDATER_PRIVATE_KEY = $priorKey
    Pop-Location
}
