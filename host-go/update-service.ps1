$ErrorActionPreference = "Stop"

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($id)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error "Please run this in Administrator PowerShell!"
    exit 1
}

$dir = $PSScriptRoot
$newExe = Join-Path $dir "myconnect-host-new.exe"
$dstExe = Join-Path $dir "myconnect-host.exe"
$newSvc = Join-Path $dir "myconnect-svc-new.exe"
$dstSvc = Join-Path $dir "myconnect-svc.exe"

if (-not (Test-Path $newExe) -and -not (Test-Path $newSvc)) {
    Write-Error "No new binaries found to update."
    exit 1
}

Write-Host "Stopping MyConnectService..."
sc.exe stop MyConnectService 2>$null | Out-Null
Start-Sleep -Seconds 2
Get-Process -Name myconnect-host -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 1

if (Test-Path $newExe) {
    Move-Item -Force $newExe $dstExe
    Write-Host "Updated myconnect-host.exe"
}
if (Test-Path $newSvc) {
    Move-Item -Force $newSvc $dstSvc
    Write-Host "Updated myconnect-svc.exe"
}

sc.exe start MyConnectService | Out-Host
Start-Sleep -Seconds 3

$h = Invoke-WebRequest -UseBasicParsing -Uri "http://127.0.0.1:8765/api/health" -TimeoutSec 6
Write-Host "HEALTH: $($h.Content)"
