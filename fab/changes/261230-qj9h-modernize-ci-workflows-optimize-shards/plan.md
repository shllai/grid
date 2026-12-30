# Plan: Modernize Grid and gmux CI Workflows and Optimize Grid Shards

**Change**: 261230-qj9h-modernize-ci-workflows-optimize-shards
**Intake**: `intake.md`

## Requirements

### CI & Release Workflows: Grid Modernization

#### R1: Target Node 26, Audit Action JS Runtimes, and Modernize Surviving Grid Workflows
All surviving workflows in `shllai/grid` (`.github/workflows/ci.yml`, `.github/workflows/pages.yml`, `.github/workflows/release.yml`) SHALL be audited and updated so that:
- Project Node steps (`actions/setup-node`) target Node 26 across CI and release jobs where supported, explicitly distinguishing project Node from each JavaScript action's own `runs.using` runtime.
- Every GitHub Action remains pinned to a full 40-character commit SHA with `# vX.Y.Z` version comment, upgraded where newer releases resolve deprecated Node runtimes or bugs.
- Hosted (`ubuntu-latest`, `ubuntu-24.04`, `windows-latest`) and self-hosted (`[self-hosted, parallels-macos]`) runner support is verified, `.github/SELF_HOSTED_MACOS.md` is updated for Node 26 requirements, and any self-hosted runner gap is explicitly flagged.
- Stale workflow config and comments (including `ubuntu-24.04` Playwright `1.59.1` pins vs `@playwright/test: ^1.66.0`, and `code-bridge` `pnpm/action-setup` `package_json_file`), least-privilege `permissions`, `timeout-minutes`, and caching are modernized while preserving `ci-gate`, `-race`, `backend-stock-tmux`, release artifacts, signing verification, and platform coverage.

- **GIVEN** the surviving workflows `.github/workflows/ci.yml`, `pages.yml`, and `release.yml`
- **WHEN** CI runs on PR/main and Release runs on tag/dispatch
- **THEN** project commands execute on Node 26, all pinned actions use current verified SHAs with documented JS runtimes, permissions follow least privilege, and every required platform/release/gate job is preserved.

### External Workflows: Read-Only gmux Audit

#### R2: Read-Only Audit of `shllai/gmux` Workflows
The `.github/workflows/ci.yml` and `.github/workflows/release.yml` workflows in `shllai/gmux` (at v0.1.4) SHALL be reviewed strictly read-only — confirming Cargo/Zig builds have no `setup-node` step, checking every JavaScript action's `runs.using` runtime independently, auditing mutable version tags, runner images, permissions, caching, and deprecated settings — and all actionable findings SHALL be recorded as independent recommendations without modifying `shllai/gmux` or opening untracked PRs.

- **GIVEN** `shllai/gmux` at v0.1.4 with `.github/workflows/ci.yml` and `.github/workflows/release.yml`
- **WHEN** the read-only audit completes
- **THEN** a complete action-runtime and modernization recommendation table for `shllai/gmux` is recorded in `fab/changes/261230-qj9h-modernize-ci-workflows-optimize-shards/audit.md` (and surfaced in the PR body and `xk plan result` handoff) with zero modifications to `shllai/gmux`.

### E2E Reliability & Teardown

#### R3: Fix `Operator → DAG` Palette `dag-viewport` Failure
The failure in `main` run `52691274466` (job `163068369009`), where the `Operator → DAG` command-palette test in `app/frontend/tests/e2e/plan-dag.spec.ts` failed to find `[data-testid="dag-viewport"]`, SHALL be diagnosed to its root cause and fixed without weakening test assertions or hiding product failures.

- **GIVEN** the `Operator → DAG` palette test in `app/frontend/tests/e2e/plan-dag.spec.ts`
- **WHEN** the test executes under `just test-e2e` on an isolated rig (including under CI load)
- **THEN** invoking the palette action deterministically transitions to the DAG view and `[data-testid="dag-viewport"]` becomes visible without timing flakes, while preserving all assertions.

#### R4: Fix 268-Second Post-Playwright E2E Rig Teardown Hang
The 268-second rig hang after Playwright reported results in `main` run `52691274466` (job `163068369009`) SHALL be diagnosed and fixed across the E2E harness (`scripts/test-e2e.sh`, `scripts/run-check.mjs`, `app/frontend/tests/e2e/global-teardown.ts`) so that both passing and failing E2E runs terminate and reap all spawned rig processes (Go backend, Vite, `gmuxd`, `tmux`, orphaned workers) promptly, release locks/sockets, preserve Playwright's true exit code and failure diagnostics/reports, and stay well inside the 6-minute deadline.

