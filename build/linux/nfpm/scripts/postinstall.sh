#!/bin/sh
if [ -e /etc/apparmor.d/gitika ] && [ -e /etc/apparmor.d/abi/4.0 ] && [ -d /sys/kernel/security/apparmor ]; then
	apparmor_parser --replace /etc/apparmor.d/gitika || true
fi
