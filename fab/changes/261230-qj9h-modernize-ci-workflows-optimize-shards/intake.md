# Intake: Modernize Grid and gmux CI Workflows and Optimize Grid Shards

**Change**: 261230-qj9h-modernize-ci-workflows-optimize-shards
**Created**: 2026-12-30

## Origin

Initiated from Linear plan **Grid Client–Server Architecture (`70174c527c42`)**, issue **SHL-154** (consolidated from **SHL-164**), one-shot invocation via `/fab-new`.

- **Issue URL**: https://linear.app/shllai/issue/SHL-154/ci-modernize-grid-and-gmux-workflows-and-optimize-grid-shards
- **Plan URL**: https://linear.app/shllai/project/grid-client-server-architecture-70174c527c42
- **Policy**: Authority `build`, Merge mode `merge-auto`, Base branch `main`

> ## Workflow updates
> Review every workflow in shllai/grid and shllai/gmux, including releases. Target Node 26. Distinguish Node installed for project commands from the runtime used by JavaScript actions. Check support on hosted and self-hosted runners and flag any gaps. Inventory other useful updates to action versions, runners, caching, permissions and deprecated settings. Preserve platform coverage and release behavior.
>
> ## Shard count after cleanup
> Measure per-shard runtimes, setup overhead and workload balance across representative post-cleanup CI runs. Compare the current layout with fewer, rebalanced shards. Reduce the count if it saves runner time without materially slowing feedback. Preserve test coverage, platform coverage and project time limits. Record before and after timings and the recommended shard count.
>
> Coordinate with SHL-140 and use the surviving workflows. At gmux v0.1.4 the project builds with Cargo and has no setup-node step. Check action runtimes independently. SHL-163 supplies the baseline for shard measurements.
>
> Consolidated from SHL-164.
>
> ## Migration preparation
> One implementation PR in shllai/grid against main. Review gmux workflows read-only and record any gmux changes as independent recommendations. SHL-140 has merged. Work concurrently with SHL-163 on profiling, workflow updates and failure handling. Keep the final shard decision for the cleaned-up test set. Compare against SHL-163’s revision before merge. If that revision is pending, mark the comparison outstanding in the PR and retain the existing shard count until verified.
>
> - Investigate main run 52691274466 (job 163068369009). The Operator → DAG palette test failed to find dag-viewport, and the rig remained live 268 seconds after Playwright reported results. Diagnose both symptoms and check failure cleanup without hiding failures.
> - Profile backend race tests, particularly grid/cmd/grid. Across seven successful runs the median CI duration was 4m12s, about 30 aggregate runner minutes. Web shard 6 took a median 193s vs 60s for shard 7. Evaluate 5–7 balanced shards as candidates. Aim for ≤3 minutes elapsed and ≤20 runner minutes where feasible. Report actual timings and tradeoffs.
> - Preserve ci-gate, race, release and platform coverage, all assertions and the six-minute test unit deadline. Use isolated rigs. Leave legacy route/test deletion to SHL-163.

## Why