- **GIVEN** an E2E shard run where one or more Playwright tests fail or hang
- **WHEN** Playwright finishes reporting results and exits non-zero
- **THEN** the rig teardown completes within seconds (not hanging until the 360-second `run-check.mjs` timeout), all spawned rig processes and temp sockets are reaped, and the original non-zero failure exit code and Playwright report artifacts are preserved.

### Backend Race Profiling

#### R5: Profile and Safely Optimize Backend `-race` Tests
The Go backend `-race` suite (`just test-backend-race`), with particular focus on `grid/cmd/grid`, SHALL be profiled for per-package and per-test wall-clock durations; safe, coverage- and assertion-preserving optimizations SHALL be applied where clear bottlenecks exist, while keeping every package under `-race` and within Constitution § Fast Feedback's 6-minute unit limit.

- **GIVEN** `just test-backend-race` running across `app/backend/...`
- **WHEN** per-package and per-test durations are measured before and after optimization
- **THEN** before/after timings (including `grid/cmd/grid`) are documented, all race-detector checks and assertions remain intact, and `just test-backend-race` passes cleanly.

### CI Shard Optimization & SHL-163 Coordination

#### R6: Measure E2E Shards, Evaluate 5–7 Balanced Candidates, and Respect SHL-163 Coordination
Per-shard runtimes, per-spec durations, setup overhead, and workload skew SHALL be measured across representative CI runs and compared against 5, 6, and 7 balanced shard candidates targeting ≤3 minutes elapsed and ≤20 aggregate runner minutes while preserving full test/platform coverage and the 6-minute unit deadline. Legacy route/test deletion SHALL be left to SHL-163. Before applying a shard-count reduction to `.github/workflows/ci.yml`, `main` SHALL be checked for SHL-163's merge: if SHL-163 has merged, re-measure on its revision and apply the optimal shard count; if SHL-163 is still pending, retain the existing 10-shard count, record before/after timings and the recommended shard count, and explicitly mark the post-SHL-163 comparison outstanding.

- **GIVEN** the current 10-shard web E2E layout (median 4m12s, ~30 runner-min, shard 6 median 193s vs shard 7 60s)
- **WHEN** shard profiling and 5–7 shard candidate evaluation complete
- **THEN** complete before/after timings, setup overhead, skew analysis, and the recommended shard count are recorded in `audit.md`, and `.github/workflows/ci.yml` either adopts the verified post-SHL-163 count or retains 10 shards with the comparison clearly marked outstanding.

### Non-Goals

- Modifying `shllai/gmux` or opening PRs in `shllai/gmux` — gmux review is strictly read-only with independent recommendations.
- Deleting legacy routes or legacy tests — owned by `SHL-163`.
- Extending Constitution § Fast Feedback's 6-minute test deadline or dropping assertions/coverage/platforms to hit timing targets.

## Tasks

### Phase 1: Investigation & Profiling

