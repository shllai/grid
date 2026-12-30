#!/usr/bin/env bash
# Run the full Go backend suite under -race with pinned shllai/tmux and
# shllai/gmux prepended to PATH (set GRID_TEST_STOCK_GMUX=1 to opt out of
# pinned gmux).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

PATH="$("$SCRIPT_DIR/ensure-pinned-tmux.sh"):$PATH"
export PATH

if [[ "${GRID_TEST_STOCK_GMUX:-}" != "1" ]]; then
  PATH="$("$SCRIPT_DIR/ensure-pinned-gmux.sh"):$PATH"
  export PATH
fi

cd "$REPO_ROOT/app/backend"
if [[ $# -eq 0 ]]; then
  set -- ./...
fi
env -u TMUX -u TMUX_PANE go test -race -json "$@" | node ../../scripts/go-test-progress.mjs
