$ErrorActionPreference = "Stop"

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($id)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error "Please run PowerShell as Administrator and re-run .\uninstall-service.ps1"
    exit 1
}

$svcName = "MyConnectService"
sc.exe stop $svcName 2>$null | Out-Null
Start-Sleep -Seconds 1
sc.exe delete $svcName 2>$null | Out-Null
Get-Process -Name myconnect-host -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Write-Host "MyConnectService removed cleanly."
