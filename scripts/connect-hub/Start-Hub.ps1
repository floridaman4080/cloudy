$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
$exe = Join-Path $root 'CloudyHub.exe'
$config = Join-Path $root 'hub-server.json'
if (!(Test-Path -LiteralPath $config)) { throw 'Run Setup-Hub.cmd on the company computer first.' }
$running = Get-Process CloudyHub -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe }
if ($running) { Write-Host 'Cloudy Hub is running.'; return }
$logDir = Join-Path $env:LOCALAPPDATA 'CloudyHub'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
Start-Process -FilePath $exe -ArgumentList @('-config', ('"' + $config + '"')) -WorkingDirectory $root -WindowStyle Hidden `
    -RedirectStandardOutput (Join-Path $logDir 'stdout.log') -RedirectStandardError (Join-Path $logDir 'stderr.log')
