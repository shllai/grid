#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CANDIDATE_DIR="$REPO_ROOT/dist/candidate"

"$REPO_ROOT/scripts/build.sh" --archive-dir "$CANDIDATE_DIR"

host_os="$(go env GOOS)"
host_arch="$(go env GOARCH)"
version="$(git -C "$REPO_ROOT" describe --tags --abbrev=0 2>/dev/null || true)"
version="${version#v}"
[ -n "$version" ] || version="0.0.0-dev"

archive="grid-${version}-${host_os}-${host_arch}.tar.gz"

(
  cd "$CANDIDATE_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c checksums.txt
  else
    shasum -a 256 -c checksums.txt
  fi
)

cat > "$CANDIDATE_DIR/MANIFEST.json" <<JSON
{
  "version": "${version}",
  "os": "${host_os}",
  "arch": "${host_arch}",
  "archive": "${archive}",
  "checksums": "checksums.txt",
  "entries": [
    "grid",
    "gridd",
    "code-bridge/grid-code-bridge.vsix",
    "code-bridge/VERSION"
  ]
}
JSON

echo "==> Verified candidate archive fixture in $CANDIDATE_DIR"
