#!/bin/bash
# The app's whole path on Linux, inside a session bus: dbus-run-session -- e2e/linux.sh <desktop> <app> <pictures>
set -u
desktop=$1 app=$2 pictures=$3
here=$(dirname "$0")
forge=http://127.0.0.1:18081
mkdir -p "$pictures"
pictures=$(realpath "$pictures")
export XDG_CURRENT_DESKTOP=$desktop GTK_A11Y=atspi

picture() {
  if [ "$desktop" = GNOME ]; then
    gdbus call --session --dest org.gnome.Shell.Screenshot --object-path /org/gnome/Shell/Screenshot \
      --method org.gnome.Shell.Screenshot.Screenshot false false "$pictures/$1.png"
  else
    import -window root "$pictures/$1.png"
  fi
}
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
  Xvfb :77 -screen 0 1280x800x24 >/dev/null 2>&1 &
  sleep 1
  dbus-update-activation-environment --all
  case $desktop in
  XFCE)
    mkdir -p ~/.config/xfce4/xfconf/xfce-perchannel-xml
    cp /etc/xdg/xfce4/panel/default.xml ~/.config/xfce4/xfconf/xfce-perchannel-xml/xfce4-panel.xml
    (xfwm4 & xfdesktop & xfce4-panel & /usr/lib/x86_64-linux-gnu/xfce4/notifyd/xfce4-notifyd &) >"$pictures/desktop.log" 2>&1
    ;;
  KDE) (kwin_x11 & /usr/lib/x86_64-linux-gnu/libexec/kactivitymanagerd & plasmashell &) >"$pictures/desktop.log" 2>&1 ;;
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
if [ "$desktop" = GNOME ]; then
  kill $running
  exit
fi

python3 "$here/forge.py" 18081 >"$pictures/forge.log" 2>&1 &
python3 "$here/models.py" 18080 &
if [ "$desktop" = none ]; then
  python3 "$here/window.py" "$pictures" refused $forge
  exit
fi
failed=0
python3 "$here/window.py" "$pictures" account $forge || failed=1
kill $running
wait $running
launch
"$app"
python3 "$here/window.py" "$pictures" restarted || failed=1
[ "$desktop" = XFCE ] || exit $failed

"$app"
python3 "$here/window.py" "$pictures" connect || failed=1
cp ~/.claude/settings.json "$pictures/claude-settings.json"
cp ~/.codex/hooks.json "$pictures/codex-hooks.json"
python3 "$here/claude.py" claude 18081 "$pictures/claude.jsonl" || failed=1
xdotool mousemove 20 700 click 1
sleep 65
picture notification
exit $failed
