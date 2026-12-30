# Post-SHL-163 CI Shard Benchmarks (SHL-154 Follow-Up)

**Change**: `261230-f0hc-optimize-post-shl163-ci-shards`
**Date**: 2026-12-30
**Post-SHL-163 Base Commit**: `2c135dea` (PR #7, SHL-163 merged)

---

## 1. Before Baseline — Post-SHL-163 `main` CI Run `52743182920`

Run `52743182920` ran on `2c135dea` (10 native Playwright web E2E shards + 3 desktop shards + 5 other jobs = 18 total jobs):

| Job | Wall Time | Playwright Time | Notes |
|---|---:|---:|---|
| `Backend (go test -race)` | `239s` (`3.98m`) | — | `scripts/test-backend-race.sh`: `214.7s` (`grid/cmd/grid` `171.3s`, `grid/internal/stdioexec` `40.2s`, `grid/internal/tmux` `31.1s`) |
| `Backend (lint + release + CLI demos)` | `138s` (`2.30m`) | — | |
| `Frontend (vitest + tsc)` | `140s` (`2.33m`) | — | |
| `Code bridge (tsc + node --test)` | `20s` (`0.33m`) | — | |
| `Desktop (shard 1/3)` | `89s` (`1.48m`) | — | Includes `compile + pnpm test` |
| `Desktop (shard 2/3)` | `66s` (`1.10m`) | — | |
| `Desktop (shard 3/3)` | `80s` (`1.33m`) | — | |
| `E2E (shard 1/10)` | `103s` (`1.72m`) | `22.5s` | 25 tests, 6 specs |
| `E2E (shard 2/10)` | `99s` (`1.65m`) | `40.4s` | 24 tests, 5 specs |
| `E2E (shard 3/10)` | `102s` (`1.70m`) | `36.2s` | 24 tests, 6 specs |
| `E2E (shard 4/10)` | `116s` (`1.93m`) | `58.3s` | 35 tests, 2 specs (`plan-clear-queue`, `plan-dag`) |
| `E2E (shard 5/10)` | `84s` (`1.40m`) | `12.2s` | 12 tests, 1 spec (`present-viewer`) |
| `E2E (shard 6/10)` | **`194s` (`3.23m`)** | **`138.0s`** | **56 tests, 6 specs** (`settings-agents` = 42 tests) |
| `E2E (shard 7/10)` | **`84s` (`1.40m`)** | **`0.0s`** | **0 tests** (empty shard — pure setup/rig overhead) |
| `E2E (shard 8/10)` | `79s` (`1.32m`) | `25.4s` | 20 tests, 1 spec (`settings-dialog`) |
| `E2E (shard 9/10)` | `107s` (`1.78m`) | `19.0s` | 22 tests, 2 specs |
| `E2E (shard 10/10)` | `85s` (`1.42m`) | `28.0s` | 16 tests, 6 specs |
| `ci-gate` | `3s` (`0.05m`) | — | |
| **Web E2E Total (10 shards)** | **`1,053s` (`17.55m`)** | `380.0s` (`6.33m`) | **`~673s` (`11.2m`) pure setup + rig boot overhead** |
| **Desktop Total (3 shards)** | **`235s` (`3.92m`)** | — | |
| **All 18 Jobs Aggregate** | **`1,828s` (`30.47m`)** | — | **CI elapsed wall-clock: `4m02s`** |

---

## 2. Candidate Evaluation (`scripts/e2e-shard.mjs` LPT Partitioning)

All 36 `app/frontend/tests/e2e/*.spec.ts` files (35 active = 234 tests + 1 `@perf`-tagged) partitioned via `node scripts/e2e-shard.mjs --summary <N>`:

| Candidate | Shards | Weight Range | Est. PW Makespan (2w) | Sum PW Makespan | Est. Web E2E Total (~50s setup/shard) | Decision |
|---|---:|---:|---:|---:|---:|---|
| 10 native (baseline) | 10 | `0`–`164s` | `0`–`138s` | `380s` | `17.55` runner-min | Empty shard 7 + 194s shard 6 |
| **5 balanced (adopted)** | **5** | **`115s` each** | **`58s`–`115s`** | **`351s`** | **`~10.0` runner-min (`-7.5m`)** | **Optimal**: zero empty shards, `settings-agents` uncontended on 1 dedicated rig (`GRID_E2E_WORKERS=1`), all 5 shards ≤ 3m |
| 6 balanced | 6 | `90s`–`115s` | `46s`–`115s` | `360s` | `~11.0` runner-min | Same `115s` max bound, +1 runner VM overhead |
| 7 balanced | 7 | `75s`–`115s` | `40s`–`115s` | `373s` | `~12.1` runner-min | Same `115s` max bound, +2 runner VMs overhead |

### Adopted 5-Shard Web E2E Layout (`scripts/e2e-shard.mjs --summary 5`)

- **Shard 1/5** (1 spec, `GRID_E2E_WORKERS=1`, weight `115s`): `settings-agents.spec.ts` (42 tests, full 4 vCPUs dedicated)
- **Shard 2/5** (8 specs, `GRID_E2E_WORKERS=2`, weight `115s`, est `59s`): `plan-dag.spec.ts`, `grid-surface-polish.spec.ts`, `workspace-launcher.spec.ts`, `mobile-layout.spec.ts`, `update-chip-watch.spec.ts`, `top-bar-persistence.spec.ts`, `grid-pure-gmux.spec.ts`, `grid-terminal-perf.spec.ts`
- **Shard 3/5** (9 specs, `GRID_E2E_WORKERS=2`, weight `115s`, est `58s`): `plan-clear-queue.spec.ts`, `host-system-card.spec.ts`, `announcements.spec.ts`, `major-update-confirm.spec.ts`, `grid-chrome-parity.spec.ts`, `openai-mcp.spec.ts`, `restart-menu-dev.spec.ts`, `connection-budget.spec.ts`, `host-health-home.spec.ts`
- **Shard 4/5** (9 specs, `GRID_E2E_WORKERS=2`, weight `115s`, est `59s`): `settings-dialog.spec.ts`, `telemetry-notice.spec.ts`, `settings-remote.spec.ts`, `present-viewer.spec.ts`, `settings-agent-mcp.spec.ts`, `linear-auth.spec.ts`, `create-workspace-at-folder.spec.ts`, `top-bar-refresh.spec.ts`, `pwa-assets.spec.ts`
- **Shard 5/5** (9 specs, `GRID_E2E_WORKERS=2`, weight `115s`, est `60s`): `grid-terminal.spec.ts`, `grid-workspace.spec.ts`, `grid-sidebar.spec.ts`, `settings-agent-clis.spec.ts`, `grid-host-overview.spec.ts`, `tooltips.spec.ts`, `restart-menu.spec.ts`, `control-gallery.spec.ts`, `telemetry.spec.ts`

Desktop E2E reduced from `3` shards (`89s`, `66s`, `80s` = `3.92` runner-min) to **`2` shards** (`shard: [1, 2]`), cutting 1 runner VM (~1 runner-min) while staying under 2 minutes per shard.

---

## 3. Backend `-race` Profiling Check (T003)

- Tested hard-linking (`os.Link`) instead of 30 MB binary copying in `app/backend/internal/stdioexec/stdioexec_test.go`: `42.82s → 42.05s` (`-0.77s`), proving the ~1.0s/test floor is Go's `-race` TSAN runtime init/exit per spawned child process rather than disk I/O. Reverted the no-op edit per R3 (only keep empirically faster optimizations).
- `grid/cmd/grid` (`171.3s` in `run 52743182920`) already carries SHL-154's `TestMain` doctor stubs and runs cleanly under the 6-minute deadline with zero flakes.

---

## 4. After — Live PR CI Measurement

*(Populated from live GitHub Actions CI run on this PR before review/ship.)*