- [x] T001 Audit all surviving Grid workflows (`.github/workflows/ci.yml`, `.github/workflows/pages.yml`, `.github/workflows/release.yml`), `.github/SELF_HOSTED_MACOS.md`, and every pinned action's `action.yml` JS runtime (`runs.using`), latest upstream release/SHA, and Node 26 + hosted/self-hosted runner compatibility <!-- R1 -->
- [x] T002 [P] Perform read-only audit of `shllai/gmux` `.github/workflows/ci.yml` and `.github/workflows/release.yml` (verifying Cargo/Zig build with no `setup-node`, checking every action's JS runtime, tag pinning, runners, permissions, and caching) and write independent recommendations into `fab/changes/261230-qj9h-modernize-ci-workflows-optimize-shards/audit.md` <!-- R2 -->
- [x] T003 [P] Fetch and diagnose `main` run `52691274466` / job `163068369009` logs to identify root causes of both the `Operator → DAG` `dag-viewport` failure (`app/frontend/tests/e2e/plan-dag.spec.ts`) and the 268-second post-Playwright rig hang (`scripts/test-e2e.sh`, `scripts/run-check.mjs`, `app/frontend/tests/e2e/global-teardown.ts`) <!-- R3 -->
- [x] T004 [P] Profile `just test-backend-race` per-package and per-test durations (especially `app/backend/cmd/grid`) and collect representative CI E2E per-shard/per-spec timings and setup overhead <!-- R5 -->

### Phase 2: Core Implementation

- [x] T005 Update `.github/workflows/ci.yml`, `.github/workflows/pages.yml`, `.github/workflows/release.yml`, and `.github/SELF_HOSTED_MACOS.md` to target Node 26, upgrade SHA-pinned actions/runtimes, clean stale `ubuntu-24.04`/Playwright and `code-bridge` pnpm settings, tighten least-privilege permissions and timeouts, and document/flag any self-hosted macOS runner gaps <!-- R1 -->
- [x] T006 Fix the root cause of the `Operator → DAG` `dag-viewport` failure in `app/frontend/tests/e2e/plan-dag.spec.ts` (and application code only if a real product defect is identified), keeping all assertions intact and updating JSDoc intent comments if test steps change <!-- R3 -->
- [x] T007 Fix the post-Playwright E2E rig teardown hang across `scripts/test-e2e.sh`, `scripts/run-check.mjs`, and/or `app/frontend/tests/e2e/global-teardown.ts` so failing runs reap all spawned processes promptly without masking failures, and add regression tests in `scripts/run-check.test.mjs` <!-- R4 --> <!-- rework: scan grid/mux/*/gmuxd.pid (plus hexokit/mux fallback) in global-teardown.ts and test-e2e.sh; guard reapLingeringGroup() re-entrancy in run-check.mjs; anchor SUMMARY_END_RE duration parenthetical and clear timers in playwright-exec.mjs -->
- [x] T008 Apply safe, coverage-preserving optimizations to slow backend `-race` tests (focusing on `app/backend/cmd/grid/*_test.go` and any other measured bottlenecks) and re-measure per-package timings via `just test-backend-race` <!-- R5 --> <!-- rework: revert t.Parallel() on sharedTestBinary(t) tests in mcp_e2e_test.go, mcp_restore_e2e_test.go, skill_restore_e2e_test.go that regressed CI grid/cmd/grid to 180s and caused 4-vCPU contention; update audit.md § 4 with CI observations -->

### Phase 3: Shard Evaluation, Documentation & Qualification

- [x] T009 Evaluate 5, 6, and 7 balanced E2E shard candidates against measured per-spec timings and setup overhead, check `main` for SHL-163 status, apply the verified shard layout if SHL-163 has merged or retain 10 shards with an explicit outstanding-comparison note, and record all audit tables, timings, and tradeoffs in `fab/changes/261230-qj9h-modernize-ci-workflows-optimize-shards/audit.md` <!-- R6 -->
- [x] T010 Run local qualification checks (`just lint`, `just test-feedback`, `just test-backend-race`, `just test-release`, `just test-demo`, `just test-pinned-tmux`, `just test-pinned-gmux`, `just check`, `just test-frontend`, targeted `just test-e2e` on `plan-dag` + touched specs, plus `app/code-bridge` and `app/desktop` unit tests) and verify every unit completes cleanly within the 6-minute deadline <!-- R1 --> <!-- rework: re-verify touched tests (just test-feedback, just test-backend-race ./cmd/grid ./internal/operator, just test-e2e plan-dag, just lint) -->

## Execution Order

- T001 blocks T005.
- T003 blocks T006 and T007.
- T004 blocks T008 and T009.
- T002, T005, T006, T007, T008, T009 block T010.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `.github/workflows/ci.yml`, `pages.yml`, and `release.yml` target Node 26 for project commands, keep all actions pinned to verified 40-char commit SHAs with `# vX.Y.Z` comments, document project-Node vs JS-action-runtime distinctions, apply least-privilege permissions and cleaned runner/pnpm config, and preserve `ci-gate`, `-race`, `backend-stock-tmux`, release artifacts, signing verification, and platform coverage
- [x] A-002 R1: `.github/SELF_HOSTED_MACOS.md` and `audit.md` accurately reflect hosted and self-hosted (`[self-hosted, parallels-macos]`) Node 26 / action-runtime support and explicitly flag any self-hosted runner gaps
- [x] A-003 R2: `audit.md` contains a complete read-only workflow audit and independent recommendations for `shllai/gmux` (`ci.yml` and `release.yml`, confirming Cargo/Zig with no `setup-node` and auditing JS action runtimes independently), with zero changes made to `shllai/gmux`
- [x] A-004 R3: Root cause of the `Operator → DAG` `dag-viewport` failure in run `52691274466` / job `163068369009` is documented and fixed in `app/frontend/tests/e2e/plan-dag.spec.ts` (and app code if applicable) with all assertions preserved
- [x] A-005 R4: Root cause of the 268-second post-Playwright rig hang in job `163068369009` is documented and fixed in the E2E harness so failing runs terminate and reap all rig processes promptly while preserving Playwright's failure exit code and reports
- [x] A-006 R5: Backend `-race` profiling results (including `grid/cmd/grid`) and before/after timings are recorded in `audit.md`, and any applied optimizations preserve full `-race` coverage and assertions
- [x] A-007 R6: Per-shard/per-spec timings, setup overhead, 5–7 balanced shard evaluations, and recommended shard count are recorded in `audit.md`; `.github/workflows/ci.yml` either applies the verified post-SHL-163 count or retains 10 shards with the SHL-163 comparison explicitly marked outstanding

### Behavioral Correctness

- [x] A-008 R3: `just test-e2e plan-dag` passes reliably on an isolated rig with the `Operator → DAG` test exercising `[data-testid="dag-viewport"]`
- [x] A-009 R4: Regression test in `scripts/run-check.test.mjs` (or harness test) proves that a failing/exiting test subprocess with lingering child processes tears down promptly and returns the non-zero failure exit code without hitting the 6-minute deadline
- [x] A-010 R5: `just test-backend-race` passes with zero race findings and completes well within the 6-minute unit limit

### Scenario Coverage

- [x] A-011 R1: `just lint`, `just test-feedback`, `just test-release`, `just test-demo`, `just test-pinned-tmux`, `just test-pinned-gmux`, `just check`, `just test-frontend`, `app/code-bridge` tests, and `app/desktop` unit tests all pass
- [x] A-012 R6: Legacy routes and legacy tests owned by SHL-163 remain untouched

### Edge Cases & Error Handling

- [x] A-013 R4: E2E failure cleanup still allows Playwright to flush reports/artifacts before reaping rig processes, and never converts a failing test exit code into exit 0
- [x] A-014 R1: Workflow YAML syntax is valid across all three workflow files and `ci-gate` still verifies every required job with `if: always()`

### Code Quality

- [x] A-015 Pattern consistency: Workflow edits, shell scripts, JS harness code, Go tests, and Playwright specs follow existing repo conventions, including `Proves:`/`Steps:` JSDoc intent comments on any modified Playwright `test()`
- [x] A-016 No unnecessary duplication: Existing harness utilities (`scripts/e2e-env.sh`, `scripts/run-check.mjs`, `app/frontend/tests/e2e/_ready.ts`, `app/backend/internal/testutil`) are reused rather than duplicated
- [x] A-017 Safe process execution: All subprocess calls in Go use `exec.CommandContext` with timeouts and explicit argument slices; JS/TS `execFile` calls include timeouts and never construct shell strings (`exec()`/`execSync()`).
- [x] A-018 Fast feedback compliance: Every test unit preserves the 6-minute wall-clock deadline and runs exclusively on isolated throwaway rigs via `just` recipes

### Security

- [x] A-019 R1: Every GitHub Action in `.github/workflows/*.yml` is pinned to a full 40-char commit SHA and workflow/job `permissions` follow least privilege (no unnecessary `contents: write` on read-only build jobs)

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Store the structured workflow audit, Node 26 / action-runtime matrix, read-only `shllai/gmux` recommendations, run `52691274466` diagnosis, backend `-race` profile, and 5–7 shard timing tables in `fab/changes/261230-qj9h-modernize-ci-workflows-optimize-shards/audit.md` | Gives dispatched review, hydrate, and ship (`/git-pr`) workers complete structured data for review verification, memory hydration, PR body assembly, and `xk plan result` handoff | S:90 R:95 A:95 D:90 |
| 2 | Certain | Keep all GitHub Actions pinned to 40-char commit SHAs with `# vX.Y.Z` version comments and scope `release.yml` `contents: write` to only jobs that mutate tags/releases | Matches existing Grid security convention and least-privilege workflow hardening requested by SHL-154 | S:85 R:95 A:95 D:95 |
| 3 | Confident | Verify `ubuntu-latest` (26.04) compatibility for `e2e` and `desktop` via live CI once the draft PR opens; keep `ubuntu-24.04` only if a concrete Playwright/Electron runner issue appears | `@playwright/test` is `^1.66.0` (above the `1.61` ubuntu-26.04 floor), so `ubuntu-latest` should work, and the apply-exit draft PR will provide live GitHub-hosted runner verification before review/ship | S:70 R:90 A:80 D:75 |

3 assumptions (2 certain, 1 confident, 0 tentative).
