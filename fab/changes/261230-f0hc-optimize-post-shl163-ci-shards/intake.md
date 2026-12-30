# Intake: Optimize Post-SHL-163 Grid CI Shards and Runtime Balance

**Change**: 261230-f0hc-optimize-post-shl163-ci-shards
**Created**: 2026-12-30

## Origin

Follow-up to **SHL-154** (`261230-qj9h-modernize-ci-workflows-optimize-shards`, merged as PR #6) triggered immediately after **SHL-163** (`261230-54op-finish-legacy-hexokit-route-cleanup`, merged as PR #7 at `2c135dea`) landed on `main`.

SHL-154 retained the 10-shard web E2E layout with the post-SHL-163 comparison marked outstanding. With SHL-163 now merged on `main`, the user instructed us to execute the post-SHL-163 shard reduction and rebalancing against the cleaned-up test set.

> Changes from SHL-163 have now merged

## Why

Post-SHL-163 `main` CI run **`52743182920`** (commit `2c135dea`) provides the clean baseline:

- **Total CI wall-clock**: **4m02s** (bottlenecked by `Backend (go test -race)` at `239s` and `E2E (shard 6/10)` at `194s`).
- **Total aggregate runner time (18 jobs)**: **1,828s (30.47 runner-min)** — far above SHL-154's **≤ 3 minutes elapsed** and **≤ 20 aggregate runner minutes** target.
- **Web E2E (10 shards, 36 specs / 35 active)**: **1,053s (17.55 runner-min)** across 10 runners:
  - `E2E (shard 6/10)`: **194s (3m14s)** (56 tests including `settings-agents.spec.ts` with 42 tests).
  - `E2E (shard 7/10)`: **84s** — **0 tests** (pure runner setup + rig boot + teardown!).
  - `E2E (shard 5/10)`, `8/10`, `10/10`: **79–85s** each (~55–67s pure setup overhead per shard!).
  - Across 10 shards, ~**11 runner-min** is pure setup/install/rig-boot overhead.
- **Desktop E2E (3 shards, 8 specs)**: **235s (3.92 runner-min)** (`89s`, `66s`, `80s`) — each shard pays ~45s of setup overhead for only 2–3 specs.
- **Backend `-race`**: **239s (3.98m)** (`scripts/test-backend-race.sh` `214.7s`: `grid/cmd/grid` `171.3s`, `grid/internal/stdioexec` `40.2s`, `grid/internal/tmux` `31.1s`) — the remaining wall-clock bottleneck once E2E max shard drops below 3 minutes.

Reducing and runtime-balancing shards now directly saves ~7–10 aggregate runner minutes per CI run and eliminates empty and bottlenecked shards without dropping a single test, assertion, or platform.

## What Changes

### 1. Deterministic, Auto-Discovering Runtime-Balanced Web E2E Sharder (`scripts/e2e-shard.mjs`)

Replace Playwright's test-count cumulative sharding (`--shard=i/10`, which produces a 56-test Shard 6 and 0-test Shard 7) in CI with a lightweight, zero-dependency Node script `scripts/e2e-shard.mjs`:

- **Auto-discovery (never silently drops new specs)**: Reads all `*.spec.ts` files in `app/frontend/tests/e2e/` dynamically and sorts deterministically. Any newly added spec not listed in the runtime weight table receives a sensible default weight (e.g. `15s`) and is automatically assigned to the lightest shard.
- **Runtime-weighted LPT (Longest Processing Time) bin-packing**:
  - Uses measured post-SHL-163 per-spec runtime weights (e.g., `settings-agents.spec.ts`, `plan-dag.spec.ts`, `grid-terminal.spec.ts`, etc.) to partition all specs into `N` balanced shards.
  - Because `GRID_E2E_WORKERS=2` runs 2 spec files concurrently per shard, each shard is balanced for total weight AND avoids pairing two heavy specs when another shard has capacity, while ensuring every shard receives at least 2 spec files (keeping both workers utilized).
  - Supports `--list <shard>/<total>` (prints relative spec paths for `just test-e2e`), `--summary <total>` (prints per-shard estimated runtime, spec count, and balance stats), and `--verify <total>` (asserts exact 1-to-1 partition coverage across all `*.spec.ts` with zero duplicates, zero omissions, and zero empty shards).
- **Unit tests** in `scripts/run-check.test.mjs` verifying partition completeness (union == all `app/frontend/tests/e2e/*.spec.ts`, pairwise disjoint, non-empty shards for `N=5, 6, 7`), automatic inclusion of synthetic unknown specs, and deterministic output.

### 2. Reduce & Rebalance CI Web E2E Shards (`10 → 5` or `6` verified) and Desktop Shards (`3 → 2`) in `.github/workflows/ci.yml`

- Measure post-SHL-163 per-spec web E2E timings (and confirm whether SHL-163's edits to `workspace-launcher.spec.ts` / `plan-clear-queue.spec.ts` changed weights).
- Evaluate `N=5`, `N=6`, and `N=7` balanced web shards on real post-SHL-163 data; adopt **5 balanced web E2E shards** (unless live CI shows 6 is strictly needed to stay ≤ 3m elapsed with comfortable variance headroom under the 6m hard deadline):
  - `ci.yml` `e2e` matrix: `shard: [1, 2, 3, 4, 5]` invoking `scripts/e2e-shard.mjs` to resolve the shard's spec list and passing it to `just test-e2e` (preserving `GRID_E2E_WORKERS: 2`, `timeout-minutes: 10`, isolated rigs, failure report upload, and `ci-gate`).
  - Also test whether `playwright install chromium` (without `--with-deps`) succeeds on `ubuntu-latest` (26.04) — if green in live CI, remove `--with-deps` to save ~10–15s per shard; if Chromium needs any missing library on 26.04, keep `--with-deps`.
- Evaluate reducing `desktop` matrix from `3` shards (`89s`, `66s`, `80s` = `235s`) to **`2` shards** (`shard: [1, 2]`, ~`95–110s` each = `~200s`, saving ~1 runner VM while staying well under 2m elapsed and the 6m deadline).
- Keep `justfile` local `test-e2e` / `test-desktop-e2e` shard defaults bounded and consistent with Constitution § Fast Feedback (6-minute unit limit).

### 3. Safe Backend `-race` Critical-Path Trim (if needed to break ≤ 3m wall-clock)

Inspect post-SHL-163 `Backend (go test -race)` (`239s` job / `214.7s` `scripts/test-backend-race.sh`, bottlenecked by `grid/cmd/grid` `171.3s` and `grid/internal/stdioexec` `40.2s`):
- Apply any clean, zero-flake, assertion-preserving speedups (e.g. `stdioexec` symlink/hardlink binary copy without `ETXTBSY`, or safe `cmd/grid` test speedups that do NOT defer `sharedTestBinary` into parallel contention) to bring `Backend (go test -race)` closer to ≤ 3m wall-clock without losing a single `-race` test or adding runner minutes.

### 4. Record Post-SHL-163 Before/After Timings & Update SHL-154 Result

- Record the exact post-SHL-163 Before (`run 52743182920`: 10 web + 3 desktop shards, 4m02s elapsed, 30.47 runner-min) vs. After (live PR CI run with balanced shards) timing comparison in `fab/changes/261230-f0hc-optimize-post-shl163-ci-shards/benchmarks.md` and the PR body.
- Update `docs/memory/hexokit/architecture/testing.md` during hydrate with the new balanced shard count, `scripts/e2e-shard.mjs` contract, and measured post-SHL-163 timings.
- Update `SHL-154` handoff via `xk plan result SHL-154` noting the follow-up PR and final verified post-SHL-163 shard timings.

## Affected Memory

- `hexokit/architecture/testing`: (modify) Document the post-SHL-163 balanced E2E shard layout (5 web shards via `scripts/e2e-shard.mjs`, 2 desktop shards) and updated CI timing profile.

## Impact

- `.github/workflows/ci.yml`
- `scripts/e2e-shard.mjs` (new)
- `scripts/run-check.test.mjs`
- `justfile` (only if local desktop/web shard defaults change)
- `app/backend/internal/stdioexec/stdioexec_test.go` and/or `app/backend/cmd/grid/*_test.go` (only if safe, verified `-race` speedups are applied)
- `docs/memory/hexokit/architecture/testing.md`

## Open Questions

- Does `ubuntu-latest` (26.04) run Playwright Chromium cleanly without `--with-deps`, or are any of the 9 apt packages required at runtime? (Verified directly via live PR CI.)

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use a deterministic auto-discovering runtime-weighted LPT sharder (`scripts/e2e-shard.mjs`) rather than hardcoded spec lists in `ci.yml` | Guarantees every new `*.spec.ts` added by future PRs is automatically included in CI with zero risk of silent test drops, while eliminating the 56-test/0-test skew of Playwright's native `--shard` | S:90 R:95 A:95 D:90 |
| 2 | Certain | Base all before/after comparisons on post-SHL-163 `main` run `52743182920` (`2c135dea`) and verify the new shard layout on live GitHub Actions CI before shipping | SHL-154 mandates measuring against SHL-163's cleaned-up revision and reporting actual before/after timings | S:95 R:95 A:95 D:95 |
| 3 | Certain | Preserve 100% of E2E specs, desktop specs, assertions, `ci-gate`, `-race` coverage, isolated rigs, and the 6-minute unit deadline | Non-negotiable Constitution § Fast Feedback and SHL-154 invariants | S:95 R:95 A:95 D:95 |
| 4 | Certain | Target 5 balanced web E2E shards and 2 desktop E2E shards (falling back to 6 web shards only if live CI max shard approaches 3m+) | Measured post-SHL-163 timings show 5 web + 2 desktop shards eliminate 6 runner VMs (~6.5–7.5 runner-min saved) while keeping every shard well under 3m | S:80 R:90 A:85 D:80 |
| 5 | Certain | Only apply backend `-race` test speedups if locally and CI verified with zero `ETXTBSY`/contention regressions | Previous cycle proved `t.Parallel()` on `sharedTestBinary` regressed CI; any backend tweak must be empirically faster on 4-vCPU CI | S:75 R:90 A:85 D:80 |

5 assumptions (5 certain, 0 confident, 0 tentative, 0 unresolved).
