#!/bin/bash
set -euo pipefail
# fnpack creates its staging dirs and app.tgz with the process umask; pin 022
# so package directories remain traversable by the dedicated teldeck user.
umask 022

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
PROJECT_DIR=$(cd "${SCRIPT_DIR}/../.." && pwd)
APPNAME=$(awk -F= '$1 ~ /^appname[[:space:]]*$/ {gsub(/[[:space:]]/, "", $2); print $2}' "${SCRIPT_DIR}/manifest")
VERSION=$(awk -F= '$1 ~ /^version[[:space:]]*$/ {gsub(/[[:space:]]/, "", $2); print $2}' "${SCRIPT_DIR}/manifest")
FNOS_PLATFORM=${FNOS_PLATFORM:-x86}
case "${FNOS_PLATFORM}" in
  x86) GO_ARCH=amd64; target_fpk="${SCRIPT_DIR}/Teldeck_${VERSION}_x86.fpk" ;;
  arm) GO_ARCH=arm64; target_fpk="${SCRIPT_DIR}/Teldeck_${VERSION}_arm.fpk" ;;
  *) printf '%s\n' "unsupported FNOS_PLATFORM=${FNOS_PLATFORM} (expected x86 or arm)" >&2; exit 1 ;;
esac
FNPACK_BIN=${FNPACK_BIN:-$(command -v fnpack || true)}
# fnpack >= 1.3 signs by default; set FNPACK_FLAGS=--nosign for local packages.
read -r -a FNPACK_EXTRA <<< "${FNPACK_FLAGS:-}"
BUILD_DIR="${SCRIPT_DIR}/build"
STAGE_DIR="${BUILD_DIR}/stage"
OUTPUT_DIR="${BUILD_DIR}/output"

# Line-ending guard: reject CRLF and check bash syntax before archiving.
crlf_found=0
while IFS= read -r script; do
  if grep -qU $'\r' "${script}"; then
    printf '%s\n' "CRLF detected in packaged script: ${script}" >&2
    crlf_found=1
  fi
  bash -n "${script}" || { printf '%s\n' "shell syntax error: ${script}" >&2; exit 1; }
done < <(find "${SCRIPT_DIR}/cmd" "${SCRIPT_DIR}/app/ui" -type f \( -name 'main' -o -name '*_init' -o -name '*_callback' -o -name 'index.cgi' \) 2>/dev/null)
[ "${crlf_found}" -eq 0 ] || {
  printf '%s\n' "Run: find packaging/fnos -type f -exec sed -i 's/\\r\$//' {} +" >&2
  exit 1
}

rm -rf "${STAGE_DIR}" "${OUTPUT_DIR}"
mkdir -p "${STAGE_DIR}" "${OUTPUT_DIR}" "${STAGE_DIR}/app/server"

for item in app cmd config wizard manifest ICON.PNG ICON_256.PNG; do
  cp -a "${SCRIPT_DIR}/${item}" "${STAGE_DIR}/"
done
rm -f "${STAGE_DIR}/app/server/.gitkeep"
sed -i \
  -e "s/^platform[[:space:]]*=.*/platform                   = ${FNOS_PLATFORM}/" \
  "${STAGE_DIR}/manifest"
chmod -R u=rwX,go=rX "${STAGE_DIR}"
chmod 644 "${STAGE_DIR}/manifest" "${STAGE_DIR}/ICON.PNG" "${STAGE_DIR}/ICON_256.PNG" \
  "${STAGE_DIR}/config/"* "${STAGE_DIR}/wizard/"* \
  "${STAGE_DIR}/app/ui/config" "${STAGE_DIR}/app/ui/images/"*.png

CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -buildvcs=false \
  -ldflags="-s -w -X main.version=${VERSION}" \
  -o "${STAGE_DIR}/app/server/teldeck" \
  "${PROJECT_DIR}/cmd/teldeck"
chmod 755 "${STAGE_DIR}/app/server/teldeck" "${STAGE_DIR}/cmd/"*
chmod 755 "${STAGE_DIR}/app/ui/index.cgi"
chmod 644 "${STAGE_DIR}/ICON.PNG" "${STAGE_DIR}/ICON_256.PNG" "${STAGE_DIR}/app/ui/images/"*.png

if [ -n "${FNPACK_BIN}" ] && [ -x "${FNPACK_BIN}" ]; then
  (
    cd "${OUTPUT_DIR}"
    "${FNPACK_BIN}" build --directory "${STAGE_DIR}" "${FNPACK_EXTRA[@]}"
  )
  source_fpk="${OUTPUT_DIR}/${APPNAME}.fpk"
  [ -f "${source_fpk}" ] || { printf '%s\n' "fnpack did not produce ${source_fpk}" >&2; exit 1; }
  mv "${source_fpk}" "${target_fpk}"
  python3 "${SCRIPT_DIR}/normalize_fpk.py" "${target_fpk}"
else
  python3 "${SCRIPT_DIR}/normalize_fpk.py" --pack "${STAGE_DIR}" "${target_fpk}"
fi
chmod 644 "${target_fpk}"
target_name=$(basename "${target_fpk}")
(
  cd "${SCRIPT_DIR}"
  sha256sum "${target_name}" > "${target_name}.sha256"
)
printf '%s\n' "${target_fpk}"
