# Installs and removes Gitika as a person without administrator rights: ordinary-user.ps1 <setup>
$password = "Rocket-" + [guid]::NewGuid()
$credential = New-Object PSCredential "jane", (ConvertTo-SecureString $password -AsPlainText -Force)
New-LocalUser jane -Password $credential.Password | Add-LocalGroupMember -Group Users -ErrorAction SilentlyContinue
Copy-Item $args[0] C:\Users\Public\setup.exe
$folder = "C:\Users\jane\AppData\Local\Programs\Gitika"
Start-Process C:\Users\Public\setup.exe /S -Credential $credential -LoadUserProfile -WorkingDirectory C:\Users\Public -Wait
Get-ChildItem $folder | Out-Host
if (-not (Test-Path "$folder\gitika.exe")) { exit 1 }
Start-Process "$folder\uninstall.exe" /S -Credential $credential -LoadUserProfile -WorkingDirectory C:\Users\Public -Wait
Start-Sleep 15
if (Test-Path $folder) { exit 1 }
