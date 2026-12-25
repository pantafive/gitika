#!/bin/bash
# Makes the runner take e2e/internet.py for api.github.com and gitlab.com: e2e/internet.sh <version> <folder>. It needs
# administrator rights.
set -eu
here=$(dirname "$0")
work=$(mktemp -d)
[ "${OS:-}" != Windows_NT ] || work=$(cygpath -m "$work")
MSYS_NO_PATHCONV=1 openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=api.github.com \
  -addext subjectAltName=DNS:api.github.com,DNS:gitlab.com -keyout "$work/key.pem" -out "$work/cert.pem" 2>/dev/null
cat "$work/cert.pem" "$work/key.pem" >"$work/both.pem"
if [ "${OS:-}" = Windows_NT ]; then
  certutil -addstore Root "$(cygpath -w "$work/cert.pem")" >/dev/null
  hosts=/c/Windows/System32/drivers/etc/hosts python=python
else
  cp "$work/cert.pem" /usr/local/share/ca-certificates/e2e.crt
  update-ca-certificates >/dev/null
  hosts=/etc/hosts python=python3
fi
echo '127.0.0.1 api.github.com gitlab.com' >>"$hosts"
exec $python "$here/internet.py" "$1" "$2" "$work/both.pem"