1. **Workflow and runtime drift across Grid and gmux**: Grid's surviving GitHub Actions workflows (`.github/workflows/ci.yml`, `pages.yml`, `release.yml`, post-SHL-140) still pin `node-version: 24` even though `app/frontend` and `app/code-bridge` already declare `@types/node: ^26.6.12`, pin `e2e` and `desktop` to `ubuntu-24.04` with a stale comment citing Playwright `1.59.1` (while `package.json` is now `@playwright/test: ^1.66.0`), and carry stale `pnpm/action-setup` comments for `app/code-bridge` (which now declares `packageManager: pnpm@10.33.0`). JavaScript action runtimes (`runs.using` in each pinned action's `action.yml`) and self-hosted macOS runner readiness (`.github/SELF_HOSTED_MACOS.md`) have not been audited for Node 26 / modern action runtime compatibility. Meanwhile, `shllai/gmux` (at v0.1.4) uses unpinned mutable tags (`actions/checkout@v4`, `actions/cache@v4`, `dtolnay/rust-toolchain@stable`) whose JavaScript action runtimes need an independent read-only audit.
2. **Slow, skewed CI feedback and wasted runner minutes**: Across seven recent successful `main` runs, median CI wall-clock duration was **4m12s** with ~**30 aggregate runner minutes**. Web E2E runs 10 shards with severe skew — shard 6 takes a median **193s** while shard 7 finishes in **60s** — burning redundant per-shard setup overhead (Go/Node/pnpm/tmux/gmux/Playwright setup × 10 runners) while still bottlenecking wall-clock time on the heaviest shard. Backend `go test -race` (especially `grid/cmd/grid`) also contributes to critical-path runtime and has not been systematically profiled.
3. **Unexplained CI flake and 268-second teardown hang**: On `main` run `52691274466` (job `163068369009`), the `Operator → DAG` command-palette test in `app/frontend/tests/e2e/plan-dag.spec.ts` failed to find `[data-testid="dag-viewport"]`, and the E2E rig stayed alive for **268 seconds** after Playwright finished reporting results. Leaving an undiagnosed teardown hang wastes ~4.5 runner minutes on every failing shard and risks hitting Constitution § Fast Feedback's 6-minute hard deadline before diagnostics and artifact upload can complete cleanly.

Without addressing these together, Grid carries outdated CI runtimes and stale workarounds, pays ~50% excess runner minutes for skewed shards, and suffers slow failure feedback from hung rigs.

## What Changes

### 1. Grid Workflow Modernization (`.github/workflows/ci.yml`, `pages.yml`, `release.yml`, `.github/SELF_HOSTED_MACOS.md`)

Audit every surviving workflow in `shllai/grid` (post-SHL-140: `ci.yml`, `pages.yml`, `release.yml`) and apply verified updates while preserving platform coverage (`linux`/`darwin`/`windows`, 4-way Go binary cross-compile, stock-tmux compat, `ci-gate`) and release semantics:

- **Target Node 26 for project commands**:
  - Update `actions/setup-node` `node-version` from `24` to `26` across `ci.yml` (`frontend`, `code-bridge`, `e2e`, `desktop`) and `release.yml` (`prepare`, `desktop-macos`, `desktop-linux`, `desktop-windows`), verifying compatibility with Vite 8, Vitest 5, TypeScript 7, Playwright `^1.66.0`, `vsce` `^4.1.1`, Electron `^45.7.0`, and `electron-builder` `^26.18.0`.
  - Audit self-hosted runner `[self-hosted, parallels-macos]` (`.github/SELF_HOSTED_MACOS.md`, which currently documents `/opt/homebrew/opt/node@24/bin` and Node 24): check whether `actions/setup-node` with `node-version: 26` works cleanly on the Parallels ARM64 macOS runner or requires a runner-side update; update `.github/SELF_HOSTED_MACOS.md` and explicitly flag any self-hosted runner gap if not verifiable from GitHub-hosted CI.
- **Distinguish project Node from JavaScript action runtimes**:
  - Inspect `action.yml` (`runs.using`) for every action pinned in `ci.yml`, `pages.yml`, and `release.yml`:
    - `actions/checkout` (currently `v7.0.1`)
    - `actions/setup-go` (currently `v7.1.0`)
    - `actions/setup-node` (currently `v7.2.0`)
    - `actions/cache` (currently `v6.1.0`)
    - `pnpm/action-setup` (currently `v6.1.1`)
    - `extractions/setup-just` (currently `v4`)
    - `actions/upload-artifact` (currently `v7.0.2`)
    - `actions/download-artifact` (currently `v8.0.2`)
    - `actions/upload-pages-artifact` (currently `v5.0.0`)
    - `actions/deploy-pages` (currently `v5.0.1`)
    - `softprops/action-gh-release` (currently `v3.0.6`)
  - Record each action's current version, latest release, commit SHA, and declared JS runtime (`node20` / `node24` / `node26` / composite / docker). Upgrade any outdated or deprecated-runtime actions while maintaining full 40-char SHA pinning with `# vX.Y.Z` comments. Flag any action whose upstream still runs on an older Node runtime or lacks hosted/self-hosted support.
