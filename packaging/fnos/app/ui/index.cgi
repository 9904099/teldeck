#!/bin/bash
set -eu
printf '%s\r\n' \
  'Status: 302 Found' \
  'Location: https://teldeck.example.com/' \
  'Cache-Control: no-store' \
  'Content-Type: text/plain; charset=utf-8' \
  '' \
  'Redirecting to Telegram Downloader.'
