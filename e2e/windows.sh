#!/bin/bash
# The app's whole path on Windows, in Git Bash: e2e/windows.sh <app> <pictures>
set -u
app=$1 pictures=$2
here=$(dirname "$0")
forge=http://127.0.0.1:18081
mkdir -p "$pictures"
export WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=9222 PYTHONIOENCODING=utf-8

picture() { powershell -NoProfile -File "$here/screen.ps1" "$(cygpath -w "$pictures/$1.png")"; }
launch() { "$app" >>"$pictures/app.log" 2>&1 & running=$!; sleep 8; }
window() { node "$here/window.js" 9222 "$1" "$pictures" "$forge" || failed=1; }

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
cmdkey //list | grep -i -A3 gitika
taskkill //F //IM gitika.exe
launch
"$app"
window restarted
window connect
picture agents-connected
cp ~/.claude/settings.json "$pictures/claude-settings.json"
cp ~/.codex/hooks.json "$pictures/codex-hooks.json"
claude=$(cygpath -w "$(npm root -g)/@anthropic-ai/claude-code/bin/claude.exe")
python "$here/claude.py" "$claude" 18081 "$pictures/claude.jsonl" || failed=1
window refresh
sleep 4
picture notification
tasklist | grep -i gitika
exit $failed
