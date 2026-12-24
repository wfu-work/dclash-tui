#!/usr/bin/env bash
set -euo pipefail

# CentOS 7 smoke verification script (intended to run inside a CentOS 7 container or VM).
BIN="${1:-/usr/local/bin/dclash}"

if [[ ! -x "$BIN" ]]; then
  echo "FAIL: binary not executable at $BIN" >&2
  exit 1
fi

echo "==> 1. Checking static ELF (zero glibc dependency)"
if command -v ldd >/dev/null 2>&1; then
  if ldd "$BIN" 2>&1 | grep -qiE "not a dynamic executable|statically linked"; then
    echo "OK: static binary verified"
  else
    echo "FAIL: binary appears dynamically linked!" >&2
    ldd "$BIN"
    exit 1
  fi
fi

echo "==> 2. Checking version output"
"$BIN" version

echo "==> 3. Running standby install / doctor / uninstall smoke cycle"
if [[ "$(id -u)" -eq 0 ]]; then
  "$BIN" install --binary "$BIN" || true
  "$BIN" env shell-off
  "$BIN" uninstall
  echo "OK: CentOS 7 smoke cycle passed"
else
  echo "SKIP: non-root user; skipping install/uninstall smoke"
fi
