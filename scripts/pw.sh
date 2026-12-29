#!/usr/bin/env bash
# Ad-hoc Playwright lane (just pw ...) against THIS worktree's derived e2e rig.
# Sources the same per-worktree derivation as scripts/test-e2e.sh so `just pw`
# rediscovers the externally-managed server started by `just dev` here —
# deterministic by construction (e2e-env.sh probes nothing). Ambient GRID_PORT
# is not consulted; GRID_E2E_PORT / preset E2E_TMUX_SERVER override. Playwright
# reads the base port from E2E_PORT (a variable only the harness sets, so a
# bare `playwright test` falls back to the connect-to-nothing :21999 sentinel); GRID_PORT
# is still exported for any non-Playwright reader in the child env.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/e2e-env.sh"

if [[ "${GRID_TEST_STOCK_TMUX:-}" != "1" ]]; then
  PATH="$("$SCRIPT_DIR/ensure-pinned-tmux.sh"):$PATH"
  export PATH
fi

if [[ "${GRID_TEST_STOCK_GMUX:-}" != "1" && -x "$SCRIPT_DIR/ensure-pinned-gmux.sh" ]]; then
  PATH="$("$SCRIPT_DIR/ensure-pinned-gmux.sh"):$PATH"
  export PATH
fi

cd "$SCRIPT_DIR/../app/frontend"
exec env GRID_PORT="$E2E_PORT" E2E_PORT="$E2E_PORT" E2E_TMUX_SERVER="$E2E_TMUX_SERVER" E2E_TMUX_FAMILY="$E2E_TMUX_FAMILY" GRID_CODE_SERVER_PORT="$E2E_CODE_SERVER_PORT" GRID_E2E_PERF=1 pnpm exec playwright "$@"
