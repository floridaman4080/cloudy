param([string]$TailscaleIP, [int]$Port = 8765, [switch]$NoStartup)
$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
if (!(Test-Path -LiteralPath (Join-Path $root 'CloudyHub.exe'))) { throw 'CloudyHub.exe must be beside this script.' }
$hubServerConfigPath = Join-Path $root 'hub-server.json'
$companyClientConfigPath = Join-Path $root 'cloudy-hub.json'
$homeClientConfigPath = Join-Path $root 'home-cloudy-hub.json'
if ((Test-Path -LiteralPath $hubServerConfigPath) -or (Test-Path -LiteralPath $companyClientConfigPath) -or (Test-Path -LiteralPath $homeClientConfigPath)) {
    throw 'Hub configuration already exists. Keep the paired files and use Start-Hub.cmd.'
}
if (!$TailscaleIP) {
    $TailscaleIP = Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.InterfaceAlias -like '*Tailscale*' -and $_.IPAddress -match '^100\.' } |
        Select-Object -First 1 -ExpandProperty IPAddress
}
if (!$TailscaleIP) { $TailscaleIP = Read-Host 'Company Tailscale IPv4 (100.x.x.x)' }
$ip = [Net.IPAddress]::Parse($TailscaleIP)
$bytes = $ip.GetAddressBytes()
if ($bytes.Length -ne 4 -or $bytes[0] -ne 100 -or $bytes[1] -lt 64 -or $bytes[1] -gt 127) { throw 'A Tailscale IPv4 in 100.64.0.0/10 is required.' }
if ($Port -lt 1024 -or $Port -gt 65535) { throw 'Invalid listening port.' }
function New-PairToken {
    $buffer = [byte[]]::new(32)
    $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $rng.GetBytes($buffer) } finally { $rng.Dispose() }
    return ([BitConverter]::ToString($buffer)).Replace('-', '').ToLowerInvariant()
}
function Write-Config([string]$path, $data) {
    $json = $data | ConvertTo-Json -Depth 8
    [IO.File]::WriteAllText($path, $json, [Text.UTF8Encoding]::new($false))
}
$companyToken = New-PairToken
$homeToken = New-PairToken
# Use Unicode escapes so Windows PowerShell 5.1 can also read this script.
$companyName = -join ([char[]]@(0x516c,0x53f8,0x7535,0x8111))
$homeName = -join ([char[]]@(0x5bb6,0x91cc,0x7535,0x8111))
Write-Config $hubServerConfigPath @{listen=@("127.0.0.1:$Port", "${TailscaleIP}:$Port"); devices=@(
    @{id='company'; name=$companyName; token=$companyToken},
    @{id='home'; name=$homeName; token=$homeToken}
)}
Write-Config $companyClientConfigPath @{url="ws://127.0.0.1:$Port/connect"; device='company'; token=$companyToken}
Write-Config $homeClientConfigPath @{url="ws://${TailscaleIP}:$Port/connect"; device='home'; token=$homeToken}

& (Join-Path $root 'CloudyHub.exe') -check
if ($LASTEXITCODE -ne 0) { throw 'Hub configuration/runtime check failed.' }
if (!$NoStartup) {
    $launcher = Join-Path $root 'Start-Hub.ps1'
    $startup = [Environment]::GetFolderPath('Startup')
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path $startup 'Cloudy Hub.lnk'))
    $link.TargetPath = (Get-Command powershell.exe).Source
    $link.Arguments = '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $launcher + '"'
    $link.WorkingDirectory = $root
    $link.Save()
}
& (Join-Path $root 'Start-Hub.ps1')
Write-Host 'Company setup complete. Copy home-cloudy-hub.json to the home Cloudy folder as cloudy-hub.json.'
Write-Host "Home address: ${TailscaleIP}:$Port"
