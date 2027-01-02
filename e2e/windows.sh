#!/bin/bash
# The app's whole path on Windows, in Git Bash: e2e/windows.sh <setup> <pictures>
set -u
setup=$1 pictures=$2
app="$LOCALAPPDATA/Programs/Gitika/gitika.exe"
here=$(dirname "$0")
forge=http://127.0.0.1:18081
mkdir -p "$pictures"
pictures=$(realpath "$pictures")
export PYTHONIOENCODING=utf-8 WSL_UTF8=1 MSYS2_ARG_CONV_EXCL='*'
# WSL complains of a drive it cannot see whenever it starts a program.
export PATH="$PATH:/q/tools"
for root in HKCU HKLM; do
  reg add "$root\\Software\\Policies\\Microsoft\\Edge\\WebView2\\AdditionalBrowserArguments" /v gitika.exe /d --remote-debugging-port=9222 /f
done

picture() { powershell -NoProfile -File "$(cygpath -m "$here/screen.ps1")" "$(cygpath -w "$pictures/$1.png")"; }
launch() { "$app" >>"$pictures/app.log" 2>&1 & sleep 8; }
window() { node "$here/window.js" 9222 "$1" "$(cygpath -m "$pictures")" "$forge" || failed=1; }

check() { local what=$1; shift; if "$@"; then echo "ok: $what"; else echo "FAILED: $what"; failed=1; fi; }
gone() { ! "$@" | grep -i gitika; }
# The keys come from the system: those of the debugging port reach the page past the window, which may take them first.
click() { powershell -NoProfile -File "$(cygpath -m "$here/click.ps1")" "$1" "$2"; }
key() { powershell -NoProfile -Command "(New-Object -ComObject WScript.Shell).SendKeys('$1')"; sleep 1; }
shown() { powershell -NoProfile -Command 'exit [int]((Get-Process gitika).MainWindowHandle -eq 0)'; }
hidden() { ! shown; }
# Escape closes what is open and keeps the window, and the last one hides it: a window that hides or keeps the thing open
# fails one of them.
escapes() { # <step of window.js> <things open, one over the other>
  "$app"
  sleep 3
  click 880 122 # The empty part of the toolbar: only a click gives a window the keyboard here.
  window "$1"
  picture "escape-$1"
  for _ in $(seq "$2"); do
    key '{ESC}'
    check "escape with $1 open keeps the window" shown
  done
  key '{ESC}'
  check "escape after $1 hides the window" hidden
}

# What a person does first: opens the window from the bell, touches nothing in it and presses Escape.
bell_escapes() {
  for time in first second; do
    click 805 744
    sleep 2
    check "the bell opens the window, $time time" shown
    picture "bell-$time"
    key '{ESC}'
    check "escape hides the window the bell opened, $time time" hidden
  done
}

failed=0
python "$here/forge.py" 18081 >"$pictures/forge.log" 2>&1 &
python "$here/models.py" 18080 &
"$setup" &
sleep 12
picture installed
powershell -NoProfile -Command '(New-Object -ComObject WScript.Shell).SendKeys("{ENTER}")' # Finish, with Run Gitika checked
sleep 8
picture started
# Windows lists the bell some time after it was added.
powershell -NoProfile -Command 'foreach ($try in 1..30) {
  $bell = Get-ChildItem "HKCU:\Control Panel\NotifyIconSettings" | Where-Object { (Get-ItemProperty $_.PSPath).ExecutablePath -like "*gitika*" }
  if ($bell) { break }
  Start-Sleep 1
}
$bell | ForEach-Object { Set-ItemProperty $_.PSPath IsPromoted 1; Get-ItemProperty $_.PSPath }'
"$app"
sleep 3
picture second-launch-opens-the-window
window account
picture account-added
cmdkey /list | grep -i -A3 gitika
taskkill /F /IM gitika.exe
launch
bell_escapes
"$app"
window restarted
escapes nothing 0
escapes row-menu 1
escapes quick-links 1
escapes rule-editor 1
escapes help-over-rule-editor 2
escapes help 1
# Only now: what WSL starts takes the keyboard from the setup. Its welcome would cover the pictures.
reg add 'HKCU\Software\Microsoft\Windows\CurrentVersion\Lxss' /v OOBEComplete /t REG_DWORD /d 1 /f
wsl.exe --install Ubuntu-24.04 --no-launch >"$pictures/wsl.log" 2>&1
in_wsl() { wsl.exe -d Ubuntu-24.04 --cd '~' -e "$@"; }
source=$(wsl.exe -d Ubuntu-24.04 -e wslpath -u "$(cygpath -w "$(realpath "$here")")")
in_wsl bash "$source/wsl.sh" >>"$pictures/wsl.log" 2>&1
check "WSL has agents" [ $? = 0 ]
wsl.exe --terminate Ubuntu-24.04
"$app"
window connect
# The agents there talk to the made-up models too, and this keeps the distribution running.
in_wsl python3 "$source/models.py" 18080 &
sleep 5
window found-later
reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' | grep -i gitika || failed=1
picture agents-connected
cp ~/.claude/settings.json "$pictures/claude-settings.json"
cp ~/.codex/hooks.json "$pictures/codex-hooks.json"
claude=$(cygpath -w "$(npm root -g)/@anthropic-ai/claude-code/bin/claude.exe")
python "$here/claude.py" 18081 "$(cygpath -m "$pictures")/claude.jsonl" "$claude" || failed=1
window refresh
sleep 4
picture notification
# The runner keeps notifications quiet; the notification centre still lists them.
explorer ms-actioncenter:
sleep 4
picture notification-centre
python "$here/codex.py" 18081 "$(cygpath -m "$pictures")/codex.jsonl" node "$(cygpath -m "$(npm root -g)")/@openai/codex/bin/codex.js" || failed=1

