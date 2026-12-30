# CI Workflow Modernization, Reliability & Shard Audit (SHL-154)

**Change**: `261230-qj9h-modernize-ci-workflows-optimize-shards`
**Date**: 2026-12-30

---

## 1. Grid Workflow Audit & Project Node vs. JS Action Runtime Matrix (T001, T005)

Surviving workflows in `shllai/grid` (post-SHL-140): `.github/workflows/ci.yml`, `.github/workflows/pages.yml`, `.github/workflows/release.yml`.

### Project Node vs. Action JS Runtime Distinction

- **Project Node (`actions/setup-node` `node-version: 26`)**: Installs Node `26.x` (latest LTS Lithium `26.15.1` in `actions/node-versions`, available for `linux-x64`, `linux-arm64`, `darwin-arm64`, `darwin-x64`, `win32-x64`, `win32-arm64`) onto `PATH` for repo commands (`pnpm`, `tsc`, `vite`, `vitest`, `playwright`, `vsce`, `electron`, `electron-builder`, `node --test`). Both `app/frontend/package.json` and `app/code-bridge/package.json` already declare `@types/node: ^26.6.12`, and `app/desktop/package.json` declares `engines.node >=22.12.0`.
- **Action JS Runtime (`runs.using` in each action's `action.yml`)**: Executed by the GitHub Actions runner binary itself (hosted `ubuntu-latest` / `windows-latest` run `actions/runner v2.338.2`, which embeds `node20` and `node24`; there is no `node26` Actions runner runtime). All JS actions in Grid must target `node24` (requiring `actions/runner >= v2.327.1` on self-hosted runners).

### Grid Pinned Actions Audit

| Action | Previous Pin | Previous `runs.using` | Updated Pin | Updated `runs.using` | Notes |
|---|---|---|---|---|---|
| `actions/checkout` | `3d3c42e5aac5ba805825da76410c181273ba90b1` (`v7.0.1`) | `node24` | `3d3c42e5aac5ba805825da76410c181273ba90b1` (`v7.0.1`) | `node24` | Already latest |
| `actions/setup-go` | `d8cbb8045d7f43706b9177cceb36c1f91a6644d5` (`v7.1.0`) | `node24` | `d8cbb8045d7f43706b9177cceb36c1f91a6644d5` (`v7.1.0`) | `node24` | Already latest |
| `actions/setup-node` | `8fccf151e3ba8038c300f83b40c8fd1e94f9c5ce` (`v7.2.0`) | `node24` | `8fccf151e3ba8038c300f83b40c8fd1e94f9c5ce` (`v7.2.0`) | `node24` | Already latest; supports `node-version: 26` |
| `actions/cache` | `55cc8345863c7cc4c66a329aec7e433d2d1c52a9` (`v6.1.0`) | `node24` | `55cc8345863c7cc4c66a329aec7e433d2d1c52a9` (`v6.1.0`) | `node24` | Already latest |
| `pnpm/action-setup` | `73e46992e05b19abd31f2f3c20e0e7370d762115` (`v6.1.1`) | `node24` | `73e46992e05b19abd31f2f3c20e0e7370d762115` (`v6.1.1`) | `node24` | Already latest |
| `extractions/setup-just` | `53165ef7e734c5c07cb06b3c8e7b647c5aa16db3` (`v4`) | `composite` | `53165ef7e734c5c07cb06b3c8e7b647c5aa16db3` (`v4`) | `composite` | `v4` / `v4.0.0` latest tag |
| `actions/upload-artifact` | `cf430e030ddbb5b0abf93d22962f4752f3646cd9` (`v7.0.2`) | `node24` | `cf430e030ddbb5b0abf93d22962f4752f3646cd9` (`v7.0.2`) | `node24` | Already latest |
| `actions/download-artifact` | `9000827ccba6bdab643e8b6fd33ac0654aef8333` (`v8.0.2`) | `node24` | `9000827ccba6bdab643e8b6fd33ac0654aef8333` (`v8.0.2`) | `node24` | Already latest |
| `actions/upload-pages-artifact` | `fc324d3547104276b827a68afc52ff2a11cc49c9` (`v5.0.0`) | `composite` | `184611a949513b20f61dfa428290541c8711cfdf` (`v5.0.1`) | `composite` (uses `upload-artifact@v7.0.1`, `node24`) | Upgraded `v5.0.0` → `v5.0.1` |
| `actions/deploy-pages` | `368f82528645a54fb793d4d04e342629a3f51346` (`v5.0.1`) | `node24` | `368f82528645a54fb793d4d04e342629a3f51346` (`v5.0.1`) | `node24` | Already latest |
| `softprops/action-gh-release` | `76df9a0d4636bcedaa4271df5a97749b18adabf5` (`v3.0.6`) | `node24` | `4b16ca36ffa01f3b44351ceb81325d21f48602d5` (`v3.1.1`) | `node24` | Upgraded `v3.0.6` → `v3.1.1` |

### Runner, Config, Permissions & Self-Hosted MacOS Gaps

1. **Hosted runners (`e2e`, `desktop`)**: Previously pinned `ubuntu-24.04` with a stale comment referencing Playwright `1.59.1` (`app/frontend` and `app/desktop` are on `@playwright/test: ^1.66.0`, which supports Ubuntu 26.04 — verified locally on Ubuntu 26.04 `resolute`). Moving `e2e` and `desktop` to `ubuntu-latest` (26.04) aligns all Linux CI jobs and enables live CI verification.
2. **`code-bridge` `pnpm/action-setup`**: Previously pointed `package_json_file` at `app/frontend/package.json` with a stale comment claiming `app/code-bridge` has no `packageManager` field. `app/code-bridge/package.json` now declares `"packageManager": "pnpm@10.33.0"`, so `package_json_file: app/code-bridge/package.json` is accurate and self-contained.
3. **Least-privilege `permissions` in `release.yml`**: Previously set `permissions: contents: write` at workflow top level (granting write permission to `build-binary`). Tightening top-level `permissions: contents: read` and scoping `contents: write` only to jobs that create/mutate tags or releases (`prepare`, `publish`, `desktop-macos`, `desktop-linux`, `desktop-windows`) keeps `build-binary` strictly read-only. (`ci.yml` already has top-level `contents: read`; `pages.yml` already has `contents: read` at top level and `pages: write` / `id-token: write` scoped to `deploy`.)
4. **`timeout-minutes` hardening**: Explicit `timeout-minutes` added across jobs in `ci.yml`, `pages.yml`, and `release.yml` so hung GitHub-hosted steps fail promptly instead of waiting 360m.
5. **Self-hosted macOS runner (`[self-hosted, parallels-macos]`) gap**:
   - `gh api orgs/shllai/actions/runners` returns HTTP 403 (`admin:org` scope required), and `desktop-macos` only runs on `release.yml` (`v*` tags / `workflow_dispatch`), so the live `parallels-macos-arm64` VM state cannot be verified from PR CI.
   - `.github/SELF_HOSTED_MACOS.md` previously documented Node 24 (`/opt/homebrew/opt/node@24/bin`). Updated to document Node 26 (`/opt/homebrew/opt/node@26/bin` fallback on `PATH`, `actions/setup-node@v7.2.0` installing Node 26 `darwin-arm64`, and `actions/runner >= v2.327.1` requirement for `node24` JS actions). **Flagged gap**: confirm `actions/runner >= v2.327.1` and (optionally) `brew install node@26` on `parallels-macos-arm64` before cutting the next release tag.

---

## 2. Read-Only Audit of `shllai/gmux` Workflows (T002)

Inspected `shllai/gmux` at `v0.1.4` (`2026-12-29`) strictly read-only via GitHub API (`.github/workflows/ci.yml`, `.github/workflows/release.yml`, and `scripts/test-release.sh`). Zero edits made to `shllai/gmux`.

- **Project runtime**: `gmux` builds exclusively with Cargo/Rust (`dtolnay/rust-toolchain@stable`) and Zig `0.17.1` (for `libghostty-vt.a` on Linux). There is **no `setup-node` step** and no Node project dependency.
- **Independent JS action runtime & pinning audit**:

| Workflow | Action & Ref | Resolved SHA | `runs.using` | Risk / Finding |
|---|---|---|---|---|
| `ci.yml`, `release.yml` | `actions/checkout@v4` | `11d5960a3267...` | **`node20`** | Mutable major tag; deprecated `node20` JS action runtime |
| `ci.yml`, `release.yml` | `actions/cache@v4` | `0057852bfaa8...` | **`node20`** | Mutable major tag; deprecated `node20` JS action runtime |
| `ci.yml` | `actions/cache/restore@v4` | `0057852bfaa8...` | **`node20`** | Mutable major tag; deprecated `node20` JS action runtime |
| `ci.yml`, `release.yml` | `dtolnay/rust-toolchain@stable` | `e3de266d830a...` | `composite` | Mutable branch/tag ref (not SHA-pinned) |
| `release.yml` | `actions/upload-artifact@v4` | `ea165f8d65b6...` | **`node20`** | Mutable major tag; deprecated `node20` JS action runtime |
| `release.yml` | `actions/download-artifact@v4` | `d3f86a106a0b...` | **`node20`** | Mutable major tag; deprecated `node20` JS action runtime |
| `release.yml` | `softprops/action-gh-release@v2` | `3bb12739c298...` | **`node20`** | Mutable major tag; deprecated `node20` JS action runtime |

### Independent Recommendations for `shllai/gmux`

1. **Upgrade all `node20` JS actions to `node24` and pin 40-char SHAs with `# vX.Y.Z` comments**:
   - `actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1` (`node24`)
   - `actions/cache@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0` & `actions/cache/restore@55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0` (`node24`)
   - `actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2` (`node24`)
   - `actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2` (`node24`)
   - `softprops/action-gh-release@4b16ca36ffa01f3b44351ceb81325d21f48602d5 # v3.1.1` (`node24`)
   - `dtolnay/rust-toolchain@e3de266d830a5a8...` (pin full 40-char SHA for `stable` or a tagged release).
2. **Tighten least-privilege `permissions`**:
   - Add `permissions: contents: read` at the top of `gmux` `ci.yml` (currently missing, inheriting org/repo default token scope).
   - Move `permissions: contents: write` in `gmux` `release.yml` from top-level down to the `release` job only, keeping top-level `permissions: contents: read` so the 4-way `build` matrix has read-only tokens.
3. **Add Cargo dependency/target caching** in `ci.yml` (`~/.cargo/registry`, `~/.cargo/git`, `target/` keyed on `Cargo.lock` + `runner.os`) to avoid cold crate rebuilds on every PR.
4. **Runner consistency note**: `release.yml` uses `ubuntu-24.04` / `ubuntu-24.04-arm` + `macos-15-intel`, while `ci.yml` uses `ubuntu-latest` (26.04) + `macos-15-intel`. Note `gmux/scripts/test-release.sh` asserts the exact `release.yml` matrix tuples `{("darwin","arm64","macos-15-intel"), ("darwin","amd64","macos-15-intel"), ("linux","amd64","ubuntu-24.04"), ("linux","arm64","ubuntu-24.04-arm")}`, so any runner label update in `gmux` must update `gmux/scripts/test-release.sh` in lockstep.

---

## 3. Root-Cause Diagnosis: `main` Run `52691274466` / Job `163068369009` (T003)

### Symptom A — `Operator → DAG` Palette Failure (`dag-viewport` not found)

- **Observed failure**: In `app/frontend/tests/e2e/plan-dag.spec.ts:780`, after clicking `Activity` and `quake-scope-all` (`line 774`), opening the palette (`p2 = await openPalette(page)`), typing `"Plan: Switch to DAG view"`, and pressing `Enter`, `[data-testid="dag-viewport"]` never appeared within 5000ms.
- **Artifact evidence** (`playwright-report-shard-4` → `error-context.md`): The Command Palette dialog was **still open** with `"Plan: Switch to DAG view"` in the combobox and `'option "Plan: Switch to DAG view" [selected]'` in the listbox — proving `Enter` did not execute on the Command Palette `<input>`.
- **Root cause**: In `app/frontend/src/components/plan/plan-operator-pane.tsx:129-137`, `useEffect` focuses `textareaRef.current` whenever `[focusSignal, target]` changes and `focusSignal !== 0`. `target` is computed via `resolveHostOperatorTarget(sessionsByServer)`, which returns a new object reference on **every** `sessionsByServer` Map update. Clicking `quake-scope-all` triggers `attachServer(s.name)` (`line 74`), causing async `/ws/state` `subscribe`→`ack`→`sessions` updates that allocate a fresh `target` reference and fire `textareaRef.current?.focus()` while the Command Palette is open — stealing focus right between `p2.fill(...)` and `page.keyboard.press("Enter")`.
- **Fix (T006)**: Guard `PlanOperatorPane`'s focus effect so each `focusSignal` increment focuses at most once (tracking `lastFocusedSignalRef`), and skip focusing if a modal layer (`MODAL_LAYER_SELECTOR`) is currently open!

### Symptom B — 268-Second Post-Playwright Rig Hang (`06:03:25.741Z` → `06:07:53.367Z`)

- **Observed failure**: Playwright finished reporting (`1 flaky`, `34 passed (51.5s)`) at `06:03:25.741Z`, yet `scripts/test-e2e.sh` stayed blocked inside `run_playwright` (`without_lock_fd pnpm exec playwright test`) for **268 seconds** while both Go backends kept ticking every 30s until `scripts/run-check.mjs` hit its 345s deadline (`exit 124`) at `06:07:53.367Z`, finally triggering `SIGTERM` → `cleanup()` → `DEV_PGIDS` shutdown.
- **Root cause / compounding harness gaps**:
  1. `scripts/test-e2e.sh` invokes Playwright through `pnpm exec` with `PWTEST_CHILD_PROCESS_TIMEOUT` unset (Playwright's default child/artifact cleanup wait is **300,000ms = 5 minutes**) and no post-summary exit watchdog, so any stalled Playwright exit or worker/pnpm teardown stalls `cleanup()` until `run-check.mjs` times out at 345s (`exit 124`), masking Playwright's actual result/failure.
  2. `scripts/test-e2e.sh` `cleanup()` sends only `SIGTERM` (`kill -- "-$pgid"`) to `DEV_PGIDS` without `SIGKILL` escalation and does not bound `tmux kill-server`.
  3. `app/frontend/tests/e2e/global-teardown.ts` uses shell-string `execSync(\`tmux -L ...\`)` with **no timeout** and does not reap `gmuxd.pid` files.
  4. `scripts/run-check.mjs` only signals `-child.pid` on timeout (`stop(124)`), not when a failing/exiting test subprocess leaves lingering child processes alive in its process group.

---

## 4. Baseline Profiling: Backend `-race` & CI E2E Shards (T004)

### Backend `-race` Baseline (`just test-backend-race`)

- **CI baseline** (run `52690680299`): `[check] scripts/test-backend-race.sh · 190.1s · exit 0` (total job `216s`). Note run `52554931813` previously timed out at `345.1s` (`exit 124`).
- **Local baseline** (cold `-race` build + run): `273.1s`; warm `grid/cmd/grid` alone: `137.744s` (`[check] 148.7s`).
- **Slowest packages (CI run `52690680299` / local)**:
  - `grid/cmd/grid`: **148.37s** CI / **173.28s** local (137.74s warm) — finishes ~60s after all other packages! Nearly zero `t.Parallel()` (only 8 in `tmux_guard_test.go` across ~140 test files), plus repeated subprocess spawns in `TestMCPEndToEnd` (`6.52s`), `TestBrowserShimRunsBrowseAndFallsBack` (`6.20s`), `TestCodexHookEndToEnd` (`5.48s`), `TestAgyHookEndToEnd` (`4.19s`), `TestRiffPresetsBlockRowGating` (`3.33s`), `TestMCPRestoreProcedureE2E` (`2.98s`), `TestSkillRestoreProcedureE2E` (`2.10s`), `TestCronEditEntriesBusy` (`2.01s`), and ~30 `TestDoctor*` tests (~1s each).
  - `grid/api`: **79.97s** CI / **111.23s** local (`TestGridWS_SlowClientBoundsAndHealthySibling` `6.30s`, `TestRiffSpawnAgentPreset` `5.50s`, `TestCronListBoundsForeignLookup` `5.06s`, `TestTerminals_IsoSharedSessionSurvivesFirstClientDeath` `3.51s`, `TestSSEHubDeduplication` `3.10s`).
  - `grid/internal/stdioexec`: **39.65s** CI / **43.76s** local (`TestPool_UnsupportedFallbackAndAutoUpgrade` `13.67s`, `TestPool_CrashAndProtocolErrorsDoNotRetry` `6.96s`).
  - `grid/internal/tmux`: **27.62s** CI / **79.71s** local (`TestCallsToAHungServerReturn` `3.69s`, `TestReapTestServers_dangerousPrefixGuard` `3.60s`).
  - `grid/internal/daemon`: **23.51s** CI / **26.47s** local.
  - `grid/internal/operatorloop`: **19.48s** CI / **34.00s** local.
  - `grid/internal/gigfacts`: **17.44s** CI / **24.92s** local.

### CI Web E2E Baseline (10 Shards, `GRID_E2E_WORKERS=2`)

- **7-run `main`/PR baseline** (`52690680299`, `52680216552`, `52679682848`, `52629033016`, `52628787959`, `52613767065`, `52612978590`):
  - Median wall-clock: **252s (4m12s)** (range 224s–331s).
  - Aggregate runner time: **30.0 runner-min** median (range 28.1m–31.9m).
  - Per-shard CI setup + rig boot overhead (`total - pw`): **~47s–62s** per shard (mean ~55s/shard → **~9.2 runner-min** pure setup overhead across 10 shards!).
  - **Root cause of skew**: Playwright's default `--shard=i/10` distributes 234 tests across 35 non-`@perf` spec files by cumulative test count (~23.4 tests/shard). Because `settings-agents.spec.ts` has **42 tests** (~2 shards alone), Shard 6 receives **56 tests** (6 files, median **193s**, up to **229s**), while **Shard 7 receives 0 tests** (empty rig boot+teardown, median **60s**, min **46s**)!

### Backend `-race` After-Optimization Results (T008)

Applied safe, coverage- and assertion-preserving optimizations:
1. **`app/backend/cmd/grid/main_test.go` & `doctor_test.go`**: Added default `TestMain` stubs for `gmuxdLookPathFn`, `gmuxdVersionFn`, `hopListFn`, `doctorHTTPGet`, `ephemeralServersList`, `legacyOptionsScan` (saving `realLegacyOptionsScan` for `TestLegacyOptionsScanSkipsFailingServer`), `daemonGlobalEnv`, `tmuxVersionProbe`, `tmuxServerList`, and `hooksDoctorProbeFn` — matching `main_test.go`'s existing `autostartStatusFn`/`gig*Fn`/`tailscaleDoctorStatusFn` pattern so ~75 `TestDoctor*` tests no longer spawn live `gmuxd`/`hop`/`tmux` socket sweeps on every `runDoctorChecks()` call.
2. **`app/backend/cmd/grid/browser_shim_test.go` & `app/backend/internal/operatorloop/host_log_test.go`**: Added `t.Parallel()` to hermetic `t.TempDir()`-only tests that mutate no env vars, package globals, or `sharedTestBinary` (`TestBrowserShim*`, `TestAppendReadTrimAndDedupeHostLog`, `TestHostLoopLadder`).
3. **CI observation & `sharedTestBinary(t)` lesson (PR #6 `job/163185706884`)**: Parallelizing the three `sharedTestBinary(t)` tests (`TestMCPEndToEnd`, `TestMCPRestoreProcedureE2E`, `TestSkillRestoreProcedureE2E`) deferred the cold non-race `go build` to the tail of `grid/cmd/grid`, regressing CI `grid/cmd/grid` from `148.4s` to `180.0s` (`TestMCPRestoreProcedureE2E` running `92s+`) and adding 4-vCPU contention that caused `grid/internal/operator/TestConcurrentMultiWorkspaceOperations_RaceSafe` to hit its 5s lock timeout (`scripts/test-backend-race.sh` `247.4s`). Reverted `t.Parallel()` on those three `sharedTestBinary(t)` tests so `go build` runs once mid-suite (`TestMCPEndToEnd` `7.24s`, `TestMCPRestoreProcedureE2E` `3.01s`, `TestSkillRestoreProcedureE2E` `1.98s`) without tail-end 4-vCPU contention.

**Measured before vs. after** (`just test-backend-race`):
- **`TestDoctor*` + `TestRiffPresetsBlockRowGating` + `TestPortsRowNeverFlipsVerdict` + `TestLocaleCheckNeverFlipsVerdict` targeted suite** (under shared-host load avg ~23–30):
  - `TestRiffPresetsBlockRowGating`: `3.730s` → **`0.060s`** (**62× faster**)
  - `TestPortsRowNeverFlipsVerdict`: `1.800s` → **`0.030s`** (**60× faster**)
  - `TestDoctorReportHasAutostartRowAfterCronTicker`: `1.390s` → **`0.020s`** (**70× faster**)
  - `TestDoctorReportOKMatchesChecks`: `1.050s` → **`0.040s`** (**26× faster**)
  - `TestDoctorJSONToStdoutErrEmpty`: `0.970s` → **`0.020s`** (**48× faster**)
  - `TestDoctorQuietDropsChatterKeepsFailAndExit`: `0.890s` → **`0.020s`** (**44× faster**)
  - `TestLocaleCheckNeverFlipsVerdict`: `0.880s` → **`0.020s`** (**44× faster**)
  - `TestDoctorCommandOutput`: `0.800s` → **`0.020s`** (**40× faster**)
  - Aggregate `TestDoctor*` group: `33.393s` → **`6.619s`** (**~27s saved**, even under shared-host load avg 30!)
- **Package `-race` timings (`just test-backend-race -count=1 ./cmd/grid ./internal/operator`)**:
  - `grid/cmd/grid`: `137.744s` warm solo baseline (`173.276s` full-suite local) → **`126.711s`** (`~11s` faster than warm solo baseline; zero `TestDoctor*` tests left in slow list except `TestDoctorGigContextHookRow` `2.14s`).
  - `grid/internal/operator`: **`15.365s`** (`TestConcurrentMultiWorkspaceOperations_RaceSafe` `9.010s`, passed).

---

## 5. E2E Shard Rebalancing (5–7 Candidates) & SHL-163 Coordination (T009)

### SHL-163 Status Check

Checked `origin/main` (`git log origin/main -n 10`) and `gh pr list --repo shllai/grid --state all`:
- Merged PRs: `#1` (SHL-139), `#2` (SHL-166), `#3` (SHL-165), `#4` (SHL-140), `#5` (SHL-133).
- **SHL-163 is still PENDING** (not yet merged to `main`).
- Per SHL-154 Migration Preparation & R6:
  - Legacy routes/tests owned by SHL-163 were **not** modified or deleted.
  - `.github/workflows/ci.yml` **retains `10` web E2E shards** (`justfile` retains `20` local shards).
  - **Post-SHL-163 shard comparison is marked OUTSTANDING** until SHL-163 merges to `main`.

### Current 10-Shard Native Playwright Skew (`--shard=i/10`)

36 web E2E specs total (`35` active non-`@perf` specs = `234` tests + `1` `@perf`-tagged `grid-terminal-perf.spec.ts`), plus `8` desktop specs across `3` desktop shards.

| Shard | Native `--shard=i/10` Test Count & Specs | CI Run `52690680299` Total / PW | 7-Run Median |
|---|---|---|---|
| 1/10 | 25 tests (`announcements`, `connection-budget`, `control-gallery`, `create-workspace-at-folder`, `grid-chrome-parity`, `grid-host-overview`) | `98s` / `33.8s` | `87s` |
| 2/10 | 24 tests (`grid-pure-gmux`, `grid-sidebar`, `grid-surface-polish`, `grid-terminal`, `grid-workspace`) | `93s` / `39.6s` | `105s` |
| 3/10 | 24 tests (`host-health-home`, `host-system-card`, `linear-auth`, `major-update-confirm`, `mobile-layout`, `openai-mcp`) | `88s` / `29.0s` | `80s` |
| 4/10 | 35 tests (`plan-clear-queue`, `plan-dag`) | `107s` / `40.1s` | `102s` |
| 5/10 | 12 tests (`present-viewer`, 1 worker) | `63s` / ~`16s` | `77s` |
| 6/10 | **56 tests** (`pwa-assets`, `restart-menu-dev`, `restart-menu`, `settings-agent-clis`, `settings-agent-mcp`, `settings-agents` = 42 tests) | **`177s` / `110.2s`** | **`193s`** (max `229s`) |
| 7/10 | **0 tests** (empty shard — boots rig and exits!) | **`73s` / `0s`** | **`60s`** (min `46s`) |
| 8/10 | 20 tests (`settings-dialog`, 1 worker) | `89s` / ~`33s` | `78s` |
| 9/10 | 22 tests (`settings-remote`, `telemetry-notice`) | `85s` / `30.7s` | `78s` |
| 10/10 | 16 tests (`telemetry`, `tooltips`, `top-bar-persistence`, `top-bar-refresh`, `update-chip-watch`, `workspace-launcher`) | `68s` / `17.2s` | `73s` |

### Native `--shard=i/N` vs. Balanced Partitioning Evaluation (N = 5, 6, 7)

Fixed CI setup + backend build + Vite rig boot overhead is **~55s per shard**.

| Candidate | Native `--shard=i/N` Behavior | Balanced (LPT, 2 rigs/shard) Est. Max / Min / Skew | Est. E2E Runner-Min (vs `15.7m` at N=10) | Est. Total CI Wall / Aggregate (vs `4m12s` / `30.0m`) | Tradeoffs |
|---|---|---|---|---|---|
| **10 shards (current, retained)** | Shard 6: 56 tests (`193s`); Shard 7: **0 tests** (`60s`) | — | `15.7m` (9.2m setup) | `4m12s` / `30.0m` | Wastes ~9.2m on 10x setup incl. 1 completely empty shard |
| **7 shards (native)** | Shard 4/7: **68 tests** (`present-viewer` + `settings-agents` + 5); Shard 5/7: **0 tests** | — | ~`11.8m` | >`3m20s` | Native slicing STILL emits an empty shard and worsens max shard |
| **7 shards (balanced)** | — | `163s` / `90s` / `73s` | **`11.9m`** (`-3.8m`) | `~2m50s` / `~26.2m` | No empty shards, but still pays 7x setup (6.4m) |
| **6 shards (native)** | Shard 4/6: **56 tests**; Shard 5/6: 20 tests (1 worker) | — | ~`11.3m` | >`3m00s` | Native slicing leaves Shard 4 identical to current Shard 6 |
| **6 shards (balanced)** | — | `163s` / `96s` / `67s` | **`10.8m`** (`-4.9m`) | `~2m50s` / `~25.1m` | Good variance headroom; saves ~4.9 E2E runner-min |
| **5 shards (native)** | Shard 3/5: **68 tests** (`present-viewer` + `settings-agents` + 5) | — | ~`11.0m` | >`3m20s` | Native slicing exceeds 3m target |
| **5 shards (balanced, recommended)** | — | **`163s` / `105s` / `58s`** (Worker 0=`settings-agents`, Worker 1 paired with ~105s) | **`9.8m`–`10.7m`** (`-5.0m` to `-5.9m`) | **`~2m45s` (`≤3m`) / `~24m`** (`~20–24m` with `-race` optimization) | Best runner-min savings (`-32%` to `-38%` E2E) while staying under `3m` wall-clock and `6m` hard limit |

### Recommended Post-SHL-163 Layout

1. **Recommend `5` runtime-balanced shards** (with explicit per-shard spec lists passed to `just test-e2e <specs...>`, or a deterministic shard map checked into `scripts/`) once SHL-163 merges and removes legacy routes/tests (`~2m45s` max shard wall-clock, `~10m` E2E runner-min). Use `6` balanced shards only if SHL-163 leaves significantly more tests than expected.
2. **Do NOT use Playwright's native `--shard=i/N` at N=5..10** without either splitting `settings-agents.spec.ts` (42 tests, ~108s on 1 worker) or using deterministic runtime-balanced file lists — because `settings-agents.spec.ts` causes Playwright's cumulative-count sharder to create 56–68 test bottleneck shards and 0-test empty shards.

