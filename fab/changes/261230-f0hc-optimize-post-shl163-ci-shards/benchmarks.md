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

## 4. After — Live PR #8 CI Measurements (`run 52748402629` & `run 52749205037`)

Measured on GitHub-hosted `ubuntu-latest` (4 vCPU) runners on PR #8 (Node 26, `playwright install chromium` without `--with-deps`).

### Backend `-race` Split A/B (`cmd` vs `packages` vs `cmd-api` vs `internal`)

| Split | Shard 1 | Shard 2 | Combined Backend Runner-Min | Outcome |
|---|---|---|---:|---|
| 1 shard (baseline `52743182920`) | `all` (`239s`, up to `316s` + `internal/operator` 5s flock flake) | — | `3.98m` | 4m+ bottleneck + 4-vCPU contention flake |
| **`2 shards: cmd` vs `packages` (`52748402629`, adopted)** | **`cmd` (`115s` = `1m55s`)** | **`packages` (`187s` cold cache write; `148.9s` test phase = `~2m48s` warm)** | **`5.03m`** (`~4.7m` warm) | **Best balance**: `grid/internal/operator` dropped `15.9s → 6.8s` (zero flake), `cmd` dropped `171s → 95s` uncontended |
| `2 shards: cmd-api` vs `internal` (`52749205037`) | `cmd-api` (`216s` = `3m36s`, `cmd/grid` contended with `api` +55s) | `internal` (`146s` = `2m26s`) | `6.03m` | Slower max (`3m36s`) and `+1.0m` higher cost than `cmd` vs `packages` |

### End-to-End CI Comparison (Baseline `52743182920` vs. Adopted `52748402629`)

| Job | Before (`52743182920`, 18 jobs) | After (`52748402629`, 13 jobs) | Delta |
|---|---:|---:|---:|
| `Backend -race (cmd)` | `239s` (single job) | **`115s` (`1m55s`)** | — |
| `Backend -race (packages)` | — | **`187s` (`3m07s`, `148.9s` tests)** | **-52s wall-clock** |
| **Backend `-race` Aggregate** | **`239s` (`3.98m`, 1 job)** | **`302s` (`5.03m`, 2 jobs)** | `+63s` (`+1.05m`, eliminates 4-vCPU flake) |
| `E2E (shard 1/5)` (`settings-agents`, 1 rig) | `194s` (max shard 6/10) | **`167s` (`2m47s`)** | **`-27s` (`≤ 3m`)** |
| `E2E (shard 2/5)` (8 specs, 2 rigs) | — | **`95s` (`1m35s`)** | — |
| `E2E (shard 3/5)` (9 specs, 2 rigs) | — | **`144s` (`2m24s`)** | — |
| `E2E (shard 4/5)` (9 specs, 2 rigs) | — | **`116s` (`1m56s`)** | — |
| `E2E (shard 5/5)` (9 specs, 2 rigs) | — | **`118s` (`1m58s`)** | — |
| **Web E2E Aggregate** | **`1,053s` (`17.55m`, 10 jobs)** | **`640s` (`10.67m`, 5 jobs)** (`9.72m` on `52745960811`) | **`-413s` (`-6.88m`, `-39.2%`)** |
| `Desktop (shard 1/2)` (incl. unit tests) | `89s` (1/3) | **`97s` (`1m37s`)** | `+8s` |
| `Desktop (shard 2/2)` | `66s` + `80s` (2/3, 3/3) | **`108s` (`1m48s`)** | `-38s` |
| **Desktop E2E Aggregate** | **`235s` (`3.92m`, 3 jobs)** | **`205s` (`3.42m`, 2 jobs)** (`3.12m` on `52749205037`) | **`-30s` (`-0.50m`, `-12.8%`)** |
| `Frontend (vitest + tsc)` | `140s` (`2.33m`) | **`119s` (`1m59s`)** | `-21s` |
| `Backend (lint + release + CLI demos)` | `138s` (`2.30m`) | **`162s` (`2m42s`)** | `+24s` |
| `Code bridge (tsc + node --test)` | `20s` (`0.33m`) | **`16s` (`0.27m`)** | `-4s` |
| `ci-gate` | `3s` | **`3s`** | `0s` |
| **Total Aggregate Runner Time** | **`1,828s` (`30.47m`, 18 jobs)** | **`1,447s` (`24.12m`, 13 jobs)** | **`-381s` (`-6.35m`, `-20.8%`)** |
| **CI Elapsed Wall-Clock** | **`4m02s` (`242s`)** | **`~3m07s` (`187s` cold / `~2m50s` warm)** | **`-55s` to `-72s` (`-23%` to `-30%`)** |

### Warm-Cache Final Measurement (`run 52750447987` on `b61b83fc`)

Once per-shard Go `-race` caches warmed, every single one of the 13 CI jobs finished in **≤ 2m52s** with **`23.57` aggregate runner-min** (saving **`6.90` runner-min = `-22.6%`** and **`-70s` (`-29%`)** wall-clock vs baseline `30.47m` / `4m02s`):
- `Backend -race (cmd)`: **`1m58s`** · `Backend -race (packages)`: **`1m45s`** (combined **`3.72m`**, faster in both wall-clock AND runner-min than the old single-job `3.98m`!)
- `E2E (1–5/5)`: `2m48s`, `2m20s`, `2m26s`, `1m56s`, `1m48s` (combined **`11.30m`** vs `17.55m` baseline)
- `Desktop (1–2/2)`: `1m35s`, `1m33s` (combined **`3.13m`** vs `3.92m` baseline)
- `Frontend`: `2m16s` · `Backend (lint + release + CLI demos)`: `2m52s` · `Code bridge`: `14s` · `ci-gate`: `3s`

### Key Takeaways & Tradeoffs

- **Web E2E**: Reducing `10 → 5` LPT-balanced shards + dropping `--with-deps` on `ubuntu-latest` (verified green across 3 consecutive PR runs) cut Web E2E runner time by **39%–45%** (`17.55m → 9.72m–10.67m`), eliminated the 0-test empty shard, and dropped max shard wall-clock from `3m14s` to **`2m47s` (`≤ 3m`)**.
- **Desktop E2E**: Reducing `3 → 2` shards cut Desktop runner time by **13%–20%** (`3.92m → 3.12m–3.42m`) while keeping both shards under 2 minutes (`1m28s–1m48s`).
- **Backend `-race`**: Splitting `backend-test` into 2 auto-discovered shards (`cmd` vs `packages`, +19s setup overhead) cut `cmd/grid` from `171s` to **`95s` (`1m55s` total)**, cut `grid/internal/operator` from `15.9s` (flaky) to **`6.8s`** (zero flake), and dropped max job duration from `3m59s` (up to `5m16s`) to **`~2m48s–3m07s`** — bringing total CI wall-clock into the **~3-minute band** while still saving **>6.3 aggregate runner minutes (-21%)** overall.

