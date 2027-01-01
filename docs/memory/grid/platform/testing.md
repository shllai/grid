---
type: memory
description: "Required ci-gate dependencies, Go race shards, pinned tmux and gmux fixtures, web and desktop Playwright isolation, process cleanup and demo evidence."
---
# CI and isolated tests

**Domain**: grid/platform

## Merge gate

`.github/workflows/ci.yml` runs for pull requests and main pushes, with concurrency cancellation per ref. `ci-gate` runs with `always()` and checks that **every** dependency result equals success. A skipped or canceled dependency fails the gate. This keeps the required check stable as the number of shards changes.

| Job | Coverage |
|---|---|
| `backend-test` | Race-enabled Go packages, split between `cmd` and other packages |
| `backend-checks` | Lint, release tooling and CLI demos |
| `frontend` | Vitest and TypeScript |
| `e2e` | Five web Playwright shards |
| `desktop` | Two Electron shards |
| `code-bridge` | TypeScript and Node tests for the VS Code extension |

`scripts/e2e-shard.mjs` discovers specs and assigns the largest estimated runtimes first to the lightest bin, with deterministic ties. New specs receive a default weight. A perf spec can be in the partition while its tagged tests are filtered from normal runs. Check the actual job command and grep filters when investigating missing coverage.

## Fixtures and isolation

- `just test-backend` and `just test-backend-race` stage the tmux configuration and run Go tests from `app/backend` with inherited `TMUX` and `TMUX_PANE` removed. Pass explicit package paths for focused runs. The race script sends JSON through `scripts/go-test-progress.mjs`. `cmd/grid/main_test.go` stubs expensive host probes in the test process. Tests for a specific probe can supply their own seam.
- The runners prepend the outputs of `scripts/ensure-pinned-tmux.sh` and `scripts/ensure-pinned-gmux.sh` to PATH. Version files and per-platform hashes live in `configs/{tmux,gmux}/pinned-version.env`. The tmux fork provides custom integration-test capabilities. `GRID_TEST_STOCK_GMUX=1` bypasses the pinned **gmux** setup only. A clean headless service can start without [tmux siblings](/grid/platform/tmux-sessions.md) even though the test suite exercises them.
- `just test-frontend`, `just test-desktop-unit`, `just test-e2e` and `just test-desktop-e2e` cover their respective clients. `scripts/test-e2e.sh` provisions disposable state, private sockets and ports. Server mode, binaries and client/server revisions can be selected independently through the `GRID_E2E_*` inputs. The cleanup trap owns only its test rig.
- `just demo` uses the corresponding throwaway harness for CLI transcripts, browser recordings and desktop-shell evidence. `--before <ref>` enables comparison with another revision.
- Isolated desktop and Grid Pages specs/demos that spawn throwaway `gridd`, supervised `grid` CLI stubs, or OpenSSH fixtures share `app/desktop/tests/e2e/_fixture-lifecycle.ts` (re-exported via `_bundled-two-hosts.ts`). Each fixture registers ownership with a unique `GRID_TEST_FIXTURE_ID` before readiness, distinguishes temporary `stop()` (preserving `gmuxd` and live terminals) from final `destroy()` (closing Pages with auth + `confirm_active_work`, stopping direct/supervised `gridd`, `gmuxd`, isolated `-S` tmux servers under `TMUX_TMPDIR`, SSH helpers, and reparented descendants), waits for exit before removing scratch dirs, and reports survivors without global process-name kills. `fixture-teardown-isolation.spec.ts` exercises repeated runs, restarts, SSH tunnels, partial setup failures, deleted-dir orphans, worker interruption, and parallel-fixture survival.

## Playwright teardown

`scripts/playwright-exec.mjs` monitors the Playwright process group after a final summary. A summary can precede a hang caused by a remaining child or inherited output pipe. The wrapper checks both exit and close, signals remaining group members and escalates to SIGKILL as needed. `GRID_E2E_PW_EXIT_GRACE_MS` defaults to 15000. A hung run after a failure summary returns 1, and a hang after an apparent pass returns 124. An apparently green final reporter line alone cannot establish success.
