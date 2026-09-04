#!/usr/bin/env bash
set -euo pipefail

config=$(docker compose config --format json)
jq -e '
  .networks.default.ipam.config
  | any(.subnet == "203.0.113.10/24")
' <<<"$config" >/dev/null
