# Plan: Optimize Post-SHL-163 Grid CI Shards and Runtime Balance

**Change**: 261230-f0hc-optimize-post-shl163-ci-shards
**Intake**: `intake.md`

## Requirements

### CI Sharding: Runtime-Balanced Web E2E Sharder

#### R1: Deterministic Auto-Discovering Runtime-Balanced Web E2E Sharder
`scripts/e2e-shard.mjs` SHALL discover every `*.spec.ts` file under `app/frontend/tests/e2e/` dynamically and partition them into `N` runtime-balanced shards using Longest Processing Time (LPT) bin-packing with deterministic lexicographic tie-breaking so that:
- Every `*.spec.ts` file (including any newly added spec not yet in the weight table, which receives a default weight) appears in **exactly one** shard.
- No shard is empty for any `N <= spec_count`.
- `--list <shard>/<total>` prints the shard's spec paths (`tests/e2e/<file>`) one per line, `--summary <total>` prints per-shard estimated runtime and spec count, and `--verify <total>` exits non-zero if any spec is omitted, duplicated, or any shard is empty.

- **GIVEN** the post-SHL-163 `app/frontend/tests/e2e/` directory containing 36 `*.spec.ts` files (including `settings-agents.spec.ts` with 42 tests)
- **WHEN** `node scripts/e2e-shard.mjs --list <i>/5` runs for `i = 1..5`
- **THEN** the union of outputs equals all 36 `*.spec.ts` files with zero duplicates, zero empty shards, and balanced estimated runtimes across all 5 shards.

### CI Workflows: Reduced Balanced Shard Matrix

#### R2: Reduce Web E2E (`10 → 5`) and Desktop E2E (`3 → 2`) Shards in `.github/workflows/ci.yml`
`.github/workflows/ci.yml` SHALL reduce the `e2e` matrix from 10 shards to 5 runtime-balanced shards driven by `scripts/e2e-shard.mjs` (preserving `GRID_E2E_WORKERS: 2`, isolated rigs, failure artifact uploads, and `ci-gate`), reduce the `desktop` matrix from 3 shards to 2 shards (`shard: [1, 2]`), and remove redundant `--with-deps` apt overhead from `playwright install chromium` on `ubuntu-latest` if verified green on live GitHub Actions CI — while preserving 100% test/platform coverage and Constitution § Fast Feedback's 6-minute deadline per unit.

- **GIVEN** `.github/workflows/ci.yml` on post-SHL-163 `main` (`2c135dea`, baseline 4m02s elapsed / 30.47 aggregate runner-min)
- **WHEN** CI runs on this PR
- **THEN** all 5 web E2E shards and both desktop E2E shards execute every spec, pass cleanly within 3 minutes per E2E shard (well under the 6-minute deadline), and reduce aggregate CI runner minutes significantly.

### Backend Race Critical Path

#### R3: Shard Backend `-race` (`cmd` vs `packages`) to Eliminate Wall-Clock & Contention Bottleneck
`.github/workflows/ci.yml` SHALL split `backend-test` into 2 auto-discovered package-level `-race` shards (`cmd` = `./cmd/...`, `packages` = `go list ./... | grep -v '^grid/cmd/'`, staging `app/backend/build/tmux.conf` first and failing closed if empty) with per-shard cache keys falling back to `go-race-v1-<os>-` so that `grid/cmd/grid` runs uncontended (~1m55s) in parallel with `./api` and `./internal` (~2m48s–3m07s), cutting whole-CI wall-clock below 3m and eliminating 4-vCPU lock contention while preserving 100% `-race` coverage and `ci-gate`.

- **GIVEN** the 77 Go packages in `app/backend/`
- **WHEN** `backend-test` runs its 2-shard matrix (`cmd`, `packages`)
- **THEN** the disjoint union of both shards equals `go list ./...`, both shards pass cleanly with zero race findings, and `ci-gate` gates on the full matrix.

### Post-SHL-163 Measurement & Reporting

#### R4: Record Actual Post-SHL-163 Before/After Timings and Tradeoffs
`fab/changes/261230-f0hc-optimize-post-shl163-ci-shards/benchmarks.md` SHALL record the exact post-SHL-163 Before baseline (`main` run `52743182920`, commit `2c135dea`: 10 web shards = 17.55 runner-min, 3 desktop shards = 3.92 runner-min, 18 jobs = 30.47 runner-min, 4m02s elapsed), the 5/6/7 balanced shard comparison, and actual After CI timings from this PR's live GitHub Actions run.

- **GIVEN** post-SHL-163 `main` run `52743182920` and the live CI run on this PR
- **WHEN** `benchmarks.md` is finalized
- **THEN** exact per-shard before/after durations, setup overhead, aggregate runner minutes, wall-clock delta, and tradeoffs are documented.

### Non-Goals

- Deleting or skipping any E2E, desktop, frontend, or backend test or weakening any assertion.
- Extending Constitution § Fast Feedback's 6-minute wall-clock deadline.

## Tasks

### Phase 1: Core Sharder & Tests

- [x] T001 Create `scripts/e2e-shard.mjs` (auto-discovering LPT runtime-balanced sharder calibrated with post-SHL-163 per-spec timings, supporting `--list`, `--summary`, `--verify`) and add partition/auto-discovery/determinism unit tests in `scripts/run-check.test.mjs` <!-- R1 -->

