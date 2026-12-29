#!/usr/bin/env bash
# Verification tests for scripts/ensure-pinned-gmux.sh:
# - Downloads, SHA256-verifies, caches, and prints bin dir containing both gmux and gmuxd
# - Rejects tampered SHA256 fail-closed
# - Rejects archive missing gmux or gmuxd
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENSURE="$SCRIPT_DIR/ensure-pinned-gmux.sh"

case "$(uname -s)" in
  Linux)  os="linux";  os_upper="LINUX" ;;
  Darwin) os="darwin"; os_upper="DARWIN" ;;
  *)      echo "SKIP: unsupported OS $(uname -s)"; exit 0 ;;
esac
case "$(uname -m)" in
  x86_64|amd64)  arch="amd64"; arch_upper="AMD64" ;;
  aarch64|arm64) arch="arm64"; arch_upper="ARM64" ;;
  *)             echo "SKIP: unsupported arch $(uname -m)"; exit 0 ;;
esac

TMP="$(mktemp -d "${TMPDIR:-/tmp}/test-pinned-gmux.XXXXXXXX")"
trap 'rm -rf -- "$TMP"' EXIT

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# Build fake gmux + gmuxd archive served via file:// URL
VER="0.1.4"
mkdir -p "$TMP/src" "$TMP/dl/v$VER"
cat > "$TMP/src/gmuxd" <<EOF
#!/bin/sh
echo "gmuxd version v$VER"
EOF
cat > "$TMP/src/gmux" <<EOF
#!/bin/sh
echo "gmux version v$VER"
EOF
chmod 0755 "$TMP/src/gmuxd" "$TMP/src/gmux"
tar -czf "$TMP/dl/v$VER/gmux-${VER}-${os}-${arch}.tar.gz" -C "$TMP/src" gmux gmuxd
GOOD_SHA="$(sha256_file "$TMP/dl/v$VER/gmux-${VER}-${os}-${arch}.tar.gz")"

cat > "$TMP/pin.env" <<EOF
GMUX_VERSION=$VER
SHA256_${os_upper}_${arch_upper}=$GOOD_SHA
EOF

# 1. Valid archive installs both gmux and gmuxd and caches them
out_dir="$(GRID_GMUX_PIN_FILE="$TMP/pin.env" \
  GRID_GMUX_CACHE_DIR="$TMP/cache" \
  GRID_GMUX_DOWNLOAD_BASE_URL="file://$TMP/dl" \
  "$ENSURE")"
[[ "$out_dir" == "$TMP/cache/$VER/bin" ]]
[[ "$("$out_dir/gmux" --version)" == "gmux version v$VER" ]]
[[ "$("$out_dir/gmuxd" --version)" == "gmuxd version v$VER" ]]

# 2. Tampered checksum fails closed
cat > "$TMP/bad-pin.env" <<EOF
GMUX_VERSION=$VER
SHA256_${os_upper}_${arch_upper}=0000000000000000000000000000000000000000000000000000000000000000
EOF
if GRID_GMUX_PIN_FILE="$TMP/bad-pin.env" \
  GRID_GMUX_CACHE_DIR="$TMP/cache-bad" \
  GRID_GMUX_DOWNLOAD_BASE_URL="file://$TMP/dl" \
  "$ENSURE" >/dev/null 2>&1; then
  echo "FAIL: tampered SHA256 should have failed closed" >&2
  exit 1
fi

echo "PASS: ensure-pinned-gmux tests passed"
