param([Parameter(Mandatory=$true)][string]$ManifestPath)
$ErrorActionPreference='Stop'
$repo=Split-Path -Parent $PSScriptRoot
$file=Get-Item -LiteralPath $ManifestPath
$manifest=Get-Content -LiteralPath $file.FullName -Raw | ConvertFrom-Json
if ($manifest.version -notmatch '^\d+\.\d+\.\d+-hub\.\d+$' -or !$manifest.signature2) { throw 'Expected a signed hub trial update manifest.' }
$remoteUrl=& git -C $repo remote get-url origin
if ($remoteUrl -ne 'https://github.com/floridaman4080/cloudy.git') { throw 'Unexpected release repository.' }
# Only advance the feed after confirming the same manifest is published at
# the immutable release URL. This endpoint does not use the Releases API.
$publishedUrl='https://github.com/floridaman4080/cloudy/releases/download/trial/' + $manifest.version + '/update-windows-amd64.json'
$download=Join-Path ([IO.Path]::GetTempPath()) ('cloudy-manifest-' + [Guid]::NewGuid() + '.json')
try {
    Invoke-WebRequest -UseBasicParsing -Uri $publishedUrl -OutFile $download -TimeoutSec 30
    if ((Get-FileHash -LiteralPath $download).Hash -ne (Get-FileHash -LiteralPath $file.FullName).Hash) { throw 'Published manifest is different.' }
} finally { if (Test-Path -LiteralPath $download) { Remove-Item -LiteralPath $download } }
$ref='refs/heads/hub-update-feed'
$previous=& git -C $repo ls-remote --heads origin $ref
if ($LASTEXITCODE -ne 0) { throw 'Cannot inspect remote feed.' }
$parentArgs=@()
if ($previous) {
    & git -C $repo fetch origin $ref
    if ($LASTEXITCODE -ne 0) { throw 'Cannot fetch previous feed.' }
    $parent=(& git -C $repo rev-parse FETCH_HEAD).Trim()
    $parentArgs=@('-p',$parent)
}
$blob=(& git -C $repo hash-object -w -- $file.FullName).Trim()
if ($LASTEXITCODE -ne 0) { throw 'Cannot store manifest blob.' }
$tree=("100644 blob $blob`tupdate-windows-amd64.json" | git -C $repo mktree).Trim()
if ($LASTEXITCODE -ne 0) { throw 'Cannot create feed tree.' }
$commit=(& git -C $repo commit-tree $tree @parentArgs -m ('Publish signed hub update ' + $manifest.version)).Trim()
if ($LASTEXITCODE -ne 0) { throw 'Cannot create feed commit.' }
& git -C $repo push origin "${commit}:$ref"
if ($LASTEXITCODE -ne 0) { throw 'Cannot publish feed; check for concurrent updates.' }
& git -C $repo ls-remote --heads origin $ref