- **Runners, caching, permissions, timeouts, and stale config cleanup**:
  - Evaluate migrating `e2e` and `desktop` from `ubuntu-24.04` back to `ubuntu-latest` (26.04) now that `@playwright/test` is `^1.66.0` (stale comment still references `1.59.1`). Verify in live CI; retain `ubuntu-24.04` only if a concrete incompatibility remains (and update the comment with the real reason).
  - Fix stale `pnpm/action-setup` config in `code-bridge` job: `app/code-bridge/package.json` now declares `"packageManager": "pnpm@10.33.0"`, so it no longer needs to borrow `app/frontend/package.json` (or confirm lockstep intent and update comment).
  - Audit least-privilege `permissions` across `ci.yml`, `pages.yml`, and `release.yml` (e.g. scoping `contents: write` to only the jobs in `release.yml` that create/upload/edit releases or tags, keeping `build-binary` read-only).
  - Audit `timeout-minutes` on jobs/steps, cache keys/paths (Go race cache, pnpm store, Playwright browsers, pinned tmux/gmux, golangci-lint), and any deprecated workflow settings or warnings emitted in recent CI logs.

### 2. Read-Only Review of `shllai/gmux` Workflows

Inspect `shllai/gmux` `.github/workflows/ci.yml` and `.github/workflows/release.yml` strictly **read-only** (no commits or PRs to `shllai/gmux`):

- Confirm gmux `v0.1.4` builds with Cargo/Rust (+ Zig 0.17.1 for `libghostty-vt`) and has no `setup-node` step.
- Audit all actions used in gmux (`actions/checkout@v4`, `actions/cache@v4`, `actions/cache/restore@v4`, `dtolnay/rust-toolchain@stable`, and any release/artifact actions in the tail of `gmux/release.yml`): check their JS runtimes (`runs.using`), unpinned mutable major tags vs SHA pins, runner images (`ubuntu-latest`, `ubuntu-24.04`, `ubuntu-24.04-arm`, `macos-15-intel`), permissions (`ci.yml` missing top-level `permissions: contents: read`?), Cargo caching, and deprecated settings.
- Record concrete, independent recommendations for `shllai/gmux` in the PR body and `## Result` handoff (and propose a follow-up sub-issue via `xk plan propose` only if requested/warranted by policy, without opening untracked PRs).

### 3. CI Failure & 268-Second Rig Hang Diagnosis (`run 52691274466`, `job 163068369009`)

Fetch and analyze the logs and code behind `https://github.com/shllai/grid/actions/runs/52691274466/job/163068369009`:

- **Symptom A — `Operator → DAG` palette test failed to find `dag-viewport`**:
  - Locate the failing test in `app/frontend/tests/e2e/plan-dag.spec.ts` (around line 780) and trace the palette action → route navigation → plan/DAG data hydration → `[data-testid="dag-viewport"]` render path.
  - Identify root cause (e.g., async state/API timing, palette selection race, route transition before state load, or application bug) and apply a proper fix without weakening assertions or hiding real failures.
- **Symptom B — Rig remained live 268s after Playwright reported results**:
  - Trace the full exit path on Playwright failure across `scripts/run-check.mjs`, `scripts/test-e2e.sh` (including `cleanup()`, `DEV_PGIDS`, `wait`, `gmuxd` / `tmux` teardown, lock/slot fd handling), and `app/frontend/tests/e2e/global-teardown.ts`.
  - Identify what kept the process group or stdout/stderr pipe or child process open for 268s until `run-check.mjs` hit the 360s deadline (or wait timeout).
  - Fix teardown so both passing and failing E2E runs promptly kill/reap every spawned rig process (Go backend, Vite, `gmuxd`, `tmux`, orphaned Chromium/workers) and exit with Playwright's real exit code within seconds — without masking failures or swallowing diagnostics/reports.
  - Add or update regression tests (`scripts/run-check.test.mjs` or harness cleanup tests) covering prompt failure teardown.

