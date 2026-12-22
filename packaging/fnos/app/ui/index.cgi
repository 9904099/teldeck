#!/bin/bash
set -eu
export LC_ALL=C

PKGVAR="${TRIM_PKGVAR:-/var/apps/teldeck/var}"
ORIGIN_FILE="${PKGVAR}/runtime/access.origin"

fail_cgi() {
  printf '%s\r\n' \
    'Status: 500 Internal Server Error' \
    'Cache-Control: no-store' \
    'Content-Type: text/plain; charset=utf-8' \
    '' \
    "$1"
  exit 0
}

[ -r "${ORIGIN_FILE}" ] || fail_cgi "Teldeck access origin is not configured."
origin=$(tr -d '\r\n' < "${ORIGIN_FILE}")
if [[ ! "${origin}" =~ ^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]]; then
  fail_cgi "Teldeck access origin is invalid."
fi

printf '%s\r\n' \
  'Status: 302 Found' \
  "Location: ${origin}/" \
  'Cache-Control: no-store' \
  'Content-Type: text/plain; charset=utf-8' \
  '' \
  'Redirecting to Teldeck.'
