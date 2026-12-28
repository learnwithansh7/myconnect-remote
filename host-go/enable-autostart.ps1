$ErrorActionPreference = "Stop"
$exe = Join-Path $PSScriptRoot "myconnect-host.exe"
if (-not (Test-Path $exe)) {
    Write-Error "Executable not found: $exe"
    exit 1
}

$taskName = "MyConnectGoHost"
$action = New-ScheduledTaskAction -Execute $exe -WorkingDirectory (Split-Path $exe)
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -Hidden -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)

Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Settings $settings -Force | Out-Null
Write-Host "Enabled silent auto-start task '$taskName' for $env:USERNAME."
Write-Host "To disable anytime, run: .\disable-autostart.ps1"