### 4. Backend `-race` Profiling (`app/backend/...`, especially `grid/cmd/grid`)

- Profile `just test-backend-race` (`go test -race -json ./...` via `scripts/test-backend-race.sh`) on isolated rigs to obtain per-package and per-test wall-clock timings, with focused analysis on `grid/cmd/grid` and any other packages >10s.
- Identify why slow tests take long under `-race` (e.g. subprocess spawns, serial sleeps/timeouts, missing `t.Parallel()`, redundant binary compiles, heavy fixtures).
- Implement safe, assertion-preserving optimizations to cut backend `-race` duration (while keeping 100% of tests running under `-race`, full race detection intact, and isolated test sockets/state). Record before/after per-package timings.

### 5. E2E Shard Rebalancing & SHL-163 Coordination

- Collect baseline per-shard and per-spec runtime breakdowns across representative CI runs (starting from the brief's 7-run baseline: median **4m12s** wall-clock, ~**30 aggregate runner minutes**, web shard 6 median **193s** vs shard 7 **60s** across 10 shards × 36 web specs, plus 3 desktop shards × 8 desktop specs).
- Quantify fixed per-shard setup overhead (checkout, Go/Node/pnpm/tmux/gmux/Playwright restore + install + backend build + rig boot) vs actual Playwright execution time.
- Evaluate **5, 6, and 7 balanced web E2E shards** as candidates (measuring both Playwright's native `--shard=i/N` and, if file-count sharding still produces severe skew, deterministic runtime-balanced partitioning across the 36 specs). Target **≤ 3 minutes elapsed** and **≤ 20 aggregate runner minutes** where feasible while keeping every unit well under Constitution § Fast Feedback's **6-minute hard limit**.
- **Coordination with SHL-163**:
  - Do NOT delete legacy routes or legacy tests — leave those to SHL-163.
  - Before merging, check whether SHL-163 has merged to `main`.
  - If SHL-163 has merged: rebase/re-measure on the cleaned-up test set and apply the optimal shard count.
  - If SHL-163 is still pending: **retain the existing 10-shard count** in `.github/workflows/ci.yml` (and 20 local shards in `justfile`), mark the post-SHL-163 comparison as **outstanding** in the PR description, and record the measured before/after timings, per-spec profile, balancing analysis, and recommended shard count (5–7) ready for post-SHL-163 activation.

### 6. Completion & Handoff Contract

- One scoped PR in `shllai/grid` targeting `main` with `(SHL-154)` in the title and `Closes SHL-154` in the body.
- Include full workflow audit table (Grid + read-only gmux recommendations), Node 26 project-vs-action runtime matrix, hosted/self-hosted runner gap report, `run 52691274466` root-cause writeup, backend `-race` profile, and shard before/after timing comparison.
- Record a concise (<10 lines) `## Result` handoff via `xk plan result SHL-154 "<outcome, invariants, caveats>"` before finishing.

## Affected Memory

- `hexokit/build-and-release`: (modify) Update CI and release workflow documentation for Node 26, audited action versions/runtimes, runner labels, self-hosted macOS runner requirements, and least-privilege permissions.
- `hexokit/architecture/testing`: (modify) Update CI E2E shard configuration / balancing notes, failure-cleanup teardown behavior, and backend `-race` profiling/harness details.

## Impact

- **Workflows & CI docs**: `.github/workflows/ci.yml`, `.github/workflows/pages.yml`, `.github/workflows/release.yml`, `.github/SELF_HOSTED_MACOS.md`
- **Test harnesses & scripts**: `scripts/test-e2e.sh`, `scripts/run-check.mjs`, `scripts/run-check.test.mjs`, `scripts/test-backend-race.sh`, `justfile`
- **Frontend E2E tests & teardown**: `app/frontend/tests/e2e/plan-dag.spec.ts`, `app/frontend/tests/e2e/global-teardown.ts`, `app/frontend/playwright.config.ts` (and related app code only if the `dag-viewport` failure reveals a real app bug)
- **Backend tests**: `app/backend/cmd/grid/*_test.go` (and any other slow backend `-race` test packages identified during profiling)
- **External (read-only)**: `shllai/gmux` `.github/workflows/ci.yml` and `.github/workflows/release.yml` (recommendations only — no edits)

## Open Questions

- Has `SHL-163` merged by the time this PR is ready for merge, or will the final shard-count reduction be deferred with the comparison marked outstanding? (Resolved mechanically by checking `main` before merge per the issue brief.)
- Does the self-hosted `[self-hosted, parallels-macos]` runner (`parallels-macos-arm64`) currently have Node 26 / compatible `actions/runner` installed, or does upgrading `desktop-macos` to Node 26 require a host-side Homebrew/runner update? (Audit and flag in PR/docs during implementation.)

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Review `shllai/gmux` workflows strictly read-only and record recommendations in the Grid PR body and `xk plan result` handoff | Issue brief explicitly mandates one PR in `shllai/grid` against `main` and read-only gmux review with independent recommendations | S:95 R:95 A:95 D:95 |
| 2 | Certain | Keep all GitHub Actions pinned to full 40-char commit SHAs with `# vX.Y.Z` version comments | Established security convention across all three existing workflows (`ci.yml`, `pages.yml`, `release.yml`) | S:80 R:95 A:95 D:95 |
| 3 | Certain | Retain the existing 10-shard count in `ci.yml` if SHL-163 has not merged to `main` before this PR merges, documenting 5–7 shard timings and marking the post-cleanup comparison outstanding | Explicitly mandated by SHL-154 Migration Preparation; verified `gh pr list` shows SHL-163 not yet merged | S:95 R:90 A:95 D:95 |
| 4 | Certain | Target Node 26 in `actions/setup-node` across Grid CI and release workflows while verifying hosted and self-hosted runner compatibility and flagging any self-hosted macOS runner gaps | Explicitly requested in SHL-154; `app/frontend` and `app/code-bridge` already declare `@types/node: ^26.6.12`; `.github/SELF_HOSTED_MACOS.md` currently documents Node 24 | S:85 R:85 A:80 D:80 |
| 5 | Certain | Re-evaluate moving `e2e` and `desktop` runners from `ubuntu-24.04` to `ubuntu-latest` (26.04) since `@playwright/test` is now `^1.66.0`, keeping `ubuntu-24.04` only if CI proves an incompatibility | Stale comment in `ci.yml` cites Playwright `1.59.1`, whereas `docs/memory/hexokit/architecture/testing.md` notes `>= 1.61` supports `ubuntu-26.04` | S:70 R:90 A:80 D:75 |
| 6 | Confident | Start shard evaluation with Playwright's native `--shard=i/N` for N=5..7 and only introduce lightweight deterministic runtime-weighted partitioning if native sharding cannot eliminate heavy skew within the ≤3m elapsed / ≤20 runner-min targets | Preserves simplicity and `just test-e2e` compatibility first, while keeping runtime-weighted partitioning available if lexicographic sharding remains skewed | S:70 R:80 A:75 D:65 |
| 7 | Confident | Use `No evidence: CI workflow and test-harness change with no observable UI or CLI output change` (plus full before/after timing tables and CI logs) unless the `dag-viewport` fix changes observable UI behavior | Constitution § PR Evidence and `shll standards pr-evidence` exempt non-observable CI/harness changes while requiring Playwright verification if UI code changes | S:65 R:85 A:80 D:75 |

7 assumptions (5 certain, 2 confident, 0 tentative, 0 unresolved).
