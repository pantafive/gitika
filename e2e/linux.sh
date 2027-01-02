#!/bin/bash
# The app's whole path on Linux, inside a session bus: dbus-run-session -- e2e/linux.sh <desktop> <app> <pictures>
# <folder of the next version>
set -u
desktop=$1 app=$2 pictures=$3 new=${4:-}
here=$(dirname "$0")
forge=http://127.0.0.1:18081
mkdir -p "$pictures"
pictures=$(realpath "$pictures")
export XDG_CURRENT_DESKTOP=$desktop

picture() {
  if [ "$desktop" = GNOME ]; then
    gdbus call --session --dest org.gnome.Shell.Screenshot --object-path /org/gnome/Shell/Screenshot \
      --method org.gnome.Shell.Screenshot.Screenshot false false "$pictures/$1.png"
  else
    import -window root "$pictures/$1.png"
  fi
}
# The web view shows nothing to accessibility tools under X, so the window is driven by the keyboard and by places in it.
click() {
  local id
  id=$(xdotool search --onlyvisible --class gitika | tail -1)
  xdotool mousemove --window "$id" "$1" "$2" sleep 0.2 click 1 sleep 0.5
}
check() { # <what> <command>: waits up to 30 s for the command to succeed
  local what=$1; shift
  for _ in $(seq 60); do
    if "$@" >/dev/null 2>&1; then echo "ok: $what"; return; fi
    sleep 0.5
  done
  echo "FAILED: $what"; failed=1
}
shown() { xdotool search --onlyvisible --class gitika; }
hidden() { ! shown; }
# Escape closes what is open and keeps the window, and the last one hides it: a window that hides or keeps the thing open
# fails one of them.
escapes() { # <what is open> <how many things, one over the other>
  picture "escape-${1// /-}"
  for _ in $(seq "$2"); do
    xdotool key Escape sleep 1
    if shown >/dev/null; then echo "ok: escape with $1 open keeps the window"; else echo "FAILED: escape with $1 open keeps the window"; failed=1; fi
  done
  xdotool key Escape
  check "escape after $1 hides the window" hidden
  "$app"
  sleep 2
}
by_the_bell() { # <x of the bell> <place> <place the first time>
  local x=${2#* }
  x=${x%,*}
  [ "$2" = "$3" ] && [ "$x" -le "$1" ] && [ "$1" -le $((x + 460)) ]
}
# What a person does first: opens the window from the bell, touches nothing in it and presses Escape.
bell_escapes() { # <where the bell is>
  local place first=
  for time in first second third; do
    xdotool mousemove "$@" click 1 sleep 2
    check "the bell opens the window, $time time" shown
    place=$(xdotool search --onlyvisible --class gitika getwindowgeometry | grep -o 'Position: [0-9]*,[0-9]*')
    first=${first:-$place}
    check "the window is by the bell at $1,$2, $time time: $place" by_the_bell "$1" "$place" "$first"
    picture "bell-$time"
    xdotool key Escape
    check "escape hides the window the bell opened, $time time" hidden
  done
}
# The one review the comment of the agents' scenario asks for.
counted() {
  dbus-send --session --print-reply --dest="org.kde.StatusNotifierItem-$running-1" /StatusNotifierItem \
    org.freedesktop.DBus.Properties.Get string:org.kde.StatusNotifierItem string:ToolTip | grep "1 needs you"
}
failed=0
launch() { "$app" >>"$pictures/app.log" 2>&1 & running=$!; sleep 5; }

case $desktop in
GNOME)
  [ "${INDICATOR:-}" ] && gsettings set org.gnome.shell enabled-extensions "['ubuntu-appindicators@ubuntu.com']"
  gsettings set org.gnome.shell welcome-dialog-last-shown-version 999
  gnome-shell --headless --unsafe-mode --virtual-monitor 1280x800 --wayland-display gitika-e2e >"$pictures/desktop.log" 2>&1 &
  export WAYLAND_DISPLAY=gitika-e2e XDG_SESSION_TYPE=wayland
  sleep 10
  gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval 'Main.overview.hide()'
  ;;
*)
  export DISPLAY=:77 GDK_BACKEND=x11
  [ "$desktop" = KDE ] && export KDE_FULL_SESSION=true KDE_SESSION_VERSION=5 # Else there is no tray.
  Xvfb :77 -screen 0 1280x800x24 >/dev/null 2>&1 &
  sleep 1
  dbus-update-activation-environment --all
  case $desktop in
  XFCE)
    mkdir -p ~/.config/xfce4/xfconf/xfce-perchannel-xml
    cp /etc/xdg/xfce4/panel/default.xml ~/.config/xfce4/xfconf/xfce-perchannel-xml/xfce4-panel.xml
    (xfwm4 & xfdesktop & xfce4-panel & /usr/lib/x86_64-linux-gnu/xfce4/notifyd/xfce4-notifyd &) >"$pictures/desktop.log" 2>&1
    ;;
  KDE) (kwin_x11 & kded5 & /usr/lib/x86_64-linux-gnu/libexec/kactivitymanagerd & plasmashell &) >"$pictures/desktop.log" 2>&1 ;;
  none) openbox >"$pictures/desktop.log" 2>&1 & ;;
  esac
  sleep 8
  ;;