### Phase 2: Workflow & Backend Race Optimization

- [x] T002 Update `.github/workflows/ci.yml` to run 5 balanced web E2E shards via `scripts/e2e-shard.mjs`, 2 desktop E2E shards, and verify whether `playwright install chromium` works without `--with-deps` on `ubuntu-latest` while preserving `ci-gate`, failure uploads, and timeouts <!-- R2 -->
- [x] T003 Shard `backend-test` in `.github/workflows/ci.yml` into 2 auto-discovered package-level `-race` shards (`cmd` = `./cmd/...` vs `packages` = all non-`cmd` packages from `go list ./...`), verify exact disjoint package union, and record empirical `cmd` vs `packages` vs `cmd-api`/`internal` CI timings <!-- R3 -->

### Phase 3: Verification & Benchmarking

- [x] T004 Run local verification (`just test-feedback`, `just lint`, `just test-backend-race`, `node scripts/e2e-shard.mjs --verify 5`, and an end-to-end run of a balanced shard via `just test-e2e`) and write `fab/changes/261230-f0hc-optimize-post-shl163-ci-shards/benchmarks.md` with post-SHL-163 Before vs. candidate/After timing tables <!-- R4 -->

## Acceptance

### Functional Completeness

- [x] A-001 R1: `scripts/e2e-shard.mjs` dynamically discovers all `app/frontend/tests/e2e/*.spec.ts` files, assigns a default weight to unlisted specs, and partitions them deterministically into `N` balanced non-empty shards with exact 1-to-1 coverage
- [x] A-002 R2: `.github/workflows/ci.yml` runs 5 balanced web E2E shards via `scripts/e2e-shard.mjs` and 2 desktop E2E shards while preserving `GRID_E2E_WORKERS: 2`, isolated rigs, failure report uploads, `ci-gate` (`if: always()`), and the 6-minute test deadline
- [x] A-003 R3: `backend-test` in `.github/workflows/ci.yml` runs 2 auto-discovered `-race` shards (`cmd` and `packages`, staging `tmux.conf` and failing closed on empty list) whose disjoint union equals `go list ./...`, preserving 100% `-race` coverage and `ci-gate`
- [x] A-004 R4: `fab/changes/261230-f0hc-optimize-post-shl163-ci-shards/benchmarks.md` documents post-SHL-163 `main` run `52743182920` baseline timings, 5/6/7 candidate comparisons, and actual After CI timings

### Behavioral Correctness

- [x] A-005 R1: `just test-feedback` passes including new unit tests in `scripts/run-check.test.mjs` proving exact partition completeness, zero empty shards for `N=5,6,7`, and automatic inclusion of newly added specs
- [x] A-006 R2: Live CI on this PR passes all required jobs (`ci-gate` green) with every E2E and desktop shard well within the 6-minute deadline and measurably lower aggregate runner minutes than baseline `30.47` runner-min
- [x] A-007 R3: `just lint` and `just test-backend-race` pass cleanly

### Scenario Coverage

- [x] A-008 R1: `node scripts/e2e-shard.mjs --verify 5` and a live `just test-e2e` invocation with a balanced shard's spec list pass on an isolated rig

### Edge Cases & Error Handling

- [x] A-009 R1: `scripts/e2e-shard.mjs` rejects invalid shard arguments (`0/5`, `6/5`, non-numeric, `total > specCount`) with non-zero exit and clear stderr message

### Code Quality

- [x] A-010 Pattern consistency: New Node script (`scripts/e2e-shard.mjs`) matches `scripts/run-check.mjs` ESM style (`node:*` imports only, zero external deps) and workflow YAML matches existing `.github/workflows/ci.yml` style
- [x] A-011 No unnecessary duplication: Reuses `just test-e2e` and `scripts/run-check.mjs` without duplicating harness logic
- [x] A-012 Safe process execution: No shell-string `exec()`/`execSync()` calls; all subprocess calls use explicit argument arrays with timeouts

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)

## Deferred Findings

- should-fix — `.github/workflows/ci.yml:349` — `mapfile -t specs < <(node scripts/e2e-shard.mjs --list "${{ matrix.shard }}/5")` runs inside a Bash process substitution without checking the script's exit status or asserting `[ "${#specs[@]}" -gt 0 ]`; if `e2e-shard.mjs` ever exits non-zero, `just test-e2e` is invoked with zero arguments (falling back to 20 sequential shards until the 6m timeout) instead of failing closed immediately like `backend-test` does at `.github/workflows/ci.yml:99`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `scripts/e2e-shard.mjs` with auto-discovery + LPT runtime weights + `--verify` rather than static spec lists in `ci.yml` | Eliminates silent test omission when future PRs add new `*.spec.ts` files while fixing the 56-test/0-test native Playwright shard skew | S:90 R:95 A:95 D:90 |
| 2 | Certain | Run 5 balanced web E2E shards and 2 desktop E2E shards in `ci.yml`, validating on live PR CI before review/ship | Cuts 6 runner VMs (~6.5–7.5 runner-min setup overhead) while keeping every shard well inside the ≤3m target and 6m deadline | S:85 R:90 A:85 D:85 |

2 assumptions (2 certain, 0 confident, 0 tentative).
