$taskName = "MyConnectGoHost"
if (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue) {
    Unregister-ScheduledTask -TaskName $taskName -Confirm:$false
    Write-Host "Disabled auto-start task '$taskName'."
} else {
    Write-Host "Auto-start task '$taskName' was not registered."
}