esac
[ "$desktop" = none ] || printf e2e | gnome-keyring-daemon --unlock --components=secrets >/dev/null

launch
picture started
"$app" >>"$pictures/app.log" 2>&1
sleep 3
picture second-launch-opens-the-window
check "the app runs" kill -0 $running
if [ "$desktop" = GNOME ]; then
  gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval 'Main.messageTray._bannerBin.hide()'
  picture second-launch-opens-the-window
  kill $running
  exit $failed
fi

python3 "$here/forge.py" 18081 >"$pictures/forge.log" 2>&1 &
python3 "$here/models.py" 18080 &
click 230 127 # Add account
xdotool key --delay 60 Tab Tab Tab Return Tab Tab # Use a token instead, Server
xdotool type --delay 15 $forge
xdotool key --delay 60 Tab Tab
xdotool type --delay 15 ghp-example
picture add-account
xdotool key Return
if [ "$desktop" = none ]; then
  sleep 5
  picture account-without-a-keyring
  wait $running
  exit $failed
fi
check "the account is added" grep -q jane-doe ~/.config/gitika/settings.json
check "the token is in the keyring" secret-tool search service gitika
sleep 2
picture account
kill $running
wait $running
: >"$pictures/forge.log"
launch
check "the token survives a restart" grep -q "GET /api/v3/notifications" "$pictures/forge.log"
if [ "$desktop" = XFCE ]; then # the bell in the default panel
  xdotool mousemove 1113 13 click 3 sleep 1
  picture tray-menu
  xdotool key Escape sleep 1
  bell_escapes 1113 13
  xfconf-query -c xfce4-panel -p /panels/panel-1/position -s 'p=8;x=0;y=0' # The panel at the bottom.
  sleep 2
  bell_escapes 1113 787
  xfconf-query -c xfce4-panel -p /panels/panel-1/position -s 'p=6;x=0;y=0'
  sleep 2
else
  bell_escapes 1064 778
fi
"$app"
sleep 2
xdotool key ctrl+2 sleep 1
picture after-restart
escapes nothing 0
click 420 192 # More on the first row
escapes "the menu of a row" 1
click 436 26
escapes "quick links" 1
click 80 145 # All repositories
escapes "a select" 1
xdotool key ctrl+3 sleep 1
click 400 82 # New rule
escapes "the rule editor" 1
click 400 82
click 108 200 # Applies to
escapes "help over the rule editor" 2
xdotool key ctrl+4 sleep 1
click 114 82
escapes help 1
xdotool key ctrl+4 sleep 1
click 374 246 # Connect Claude Code
check "Claude Code has the hooks" grep -q gitika ~/.claude/settings.json
check "Claude Code has the server" claude mcp get gitika
sleep 3
click 374 246 # Disconnect it
check "a disconnected Claude Code has no hook" sh -c '! grep gitika ~/.claude/settings.json'
check "a disconnected Claude Code has no server" sh -c '! claude mcp list | grep gitika'
sleep 3
click 374 246 # Connect it again
check "Claude Code has the hooks again" grep -q gitika ~/.claude/settings.json
sleep 3
click 374 312 # Connect Codex
check "Codex has the hooks" grep -q gitika ~/.codex/hooks.json
sleep 3
click 400 490 # Open at login
check "the app starts at login" grep -r /usr/bin/gitika ~/.config/autostart
picture agents-connected
python3 "$here/claude.py" claude 18081 "$pictures/claude.jsonl" || failed=1
python3 "$here/codex.py" 18081 "$pictures/codex.jsonl" codex || failed=1
xdotool key ctrl+r sleep 3
picture notification
check "the tray shows the count" counted
[ "$desktop" = XFCE ] || exit $failed

picture a-new-version
sudo apt-get install -y "$new"/*.deb >/dev/null
is_new() { ! readlink /proc/$running/exe | grep deleted; }
xdotool key Escape
check "the app runs on as the next version" is_new
sleep 5
check "the tray shows the count after a restart" counted
"$app"
xdotool sleep 2 key ctrl+4 sleep 2
picture the-new-version

sudo apt-get remove -y gitika >/dev/null
check "the app ended" sh -c "! kill -0 $running"
check "Claude Code has no hook of it" sh -c '! grep gitika ~/.claude/settings.json'
check "Claude Code has no server of it" sh -c '! claude mcp list | grep gitika'
check "Codex has no hook of it" sh -c '! grep gitika ~/.codex/hooks.json'
check "Codex has no server of it" sh -c '! codex mcp list | grep gitika'
check "nothing starts at login" sh -c '! ls ~/.config/autostart | grep gitika'
exit $failed
