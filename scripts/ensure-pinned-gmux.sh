#!/usr/bin/env bash
# Download, SHA256-verify (fail-closed), and cache the pinned shllai/gmux
# release defined in configs/gmux/pinned-version.env (both gmux and gmuxd),
# then print the cached bin directory path on stdout (suitable for PATH prepending).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PIN_FILE="${GRID_GMUX_PIN_FILE:-$REPO_ROOT/configs/gmux/pinned-version.env}"

if [[ ! -f "$PIN_FILE" ]]; then
  echo "ERROR: pinned gmux manifest not found at $PIN_FILE" >&2
  exit 1
fi

# shellcheck disable=SC1090
source "$PIN_FILE"

if [[ -z "${GMUX_VERSION:-}" || ! "$GMUX_VERSION" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "ERROR: invalid or missing GMUX_VERSION in $PIN_FILE" >&2
  exit 1
fi

case "$(uname -s)" in
  Linux)  os="linux";  os_upper="LINUX" ;;
  Darwin) os="darwin"; os_upper="DARWIN" ;;
  *)      echo "ERROR: unsupported OS: $(uname -s)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64|amd64)  arch="amd64"; arch_upper="AMD64" ;;
  aarch64|arm64) arch="arm64"; arch_upper="ARM64" ;;
  *)             echo "ERROR: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

checksum_var="SHA256_${os_upper}_${arch_upper}"
expected_sha="${!checksum_var:-}"
if [[ ! "$expected_sha" =~ ^[0-9a-f]{64}$ ]]; then
  echo "ERROR: missing or invalid ${checksum_var} in $PIN_FILE" >&2
  exit 1
fi

cache_root="${GRID_GMUX_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/grid/gmux}"
bin_dir="$cache_root/$GMUX_VERSION/bin"
target_daemon="$bin_dir/gmuxd"
target_cli="$bin_dir/gmux"
want_daemon_version="gmuxd version v$GMUX_VERSION"
want_cli_version="gmux version v$GMUX_VERSION"

if [[ -x "$target_daemon" && -x "$target_cli" ]] \
  && [[ "$("$target_daemon" --version 2>/dev/null || true)" == "$want_daemon_version" ]] \
  && [[ "$("$target_cli" --version 2>/dev/null || true)" == "$want_cli_version" ]]; then
  printf '%s\n' "$bin_dir"
  exit 0
fi

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    echo "ERROR: neither sha256sum nor shasum found — cannot verify gmux archive" >&2
    return 1
  fi
}

tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/grid-pinned-gmux.XXXXXXXX")"
staged_files=()
cleanup() {
  rm -rf -- "$tmp_dir"
  for f in "${staged_files[@]+"${staged_files[@]}"}"; do
    rm -f -- "$f"
  done
}
trap cleanup EXIT

base_url="${GRID_GMUX_DOWNLOAD_BASE_URL:-https://github.com/shllai/gmux/releases/download}"
tarball_name="gmux-${GMUX_VERSION}-${os}-${arch}.tar.gz"
url="${base_url%/}/v${GMUX_VERSION}/${tarball_name}"
archive="$tmp_dir/$tarball_name"

echo "ensure-pinned-gmux: downloading $url" >&2
curl -fsSL --retry 3 --connect-timeout 20 --max-time 120 "$url" -o "$archive"

actual_sha="$(sha256_file "$archive")"
if [[ "$actual_sha" != "$expected_sha" ]]; then
  echo "ERROR: SHA256 mismatch for $tarball_name: got $actual_sha, expected $expected_sha" >&2
  exit 1
fi

mkdir -p "$tmp_dir/extract"
tar -xzf "$archive" -C "$tmp_dir/extract"
if [[ -f "$tmp_dir/extract/gmuxd" ]]; then
  extracted_dir="$tmp_dir/extract"
elif [[ -f "$tmp_dir/extract/bin/gmuxd" ]]; then
  extracted_dir="$tmp_dir/extract/bin"
else
  echo "ERROR: archive $tarball_name does not contain gmuxd or bin/gmuxd" >&2
  exit 1
fi

if [[ ! -f "$extracted_dir/gmux" ]]; then
  echo "ERROR: archive $tarball_name does not contain gmux alongside gmuxd" >&2
  exit 1
fi

extracted_daemon="$extracted_dir/gmuxd"
chmod 0755 "$extracted_daemon"
got_daemon_version="$("$extracted_daemon" --version 2>/dev/null || true)"
if [[ "$got_daemon_version" != "$want_daemon_version" ]]; then
  echo "ERROR: extracted gmuxd reported '$got_daemon_version', expected '$want_daemon_version'" >&2
  exit 1
fi

extracted_cli="$extracted_dir/gmux"
chmod 0755 "$extracted_cli"
got_cli_version="$("$extracted_cli" --version 2>/dev/null || true)"
if [[ "$got_cli_version" != "$want_cli_version" ]]; then
  echo "ERROR: extracted gmux reported '$got_cli_version', expected '$want_cli_version'" >&2
  exit 1
fi

mkdir -p "$bin_dir"
staged_daemon="$bin_dir/.gmuxd.tmp.$$.$RANDOM"
staged_cli="$bin_dir/.gmux.tmp.$$.$RANDOM"
staged_files+=("$staged_daemon" "$staged_cli")
cp "$extracted_daemon" "$staged_daemon"
cp "$extracted_cli" "$staged_cli"
chmod 0755 "$staged_daemon" "$staged_cli"
mv -f "$staged_daemon" "$target_daemon"
mv -f "$staged_cli" "$target_cli"
staged_files=()

printf '%s\n' "$bin_dir"
