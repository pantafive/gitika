#!/bin/sh
# An upgrade calls this too: with "upgrade" from dpkg, with the number of versions that stay from rpm.
case $1 in remove | 0) ;; *) exit 0 ;; esac

pkill -x gitika
# Otherwise Claude Code and Codex would go on calling a program that is gone. Their settings are each person's own.
getent passwd | while IFS=: read -r user _ uid _ _ home shell; do
	if [ "$uid" -ge 1000 ] && [ -d "$home/.config/gitika" ]; then
		# A person's own shell knows where their Claude Code and Codex are.
		runuser -u "$user" -- env HOME="$home" SHELL="$shell" sh -c '
			rm -f "$HOME/.config/autostart/gitika.desktop"
			timeout 60 /usr/bin/gitika disconnect' </dev/null
	fi
done
if [ -d /sys/kernel/security/apparmor ] && [ -e /etc/apparmor.d/gitika ]; then
	apparmor_parser --remove /etc/apparmor.d/gitika
fi
exit 0
