#!/usr/bin/env bash
# Stage app/frontend/dist/ into app/desktop/dist/ui/ for packaged/bundled Electron runs.
# Usage: scripts/stage-desktop-ui.sh [--build | --if-needed | --if-present] [--frontend-dir <dir>] [--desktop-dir <dir>]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

mode="if-needed"
explicit_mode=""
frontend_dir="$REPO_ROOT/app/frontend"
desktop_dir="$REPO_ROOT/app/desktop"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --build)
      explicit_mode="build"
      shift
      ;;
    --if-needed)
      explicit_mode="if-needed"
      shift
      ;;
    --if-present)
      explicit_mode="if-present"
      shift
      ;;
    --frontend-dir)
      frontend_dir="${2:?--frontend-dir requires a path}"
      shift 2
      ;;
    --desktop-dir)
      desktop_dir="${2:?--desktop-dir requires a path}"
      shift 2
      ;;
    -h|--help)
      echo "usage: scripts/stage-desktop-ui.sh [--build | --if-needed | --if-present] [--frontend-dir <dir>] [--desktop-dir <dir>]" >&2
      exit 0
      ;;
    *)
      echo "ERROR: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if [[ "$explicit_mode" == "build" ]] || [[ "$explicit_mode" == "if-present" ]]; then
  mode="$explicit_mode"
elif [[ "${GRID_DESKTOP_REBUILD_UI:-}" == "1" ]]; then
  mode="build"
elif [[ -n "$explicit_mode" ]]; then
  mode="$explicit_mode"
fi

frontend_dist="$frontend_dir/dist"
target_dir="$desktop_dir/dist/ui"

if [[ "$mode" == "if-present" ]]; then
  if [[ ! -f "$frontend_dist/index.html" ]]; then
    exit 0
  fi
elif [[ "$mode" == "build" ]] || [[ ! -f "$frontend_dist/index.html" ]]; then
  if [[ ! -d "$frontend_dir/node_modules" ]]; then
    ( cd "$frontend_dir" && pnpm install --frozen-lockfile )
  fi
  ( cd "$frontend_dir" && pnpm run build )
fi

if [[ ! -f "$frontend_dist/index.html" ]]; then
  echo "ERROR: frontend bundle missing at $frontend_dist/index.html" >&2
  exit 1
fi

tmp_dir="${target_dir}.tmp-$$"
rm -rf "$tmp_dir"
mkdir -p "$(dirname "$target_dir")"
cp -R "$frontend_dist" "$tmp_dir"
rm -rf "$target_dir"
mv "$tmp_dir" "$target_dir"
