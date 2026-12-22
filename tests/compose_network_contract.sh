#!/usr/bin/env bash
set -euo pipefail

config=$(docker compose config --format json)
jq -e '
  .networks.default.ipam.config
  | any(.subnet == "172.30.90.0/24")
' <<<"$config" >/dev/null