# The same agents inside WSL, two sessions of Claude Code at once. An interactive shell finds them, as in a terminal.
export WSLENV=ANTHROPIC_BASE_URL:ANTHROPIC_API_KEY:CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC:ENABLE_TOOL_SEARCH
inside=(wsl.exe -d Ubuntu-24.04 --cd '~' -e bash -lic 'exec "$@"' bash)
"${inside[@]}" cat .claude/settings.json .codex/hooks.json .codex/config.toml
python "$here/claude.py" 18081 "$(cygpath -m "$pictures")/claude-wsl-second.jsonl" "${inside[@]}" claude &
second=$!
RESTART="powershell -NoProfile -File $(cygpath -m "$here/restart.ps1")" \
  python "$here/claude.py" 18081 "$(cygpath -m "$pictures")/claude-wsl.jsonl" "${inside[@]}" claude || failed=1
wait $second || failed=1
python "$here/codex.py" 18081 "$(cygpath -m "$pictures")/codex-wsl.jsonl" "${inside[@]}" codex || failed=1
"${inside[@]}" python3 "$source/sync.py" "$forge/octo-org/rocket/pull/12" || failed=1

# The person moves the settings of both agents, with the hooks they have then.
in_wsl sh -c 'mkdir "$HOME/moved settings" && cp -r .claude "$HOME/moved settings/claude" && cp -r .codex "$HOME/moved settings/codex"
  for file in claude/settings.json codex/hooks.json; do cp .own-hooks.json "$HOME/moved settings/$file"; done
  rm -f "$HOME/moved settings/codex/config.toml"
  echo "export CLAUDE_CONFIG_DIR=\"\$HOME/moved settings/claude\" CODEX_HOME=\"\$HOME/moved settings/codex\"" >>.bashrc'
"$app"
window moved
picture agents-with-moved-settings
python "$here/claude.py" 18081 "$(cygpath -m "$pictures")/claude-wsl-moved.jsonl" "${inside[@]}" claude || failed=1
python "$here/codex.py" 18081 "$(cygpath -m "$pictures")/codex-wsl-moved.jsonl" "${inside[@]}" codex || failed=1
sleep 15
check "nothing of the ended sessions runs on" gone powershell -NoProfile -Command \
  "Get-CimInstance Win32_Process -Filter \"Name='gitika.exe'\" | Where-Object CommandLine -match ' (mcp|hook)' | ForEach-Object CommandLine"

sleep 600 | "$app" mcp >/dev/null & # An agent keeps the program open while it is replaced.
"$app"
window update
sleep 10
"$app"
window updated
picture the-new-version
ls -la "$(dirname "$app")"

# Stopped, as it is once nobody works there. For a moment it alone has the agents.
wsl.exe --terminate Ubuntu-24.04
mkdir hidden && mv "$(npm prefix -g)"/{claude,codex}* hidden
window stopped
mv hidden/* "$(npm prefix -g)"
# An agent starts the program again while it is being removed.
(sleep 4; sleep 600 | "$app" mcp >/dev/null) &
"$(dirname "$app")/uninstall.exe" /S
# An agent starts the program again while the uninstaller disconnects it.
runs() { tasklist | grep -qi gitika.exe; }
for _ in $(seq 60); do runs || break; done
for _ in $(seq 60); do runs && break; done
sleep 600 | "$app" mcp >/dev/null &
sleep 30
picture removed
check "the program is gone" gone find "$LOCALAPPDATA/Programs" -iname '*gitika*'
check "the app ended" gone tasklist
check "Claude Code has no hook of it" gone cat ~/.claude/settings.json
check "Claude Code has no server of it" gone "$claude" mcp list
check "Codex has no hook of it" gone cat ~/.codex/hooks.json
check "Codex has no server of it" gone cat ~/.codex/config.toml
check "Claude Code in WSL has no server of it" gone "${inside[@]}" claude mcp list
check "Claude Code in WSL has no server of it left where its settings were before" gone "${inside[@]}" env -u CLAUDE_CONFIG_DIR claude mcp list
for folder in . 'moved settings'; do
  dot=; [ "$folder" != . ] || dot=.
  check "the agents in WSL have nothing else of it in $folder" gone in_wsl cat "$folder/${dot}claude/settings.json" "$folder/${dot}codex/hooks.json" "$folder/${dot}codex/config.toml"
  check "Claude Code in WSL keeps its own hook in $folder" in_wsl grep -q of-the-person "$folder/${dot}claude/settings.json"
  check "Codex in WSL keeps its own hook in $folder" in_wsl grep -q of-the-person "$folder/${dot}codex/hooks.json"
done
check "nothing starts at login" gone reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run'
check "Windows does not list it" gone reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall'
check "a person without administrator rights installs and removes it" \
  powershell -NoProfile -File "$(cygpath -m "$here/ordinary-user.ps1")" "$(cygpath -w "$setup")"
exit $failed
