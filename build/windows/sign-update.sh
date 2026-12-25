#!/bin/sh
# Signs what the app on Windows updates itself from: the last step, as any other signature changes the file. The name of
# the file is signed too and holds the version, so nothing older passes for this release.
set -eu
update=$1 keys=$PWD/build/windows/update-keys.pem work=$(mktemp -d)
trap 'rm -r "$work"' EXIT

(cd "$(dirname "$update")" && sha256sum "$(basename "$update")") >"$work/statement"
printf '%s\n' "$UPDATE_SIGNING_KEY" | openssl dgst -sha256 -sign /dev/stdin -out "$work/signature" "$work/statement"
openssl dgst -sha256 -verify "$keys" -signature "$work/signature" "$work/statement"
{ cat "$work/statement" && openssl base64 -A -in "$work/signature"; } >"$update.sig"
