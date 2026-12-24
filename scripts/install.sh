#!/usr/bin/env bash
set -euo pipefail

# dclash-tui CentOS 7 / Linux Installer (supports both offline bundle and online mirror)
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_BIN="/usr/local/bin/dclash"
MIRROR=""
DOWNLOAD="false"
MIHOMO_FILE=""
BUNDLE_FILE=""

usage() {
  cat <<'EOF'
Usage: sudo bash install.sh [options]
  --binary <path>       Path to dclash binary (default: auto-detect in current dir)
  --mihomo <path>       Path to offline mihomo binary or .gz file
  --bundle <path>       Path to offline geodata .tar.gz bundle
  --mirror <url>        GitHub mirror prefix (e.g. https://gh-proxy.org/)
  --download            Download mihomo & GeoData online during installation
  -h, --help            Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --binary)   SRC_BIN="$2"; shift 2 ;;
    --mihomo)   MIHOMO_FILE="$2"; shift 2 ;;
    --bundle)   BUNDLE_FILE="$2"; shift 2 ;;
    --mirror)   MIRROR="$2"; shift 2 ;;
    --download) DOWNLOAD="true"; shift ;;
    -h|--help)  usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ "$(id -u)" -ne 0 ]]; then
  echo "Error: please run as root (sudo bash install.sh ...)" >&2
  exit 1
fi

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64)  GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  i386|i686)     GOARCH="386" ;;
  armv7*|armhf)  GOARCH="armv7" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

# Locate dclash binary (prefer explicit --binary, else sibling dclash / dist/dclash-linux-<arch>).
SRC_BIN="${SRC_BIN:-}"
if [[ -z "$SRC_BIN" ]]; then
  for cand in \
    "${SCRIPT_DIR}/dclash" \
    "${SCRIPT_DIR}/dclash-linux-${GOARCH}" \
    "${SCRIPT_DIR}/../dist/dclash-linux-${GOARCH}"; do
    if [[ -f "$cand" ]]; then
      SRC_BIN="$cand"
      break
    fi
  done
fi

if [[ -z "$SRC_BIN" || ! -f "$SRC_BIN" ]]; then
  echo "Error: dclash binary not found. Build with 'make build-linux-${GOARCH}' or pass --binary <path>." >&2
  exit 1
fi

install -m 0755 "$SRC_BIN" "$INSTALL_BIN"
echo "Installed binary -> $INSTALL_BIN"

# Auto-detect offline mihomo / geodata bundle next to install.sh if present.
if [[ -z "$MIHOMO_FILE" ]]; then
  for cand in "${SCRIPT_DIR}"/mihomo*.gz "${SCRIPT_DIR}/mihomo"; do
    if [[ -f "$cand" ]]; then
      MIHOMO_FILE="$cand"
      break
    fi
  done
fi
if [[ -z "$BUNDLE_FILE" && -f "${SCRIPT_DIR}/geodata-bundle.tar.gz" ]]; then
  BUNDLE_FILE="${SCRIPT_DIR}/geodata-bundle.tar.gz"
fi

ARGS=(install --binary "$INSTALL_BIN")
[[ -n "$MIHOMO_FILE" ]] && ARGS+=(--mihomo-file "$MIHOMO_FILE")
[[ -n "$BUNDLE_FILE" ]] && ARGS+=(--bundle "$BUNDLE_FILE")
[[ -n "$MIRROR" ]] && ARGS+=(--mirror "$MIRROR")
[[ "$DOWNLOAD" == "true" ]] && ARGS+=(--download)

"$INSTALL_BIN" "${ARGS[@]}"
echo "Done! Next steps:"
echo "  1. Import subscription: sudo dclash sub add 'https://your-panel/sub/token' --name main --use"
echo "  2. Launch TUI:          sudo dclash"
echo "  3. Verify health:       dclash doctor"
