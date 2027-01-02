# Ends the app, but none of the programs agents started from the same file, and starts it again.
$all = Get-CimInstance Win32_Process -Filter "Name='gitika.exe'"
$app = $all | Where-Object { $_.CommandLine -notmatch ' (mcp|hook)\b' }
if (-not $app) { exit 1 }
$app | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
Start-Process $app[0].ExecutablePath
Start-Sleep 8
