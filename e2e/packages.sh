#!/bin/bash
# Installs, updates and removes the package on a bare system in a container, without a tray and without a keyring:
# e2e/packages.sh <folder of the old package> <folder of the new one> <pictures>
set -u
old=$1 new=$2 pictures=$3
tools="python3 xdotool openbox dbus-x11 procps"
if command -v dnf >/dev/null; then
  add() { dnf install -y -q "$@" >/dev/null; }
  remove() { dnf remove -y -q gitika >/dev/null; }
  add $tools ImageMagick xorg-x11-server-Xvfb util-linux
  kind=rpm
else
  export DEBIAN_FRONTEND=noninteractive
  add() { apt-get install -y -qq "$@" >/dev/null; }
  remove() { apt-get remove -y -qq gitika >/dev/null; }
  apt-get update -qq && add $tools imagemagick xvfb
  kind=deb
fi
failed=0
check() { local what=$1; shift; if "$@"; then echo "ok: $what"; else echo "FAILED: $what"; failed=1; fi; }
current() { readlink /proc/$(pgrep -xo gitika)/exe | grep -x /usr/bin/gitika; }

useradd -m jane
# A program in a folder that only a login shell of hers adds to PATH.
mkdir /home/jane/bin
cat >/home/jane/bin/claude <<'EOF'
#!/bin/sh
echo "$*" >>~/claude-calls
printf 'Scope: User config\nCommand: /usr/bin/gitika\nArgs: mcp\n'
EOF
chmod +x /home/jane/bin/claude
mkdir -p "$pictures" && chown jane "$pictures"
check "the package installs" add ./"$old"/*.$kind
su jane -c "dbus-run-session -- e2e/linux.sh none /usr/bin/gitika '$pictures'" &
scenario=$!
for _ in $(seq 60); do [ -e "$pictures/account-without-a-keyring.png" ] && break; sleep 1; done
check "the app shows itself" [ -e "$pictures/account-without-a-keyring.png" ]
check "the next version installs" add ./"$new"/*.$kind
# The app waits for its window to be closed.
su jane -c "DISPLAY=:77 xdotool key Escape sleep 1 key Escape"
sleep 12
check "the app runs on as the next version" current
check "the package is removed" remove
sleep 2
check "Claude Code is asked to forget it" grep "mcp remove gitika" /home/jane/claude-calls
check "the app ended" sh -c '! pgrep -x gitika'
check "the scenario ends well" wait $scenario
exit $failed
