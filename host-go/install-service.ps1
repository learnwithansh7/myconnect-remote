$ErrorActionPreference = "Stop"

# Verify Administrator elevation
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($id)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error "Please run PowerShell as Administrator and re-run .\install-service.ps1"
    exit 1
}

$dir = $PSScriptRoot
$svcExe = Join-Path $dir "myconnect-svc.exe"
$hostExe = Join-Path $dir "myconnect-host.exe"
$svcName = "MyConnectService"

if (-not (Test-Path $svcExe)) { Write-Error "Missing $svcExe"; exit 1 }
if (-not (Test-Path $hostExe)) { Write-Error "Missing $hostExe"; exit 1 }

# Remove old user-level scheduled task if installed so port 8765 doesn't conflict
if (Get-ScheduledTask -TaskName "MyConnectGoHost" -ErrorAction SilentlyContinue) {
    Unregister-ScheduledTask -TaskName "MyConnectGoHost" -Confirm:$false
    Write-Host "Removed old scheduled task MyConnectGoHost."
}

# Stop any existing host/service instance
sc.exe stop $svcName 2>$null | Out-Null
Start-Sleep -Seconds 1
Get-Process -Name myconnect-host -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 1

# Create or recreate service as LocalSystem (Automatic startup + auto-recovery)
sc.exe delete $svcName 2>$null | Out-Null
Start-Sleep -Seconds 1
sc.exe create $svcName binPath= "`"$svcExe`"" start= auto obj= LocalSystem DisplayName= "MyConnect Unattended Host" | Out-Host
sc.exe description $svcName "MyConnect SYSTEM host launcher for Task Manager, UAC, Lock/Login Screen, and post-reboot unattended reconnect." | Out-Null
sc.exe failure $svcName reset= 86400 actions= restart/3000/restart/5000/restart/10000 | Out-Null

# Keep Tailscale connected before user login (unattended mode)
$ts = "C:\Program Files\Tailscale\tailscale.exe"
if (Test-Path $ts) {
    & $ts set --unattended 2>&1 | Out-Host
    Write-Host "Tailscale unattended mode enabled."
}

sc.exe start $svcName | Out-Host
Write-Host ""
Write-Host "MyConnectService installed and started!"
Write-Host "IMPORTANT: Test Win+L (Lock Screen) and Restart PC while sitting at the laptop."
Write-Host "To remove anytime (as Admin), run: .\uninstall-service.ps1"
