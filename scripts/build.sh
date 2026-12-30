#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

archive_dir=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --archive)
      archive_dir="$REPO_ROOT/dist"
      shift
      ;;
    --archive-dir)
      archive_dir="$2"
      shift 2
      ;;
    -h|--help)
      echo "usage: scripts/build.sh [--archive | --archive-dir <dir>]" >&2
      exit 0
      ;;
    *)
      echo "ERROR: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

echo "==> Copying tmux config to backend embed directory..."
cp "$REPO_ROOT/configs/tmux/default.conf" "$REPO_ROOT/app/backend/build/tmux.conf"

echo "==> Building frontend..."
cd "$REPO_ROOT/app/frontend"
pnpm build

echo "==> Copying frontend dist to backend embed directory..."
rm -rf "$REPO_ROOT/app/backend/build/frontendembed/frontend"
cp -r "$REPO_ROOT/app/frontend/dist" "$REPO_ROOT/app/backend/build/frontendembed/frontend"
# Restore .gitkeep so the embed directory stays tracked in git
touch "$REPO_ROOT/app/backend/build/frontendembed/frontend/.gitkeep"

# Version comes from the latest git tag (fallback 0.0.0-dev), mirroring
# build-desktop.sh — there is deliberately NO VERSION file in this repo.
VERSION="$(git -C "$REPO_ROOT" describe --tags --abbrev=0 2>/dev/null || true)"
VERSION="${VERSION#v}"
[ -n "$VERSION" ] || VERSION="0.0.0-dev"

echo "==> Building code bridge extension (v${VERSION})..."
cd "$REPO_ROOT/app/code-bridge"
pnpm install --frozen-lockfile
pnpm run build
pnpm run package -- "${VERSION}"

echo "==> Copying code bridge VSIX to backend embed directory..."
cp "grid-code-bridge-${VERSION}.vsix" "$REPO_ROOT/app/backend/build/codebridge/grid-code-bridge.vsix"
echo "${VERSION}" > "$REPO_ROOT/app/backend/build/codebridge/VERSION"

echo "==> Building grid and gridd v${VERSION}..."
cd "$REPO_ROOT/app/backend"
mkdir -p "$REPO_ROOT/dist"
CGO_ENABLED=0 go build -ldflags "-X main.version=${VERSION}" -o "$REPO_ROOT/dist/grid" ./cmd/grid
CGO_ENABLED=0 go build -ldflags "-X main.version=${VERSION}" -o "$REPO_ROOT/dist/gridd" ./cmd/gridd

echo "==> Built dist/grid and dist/gridd (v${VERSION})"

if [[ -n "$archive_dir" ]]; then
  host_os="$(go env GOOS)"
  host_arch="$(go env GOARCH)"
  "$REPO_ROOT/scripts/package-archive.sh" \
    --version "$VERSION" \
    --os "$host_os" \
    --arch "$host_arch" \
    --grid-bin "$REPO_ROOT/dist/grid" \
    --gridd-bin "$REPO_ROOT/dist/gridd" \
    --vsix "$REPO_ROOT/app/backend/build/codebridge/grid-code-bridge.vsix" \
    --vsix-version "$REPO_ROOT/app/backend/build/codebridge/VERSION" \
    --out-dir "$archive_dir"
fi
