#!/bin/bash
# The app's whole path on Windows, in Git Bash: e2e/windows.sh <setup> <pictures>
set -u
setup=$1 pictures=$2
app="$LOCALAPPDATA/Programs/Gitika/gitika.exe"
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
"$setup" &
sleep 12
picture installed
powershell -NoProfile -Command '(New-Object -ComObject WScript.Shell).SendKeys("{ENTER}")' # Finish, with Run Gitika checked
sleep 8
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
python "$here/codex.py" 18081 "$(cygpath -m "$pictures")/codex.jsonl" node "$(cygpath -m "$(npm root -g)")/@openai/codex/bin/codex.js" || failed=1

check() { local what=$1; shift; if "$@"; then echo "ok: $what"; else echo "FAILED: $what"; failed=1; fi; }
sleep 600 | "$app" mcp >/dev/null & # An agent keeps the program open while it is replaced.
"$app"
window update
sleep 10
"$app"
window updated
picture the-new-version
reg add 'HKLM\Software\Policies\Microsoft\Edge' /v HideFirstRunExperience /t REG_DWORD /d 1 /f
window signin
sleep 3
picture browser-sign-in
ls -la "$(dirname "$app")"

"$(dirname "$app")/uninstall.exe" /S
# An agent starts the program again while the uninstaller disconnects it.
runs() { tasklist | grep -qi gitika.exe; }
for _ in $(seq 60); do runs || break; done
for _ in $(seq 60); do runs && break; done
sleep 600 | "$app" mcp >/dev/null &
sleep 30
picture removed
gone() { ! "$@" | grep -i gitika; }
check "the program is gone" gone find "$LOCALAPPDATA/Programs" -iname '*gitika*'
check "the app ended" gone tasklist
check "Claude Code has no hook of it" gone cat ~/.claude/settings.json
check "Claude Code has no server of it" gone "$claude" mcp list
check "Codex has no hook of it" gone cat ~/.codex/hooks.json
check "Codex has no server of it" gone cat ~/.codex/config.toml
check "nothing starts at login" gone reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run'
check "Windows does not list it" gone reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall'
check "a person without administrator rights installs and removes it" \
  powershell -NoProfile -File "$(cygpath -m "$here/ordinary-user.ps1")" "$(cygpath -w "$setup")"
exit $failed
