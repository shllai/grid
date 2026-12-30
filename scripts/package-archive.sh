#!/usr/bin/env bash
set -euo pipefail

# Package a release/candidate tarball containing:
#   grid
#   gridd
#   code-bridge/grid-code-bridge.vsix
#   code-bridge/VERSION
# and generate/refresh checksums.txt in --out-dir.

usage() {
  cat >&2 <<'EOF'
usage: scripts/package-archive.sh --version <ver> --os <os> --arch <arch> \
         --grid-bin <path> --gridd-bin <path> --vsix <path> --vsix-version <path> \
         --out-dir <dir> [--no-checksums]
EOF
}

version=""
target_os=""
target_arch=""
grid_bin=""
gridd_bin=""
vsix_path=""
vsix_version_path=""
out_dir=""
write_checksums=1

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) version="$2"; shift 2 ;;
    --os) target_os="$2"; shift 2 ;;
    --arch) target_arch="$2"; shift 2 ;;
    --grid-bin) grid_bin="$2"; shift 2 ;;
    --gridd-bin) gridd_bin="$2"; shift 2 ;;
    --vsix) vsix_path="$2"; shift 2 ;;
    --vsix-version) vsix_version_path="$2"; shift 2 ;;
    --out-dir) out_dir="$2"; shift 2 ;;
    --no-checksums) write_checksums=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "ERROR: unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

for req_name in version target_os target_arch grid_bin gridd_bin vsix_path vsix_version_path out_dir; do
  if [[ -z "${!req_name}" ]]; then
    echo "ERROR: missing required flag for $req_name" >&2
    usage
    exit 2
  fi
done

for f in "$grid_bin" "$gridd_bin" "$vsix_path" "$vsix_version_path"; do
  if [[ ! -f "$f" ]]; then
    echo "ERROR: required archive input missing: $f" >&2
    exit 1
  fi
done

stage="$(mktemp -d)"
trap 'rm -rf -- "$stage"' EXIT

mkdir -p "$stage/code-bridge" "$out_dir"
cp "$grid_bin" "$stage/grid"
cp "$gridd_bin" "$stage/gridd"
chmod +x "$stage/grid" "$stage/gridd"
cp "$vsix_path" "$stage/code-bridge/grid-code-bridge.vsix"
cp "$vsix_version_path" "$stage/code-bridge/VERSION"

archive_name="grid-${version}-${target_os}-${target_arch}.tar.gz"
archive_path="$out_dir/$archive_name"
if command -v pigz >/dev/null 2>&1; then
  tar -I pigz -cf "$archive_path" -C "$stage" grid gridd code-bridge/grid-code-bridge.vsix code-bridge/VERSION
else
  tar -czf "$archive_path" -C "$stage" grid gridd code-bridge/grid-code-bridge.vsix code-bridge/VERSION
fi

contents="$(tar -tzf "$archive_path")"
for expected in grid gridd code-bridge/grid-code-bridge.vsix code-bridge/VERSION; do
  if ! grep -Fxq "$expected" <<<"$contents"; then
    echo "ERROR: archive $archive_path missing expected entry: $expected" >&2
    exit 1
  fi
done

if [[ "$write_checksums" -eq 1 ]]; then
  (
    cd "$out_dir"
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum grid-*.tar.gz > checksums.txt
    elif command -v shasum >/dev/null 2>&1; then
      shasum -a 256 grid-*.tar.gz > checksums.txt
    else
      echo "ERROR: neither sha256sum nor shasum found" >&2
      exit 1
    fi
  )
fi

echo "==> Packaged $archive_path"
