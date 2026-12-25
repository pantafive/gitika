#!/bin/bash
# The app's whole path on Windows, in Git Bash: e2e/windows.sh <app> <pictures>
set -u
app=$1 pictures=$2
here=$(dirname "$0")
forge=http://127.0.0.1:18081
mkdir -p "$pictures"
pictures=$(realpath "$pictures")
export PYTHONIOENCODING=utf-8 MSYS2_ARG_CONV_EXCL='*'
for root in HKCU HKLM; do
  reg add "$root\\Software\\Policies\\Microsoft\\Edge\\WebView2\\AdditionalBrowserArguments" /v gitika.exe /d --remote-debugging-port=9222 /f
done

picture() { powershell -NoProfile -File "$(cygpath -m "$here/screen.ps1")" "$(cygpath -w "$pictures/$1.png")"; }
launch() { "$app" >>"$pictures/app.log" 2>&1 & sleep 8; }
window() { node "$here/window.js" 9222 "$1" "$(cygpath -m "$pictures")" "$forge" || failed=1; }

failed=0
python "$here/forge.py" 18081 >"$pictures/forge.log" 2>&1 &
python "$here/models.py" 18080 &
launch
picture started
powershell -NoProfile -Command 'Get-ChildItem "HKCU:\Control Panel\NotifyIconSettings" | Where-Object { (Get-ItemProperty $_.PSPath).ExecutablePath -like "*gitika*" } | ForEach-Object { Set-ItemProperty $_.PSPath IsPromoted 1; Get-ItemProperty $_.PSPath }'
"$app"
sleep 3
picture second-launch-opens-the-window
window account
picture account-added
cmdkey /list | grep -i -A3 gitika
taskkill /F /IM gitika.exe
launch
"$app"
window restarted
window connect
reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' | grep -i gitika || failed=1
picture agents-connected
cp ~/.claude/settings.json "$pictures/claude-settings.json"
cp ~/.codex/hooks.json "$pictures/codex-hooks.json"
claude=$(cygpath -w "$(npm root -g)/@anthropic-ai/claude-code/bin/claude.exe")
python "$here/claude.py" "$claude" 18081 "$(cygpath -m "$pictures")/claude.jsonl" || failed=1
window refresh
sleep 4
picture notification
# The runner keeps notifications quiet; the notification centre still lists them.
explorer ms-actioncenter:
sleep 4
picture notification-centre
tasklist | grep -i gitika
exit $failed
