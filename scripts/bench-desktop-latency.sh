#!/usr/bin/env bash
# Run the isolated interactive keystroke->echo latency comparison between the
# opt-in bundled Electron UI (--bundled-ui) and existing remote-origin viewer
# (--no-bundled-ui) on an isolated throwaway rig.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [ -z "${DISPLAY:-}" ] && command -v xvfb-run >/dev/null 2>&1; then
  exec xvfb-run -a -s "-screen 0 1280x800x24" "$0" "$@"
fi

tmux_bin="$("$SCRIPT_DIR/ensure-pinned-tmux.sh")"
gmux_bin="$("$SCRIPT_DIR/ensure-pinned-gmux.sh")"
export PATH="${tmux_bin}:${gmux_bin}:$PATH"

"$SCRIPT_DIR/compile-desktop.sh" "$REPO_ROOT/app/desktop"
"$SCRIPT_DIR/stage-desktop-ui.sh" --build

# Ensure backend embed dir has the built frontend for `grid serve`.
rm -rf "$REPO_ROOT/app/backend/build/frontendembed/frontend"
cp -r "$REPO_ROOT/app/frontend/dist" "$REPO_ROOT/app/backend/build/frontendembed/frontend"
touch "$REPO_ROOT/app/backend/build/frontendembed/frontend/.gitkeep"

exec node "$REPO_ROOT/app/desktop/tests/e2e/bundled-ui-latency.mjs"
