#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

mkdir -p "$tmp/in" "$tmp/out" "$tmp/extract" "$tmp/nocheck"
printf '#!/bin/sh\necho grid\n' > "$tmp/in/grid"
printf '#!/bin/sh\necho gridd\n' > "$tmp/in/gridd"
chmod +x "$tmp/in/grid" "$tmp/in/gridd"
printf 'vsix-payload-bytes' > "$tmp/in/grid-code-bridge.vsix"
printf '1.2.3\n' > "$tmp/in/VERSION"

"$repo_root/scripts/package-archive.sh" \
  --version 1.2.3 \
  --os linux \
  --arch amd64 \
  --grid-bin "$tmp/in/grid" \
  --gridd-bin "$tmp/in/gridd" \
  --vsix "$tmp/in/grid-code-bridge.vsix" \
  --vsix-version "$tmp/in/VERSION" \
  --out-dir "$tmp/out"

archive="$tmp/out/grid-1.2.3-linux-amd64.tar.gz"
[[ -f "$archive" ]] || { echo "missing archive $archive" >&2; exit 1; }
[[ -f "$tmp/out/checksums.txt" ]] || { echo "missing checksums.txt" >&2; exit 1; }

(
  cd "$tmp/out"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c checksums.txt
  else
    shasum -a 256 -c checksums.txt
  fi
)

entries="$(tar -tzf "$archive")"
for want in grid gridd code-bridge/grid-code-bridge.vsix code-bridge/VERSION; do
  grep -Fxq "$want" <<<"$entries" || { echo "archive missing entry: $want" >&2; exit 1; }
done

tar -xzf "$archive" -C "$tmp/extract"
[[ -x "$tmp/extract/grid" && -x "$tmp/extract/gridd" ]] || { echo "extracted binaries not executable" >&2; exit 1; }
[[ "$(cat "$tmp/extract/code-bridge/VERSION")" == "1.2.3" ]] || { echo "unexpected code-bridge/VERSION" >&2; exit 1; }
[[ "$(cat "$tmp/extract/code-bridge/grid-code-bridge.vsix")" == "vsix-payload-bytes" ]] || { echo "unexpected code-bridge VSIX bytes" >&2; exit 1; }

"$repo_root/scripts/package-archive.sh" \
  --version 1.2.3 \
  --os darwin \
  --arch arm64 \
  --grid-bin "$tmp/in/grid" \
  --gridd-bin "$tmp/in/gridd" \
  --vsix "$tmp/in/grid-code-bridge.vsix" \
  --vsix-version "$tmp/in/VERSION" \
  --out-dir "$tmp/nocheck" \
  --no-checksums

[[ -f "$tmp/nocheck/grid-1.2.3-darwin-arm64.tar.gz" && ! -e "$tmp/nocheck/checksums.txt" ]] || {
  echo "--no-checksums behavior mismatch" >&2
  exit 1
}

if "$repo_root/scripts/package-archive.sh" \
  --version 1.2.3 \
  --os linux \
  --arch amd64 \
  --grid-bin "$tmp/in/missing-grid" \
  --gridd-bin "$tmp/in/gridd" \
  --vsix "$tmp/in/grid-code-bridge.vsix" \
  --vsix-version "$tmp/in/VERSION" \
  --out-dir "$tmp/out" 2>/dev/null; then
  echo "expected missing input binary to fail" >&2
  exit 1
fi

echo "Verified candidate archive packaging and checksums"
