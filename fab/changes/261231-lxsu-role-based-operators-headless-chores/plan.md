# Plan: Role-based Plan & Host Operators (tab_id) + ephemeral one-shot headless chores

**Change**: 261231-lxsu-role-based-operators-headless-chores
**Intake**: `intake.md`

## Requirements

### Contract & Persistence: Schema v3 Host & Plan Operator Roles

#### R1: Terminal-kind & Same-host Ownership Enforcement for Operator Bindings
Both Plan Operator (`plan_bindings.operator_tab_id`) and Host Operator (`workspace.host_operator_tab_id`) bindings SHALL accept only active `terminal` Tabs (`kind == "terminal"`) owned by the target host Workspace, or `""` to clear the role. Non-terminal Tabs (`webview`, `plan`, `settings`) MUST be rejected with `400 invalid_request`; foreign Tabs or mismatched `target_host_id` MUST be rejected with `422 foreign_tab`; unknown or retired Tabs MUST be rejected with `404 not_found` (with `retired: true` for retired IDs). Same-host Tab moves MUST preserve both Plan Operator and Host Operator bindings.

- **GIVEN** a host Workspace with a `terminal` Tab `tab_a` and a `plan` Tab `tab_p`
- **WHEN** a caller assigns `tab_p` as Plan Operator or Host Operator
- **THEN** the server rejects the request with `400 invalid_request` without modifying `state.db`
- **AND** assigning `tab_a` succeeds and survives moving `tab_a` to another Page on the same host

#### R2: Optional Host Operator Role (`host → operator_tab_id`) & Durable Schema v3 Storage
The host Workspace SHALL support an optional `0` or `1` Host Operator role stored durably in `state.db` (`workspace.host_operator_tab_id TEXT NOT NULL DEFAULT ''`, with idempotent additive column migration on open for existing schema v3 databases while preserving `schema_version = 3`), exposed as `host_operator_tab_id` on `gridv2.WorkspaceDoc` (Go) and `WorkspaceDocV2` (Frontend and Desktop TS contracts), and mutated via `POST /api/grid/workspace/operator` (`gridv2.PathWorkspaceOperator`) under `X-Grid-Api-Version: 2`, CAS `expected_rev`, and idempotent `op_id`.

- **GIVEN** an existing schema v3 `state.db` without `host_operator_tab_id` or a fresh schema v3 `state.db`
- **WHEN** `gridd` opens the store and a client calls `POST /api/grid/workspace/operator` with a valid terminal `tab_<12>` and current `expected_rev`
- **THEN** `workspace.host_operator_tab_id` is persisted atomically, `rev` increments, `GET /api/grid/workspace` returns `host_operator_tab_id`, and clearing with `operator_tab_id: ""` unsets it while leaving all Tabs and plan bindings alive

#### R3: Atomic Takeover / Handoff & Optimistic Concurrency
Assigning a new terminal Tab to a Plan Operator (`POST /api/grid/plan-bindings/operator`) or Host Operator (`POST /api/grid/workspace/operator`) role that is currently held by a different Tab MUST execute atomically inside one SQLite `IMMEDIATE` transaction guarded by Workspace CAS `expected_rev` (and optional `expected_operator_tab_id *string`, returning `409 rev_conflict` with `current_rev` on mismatch). Takeover MUST demote the prior Tab without killing, closing, or injecting prompts into it, MUST compute and return a compact `OperatorHandoffSummary` (`role`, `plan_key`, `from_tab_id`, `from_tab_title`, `to_tab_id`, `to_tab_title`, `active_attempts`, `needs_you_count`, `note`, `text`, `delivered`) plus `previous_operator_tab_id`, and when `deliver_handoff` is true SHALL deliver the compact summary text best-effort to the newly promoted Operator Tab only when idle/ready (never blocking the committed SQLite takeover when busy).

- **GIVEN** plan `shllai:demo` has active Operator `tab_old` and another live terminal `tab_new` exists on the same host
- **WHEN** a client requests takeover to `tab_new` with current `expected_rev` (and optionally `expected_operator_tab_id: tab_old`)
- **THEN** `plan_bindings.operator_tab_id` atomically becomes `tab_new`, `tab_old` remains alive and unkilled, the response includes `previous_operator_tab_id: tab_old` and a populated `handoff_summary`, and any concurrent takeover racing on the stale `expected_rev` or stale `expected_operator_tab_id` fails with `409 rev_conflict`

### Lifecycle & Reconciliation: Tab Close & Singleton Retirement

#### R4: Tab-Close Atomic Cleanup & Separate Worker / Operator Reconciliation
Closing any Tab (`POST /api/grid/tabs/{tabId}/close`) or Page (`POST /api/grid/pages/{pageId}/close`) MUST atomically clear `workspace.host_operator_tab_id` (reporting `cleared_host_operator: true` on `TabBindingCleanupResult`), clear affected `plan_bindings.operator_tab_id` rows (`cleared_operator_plan_keys`), and delete affected `plan_issue_links` rows (`deleted_issue_links`) inside the SQLite close transaction while keeping `plan_bindings` rows and sibling Tabs intact. On non-replay close commits, `gridd` SHALL separately reconcile `operator/state.yaml` via `operator.ReconcileTabClose`:
1. **Worker Tab close:** For every non-done `Attempt` bound to the closed `tab_id` (matching `TabID` or `Pane`), clear its live terminal binding (`TabID`, `Pane`, `PanePID`, `Spawning`), record an interruption note, mark an interruption escalation/alert so `Needs You` surfaces it, and **NEVER** set `DoneAt`, **NEVER** mark work succeeded, and **NEVER** write Linear `Done`.
2. **Operator Tab close:** Separately record/reconcile cleared Plan Operator and/or Host Operator bindings and release any in-flight operator-mode claim held by that closed Tab without marking the claimed work succeeded.
3. **Plan view Tab close:** Closing a `plan` Tab MUST leave the plan binding, Plan Operator, and worker attempts completely untouched.

- **GIVEN** an in-flight worker Attempt bound to `tab_worker` and a Plan Operator bound to `tab_op` (and optionally Host Operator on `tab_host`)
- **WHEN** `tab_worker` is closed and `tab_op` is closed
- **THEN** `tab_worker`'s Attempt has its live binding cleared, an interruption note recorded, and `DoneAt == nil` (never succeeded); `tab_op`'s `operator_tab_id` is cleared while the plan binding and sibling workers remain intact; and any operator claim held by `tab_op` is released without marking the task succeeded

#### R5: Retirement of Hidden `rk-daemon/_rk-operator` Tmux Singleton
`gridd`, `grid operator`, `POST /api/operator/start`, `operatorloop.HostLoop`, `autoNameTracker`, and MCP tool metadata MUST retire the hidden `rk-daemon/_rk-operator` tmux singleton. `grid operator` and `POST /api/operator/start` SHALL resolve or create a visible Grid Pages terminal Tab bound as `host_operator_tab_id` (with `grid operator assign --tab <tab_id> | --clear` and `grid operator status` CLI subcommands), and `grid plan bindings operator` SHALL support `--handoff-note`, `--expect-operator`, and `--deliver-handoff`.

- **GIVEN** a Grid Pages host running `gridd`
- **WHEN** a user runs `grid operator` / `grid operator assign --tab <tab_id>` or calls `POST /api/operator/start`
- **THEN** no `_rk-operator` tmux session/window is created on `rk-daemon`, and the host's visible terminal Tab is bound/returned as `host_operator_tab_id`

### Automation: Ephemeral One-Shot Headless Chores Inside `gridd`

#### R6: Ephemeral One-Shot Headless Chores (`fix-tab-name` & Headless Triage)
Automated background chores (`fix-tab-name` on terminal busy→idle transitions or explicit `fix-tab-name` requests, and `HostLoop` headless triage) MUST execute as ephemeral one-shot headless subprocess runs directly inside `gridd` via `exec.CommandContext` with explicit argument slices (zero shell strings, Constitution §I), resolving the headless launcher via `gig` (`riff.ResolveHeadlessPreset`, `riff.RoleFast`, Constitution §III), bounded by a concurrency semaphore and per-chore hard context timeout, with durable run records under `$XDG_STATE_HOME/grid/operator/runs/` and restart-safe orphaned-record cleanup. Automated background chores MUST NEVER launch hidden `_rk-operator` tmux windows and MUST NEVER inject automated prompts into any interactive Plan Operator or Host Operator terminal Tab.

- **GIVEN** a Grid Pages host with an assigned Plan Operator Tab, an assigned Host Operator Tab, and a terminal Tab that transitions busy→idle (or a `HostLoop` judgment pass with triage items)
- **WHEN** `fix-tab-name` or headless triage triggers
- **THEN** `gridd` executes an ephemeral one-shot headless subprocess with bounded concurrency and timeout, applies the validated title via `UpdateTab` (for `fix-tab-name`) or records the triage outcome (for triage), creates zero `_rk-operator` tmux windows, and injects zero bytes into the Plan Operator or Host Operator interactive Tabs

### Frontend UI: Role-Aware Badges, Entry Points & Handoff Dialog

#### R7: Role-Aware Operator Badges & Three Assignment Entry Points
The Grid Pages UI (`GridV2WorkspaceProvider`, `GridV2SidebarRows`, `GridV2PaneTabBar`, `GridV2TabToolbar`, `GridV2CloseConfirmDialog`, `GridV2ShellEntry`) SHALL:
1. Distinguish **Plan Operator** (`Plan OP`), **Host Operator** (`Host OP`), and combined (`Host + Plan OP`) roles with accessible labels/tooltips across the Sidebar, Pane Tab Bar pills, shared Tab Toolbar, Plan Tab Toolbar, and active-work Close Confirmation dialog.
2. Allow assigning, taking over, or clearing Plan Operator (`0..1` per plan) and Host Operator (`0..1` per host) for any existing terminal Tab from all three entry points: (a) **Tab Toolbar** (Operator badge/menu & overflow menu), (b) **Plan Tab Toolbar** (active Operator pill/picker/takeover/clear control), and (c) **Command Palette (`Cmd+K`)** keyboard actions.

- **GIVEN** a Workspace with bound plans and multiple terminal Tabs
- **WHEN** the user assigns or clears Plan Operator or Host Operator from the Tab Toolbar, Plan Tab Toolbar, or `Cmd+K`
- **THEN** role badges update immediately across Sidebar, Pane Tab Bar, Tab Toolbar, and Plan Tab Toolbar, and non-terminal Tabs cannot be chosen as Operator

#### R8: Operator Takeover Handoff UI & Conflict Surfacing
When the user initiates assigning a terminal Tab to a Plan Operator or Host Operator role already held by a different Tab, the UI SHALL open `<GridV2OperatorHandoffDialog>` showing the role, current Operator Tab (explicitly stating it will be demoted without being killed), target Operator Tab, optional handoff note input, and **Cancel** / **Confirm Takeover** actions. On confirmation, the UI submits the atomic takeover with CAS `expected_rev` and `expected_operator_tab_id`, surfaces the compact handoff result (toast / delivery status), and on `409 rev_conflict` surfaces a clear conflict notice and refreshes live host state without silently overwriting.

- **GIVEN** Plan A already has Operator Tab `tab_1` and the user chooses `tab_2` to take over Plan A
- **WHEN** the user confirms in the Operator Handoff Dialog
- **THEN** `tab_1` remains open without being killed, the `Plan OP` badge moves from `tab_1` to `tab_2`, and the handoff confirmation surfaces the summary delivery outcome

### Documentation & Grid Skills

#### R9: Specs & Grid Skills Documentation ("In this PR")
Update `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/api-v2.md`, `docs/specs/surface-layout.md`, `configs/fixtures/grid-v2/`, `app/backend/internal/mcp/policy.go`, and Grid skills (`app/backend/cmd/grid/skill/{operator,plan,skill,mux}.md`) to document Plan & Host Operator roles (`tab_<12>`), atomic takeover/handoff, optimistic concurrency, Tab-close reconciliation, retirement of `rk-daemon/_rk-operator`, and ephemeral one-shot headless chores inside `gridd`.

- **GIVEN** a reader or agent running `grid skill operator`, `grid skill plan`, or reading `docs/specs/`
- **WHEN** they inspect Operator roles, handoff, Tab close, and background chores
- **THEN** all specs, contract fixtures, MCP policy descriptions, and Grid skill pages consistently document role-based `tab_<12>` Plan & Host Operators and ephemeral one-shot headless chores with zero references instructing creation of `rk-daemon/_rk-operator`

### Design Decisions

#### Additive `workspace.host_operator_tab_id` Column in Schema v3
**Decision**: Store `host_operator_tab_id` as an additive column on the singleton `workspace` table in schema v3 with an idempotent `PRAGMA table_info(workspace)` backfill on open (`ALTER TABLE workspace ADD COLUMN host_operator_tab_id TEXT NOT NULL DEFAULT ''`), keeping `schema_version = 3`.
**Why**: Preserves full forward/backward compatibility with existing schema v3 stores (no `426 incompatible_schema_version` breakage) while keeping `WorkspaceDoc` reads, CAS `rev`, and `CloseTab`/`ClosePage` atomic clearing inside a single SQLite transaction.
**Rejected**: Bumping to schema v4 (unnecessary clean-break churn mid-Grid-Pages rollout) or storing Host Operator in a separate YAML file (breaks single-transaction atomicity with Tab close and CAS `rev`).
*Introduced by*: 261231-lxsu-role-based-operators-headless-chores

#### Dedicated In-Process Headless Chore Runner Inside `gridd`
**Decision**: Implement an ephemeral one-shot headless chore runner in `app/backend/internal/operatorloop/headless_chore.go` using `exec.CommandContext` with explicit argv (`gig run --stream` via `riff.ResolveHeadlessPreset` + `riff.RoleFast`), bounded concurrency semaphore, per-chore timeout, and durable JSON run records — completely replacing tmux `_rk-operator` run windows and interactive Operator prompt injection.
**Why**: Satisfies Constitution §I (`exec.CommandContext`, no shell strings), Constitution §II (disposable daemon; restart marks pre-restart in-flight records lost cleanly), Constitution §III (delegate launcher resolution to `gig`), and SHL-192's invariant that interactive Operator chats never receive automated background prompts.
**Rejected**: Reusing `tmux.LaunchHostOperatorRunWindow` inside `rk-daemon/_rk-operator` (violates singleton retirement) or queuing automated chores into `host_operator_tab_id` (violates interactive chat isolation).
*Introduced by*: 261231-lxsu-role-based-operators-headless-chores

## Tasks

### Phase 1: Contract, Schema & Fixtures

- [x] T001 Extend Go API v2 contract in `app/backend/internal/gridv2/types.go`, `app/backend/internal/gridv2/api.go`, and `app/backend/internal/gridv2/reserve.go` with `WorkspaceDoc.HostOperatorTabID`, `PathWorkspaceOperator`, `SetHostOperatorReq`, `SetHostOperatorResp`, `OperatorHandoffSummary`, `OperatorHandoffAttempt`, `SetPlanOperatorReq` takeover fields (`ExpectedOperatorTabID`, `HandoffNote`, `DeliverHandoff`), `PlanBindingMutationResp` (`PreviousOperatorTabID`, `HandoffSummary`), and `TabBindingCleanupResult.ClearedHostOperator`; update `configs/fixtures/grid-v2/{manifest,workspace,operations}.json` and `app/backend/internal/gridv2/fixtures_test.go` <!-- R1, R2, R3, R4 -->
- [x] T002 [P] Mirror API v2 TypeScript contract additions in `app/frontend/src/types/grid-v2.ts` and `app/desktop/src/grid-v2-contract.ts` <!-- R2, R3, R4 -->

### Phase 2: Backend Storage, Atomic Takeover, Close Reconciliation & Headless Chores

- [x] T003 Add `host_operator_tab_id` column and idempotent schema v3 backfill in `app/backend/internal/gridpages/schema.go`, `app/backend/internal/gridpages/sqlite.go`, and `app/backend/internal/gridpages/store_ops.go`; implement `Store.SetHostOperator` / `Service.SetHostOperator` with `kind == "terminal"` check, same-host ownership check, CAS `expected_rev` + optional `expected_operator_tab_id`, atomic clearing on `CloseTab`/`ClosePage` (`ClearedHostOperator`), and `TabKind` reporting in `app/backend/internal/gridpages/plan_coordinator.go` <!-- R1, R2, R3, R4 -->
- [x] T004 Upgrade `app/backend/internal/planbindings/service.go`, `tx.go`, `errors.go`, and `sqlite_host.go` to enforce `kind == "terminal"` on Plan Operator assignment (`400 invalid_request`), enforce optional `expected_operator_tab_id` CAS conflict (`409 rev_conflict`), and return `PreviousOperatorTabID` for atomic takeover without killing the prior Tab <!-- R1, R3 -->
- [x] T005 Implement compact `OperatorHandoffSummary` builder and best-effort idle-only handoff delivery in `app/backend/api/operator_handoff.go` (wired into `app/backend/api/grid_v2.go` `POST /api/grid/workspace/operator` and `app/backend/api/plan_bindings_v2.go` `POST /api/grid/plan-bindings/operator`) plus Go client methods in `app/backend/internal/gridclient/` <!-- R2, R3 --> <!-- rework: remove unused Client.ClearHostOperator wrapper -->
- [x] T006 Add `TabID` + `OperatorTabID` / `Interrupted` reconciliation fields to `app/backend/internal/operator/schema.go` and implement `operator.ReconcileTabClose` in `app/backend/internal/operator/reconcile_tab_close.go`; wire post-close reconciliation hooks on `app/backend/internal/gridpages/service.go`, `app/backend/internal/serverruntime/plan_env.go`, and `app/backend/api/grid_v2.go` so closing worker or Operator Tabs reconciles attempts/claims separately and never marks work succeeded <!-- R4 --> <!-- rework: pass per-tab cleanup metadata in ClosePage instead of page-wide aggregate; add Detail to SetHostOperator RevConflictError -->
- [x] T007 Implement ephemeral one-shot headless chore runner in `app/backend/internal/operatorloop/headless_chore.go` (`exec.CommandContext` + `gig run --stream`, bounded concurrency semaphore, per-chore timeouts, durable run records, restart orphan reconciliation) and wire it into `app/backend/internal/operatorloop/host_loop.go` (replacing `tmux.LaunchHostOperatorRunWindow` on `rk-daemon/_rk-operator`) and `app/backend/api/auto_name.go` + `app/backend/api/operator.go` + `app/backend/api/router.go` (replacing interactive Operator injection for `fix-tab-name` with ephemeral one-shot headless runs that update Tab titles via `UpdateTab`) <!-- R6 --> <!-- rework: call r.wg.Add(1) inside reserveRun under r.mu and r.wg.Done() inside releaseRun to eliminate Shutdown WaitGroup Add/Wait race -->
- [x] T008 Retire `rk-daemon/_rk-operator` creation in `app/backend/api/operator_start.go`, `app/backend/cmd/grid/operator.go`, `app/backend/cmd/grid/plan_bindings.go`, and `app/backend/internal/mcp/policy.go` (adding `grid operator assign --tab <tab_id> | --clear`, `grid operator status`, and `grid plan bindings operator --handoff-note / --expect-operator / --deliver-handoff`) <!-- R5 -->

### Phase 3: Backend Tests, Frontend UI & E2E

- [x] T009 Add comprehensive Go unit and `-race` tests covering Plan & Host Operator assignment, non-terminal/foreign/retired rejection, atomic takeover & concurrent CAS conflict races, handoff summary building & idle-only delivery, worker/Operator/Page/Plan-view Tab-close reconciliation (never marking succeeded), and ephemeral one-shot headless `fix-tab-name` & triage execution (proving zero `_rk-operator` tmux creation and zero interactive Operator prompt injection) across `app/backend/internal/planbindings/`, `app/backend/internal/gridpages/`, `app/backend/internal/operator/`, `app/backend/internal/operatorloop/`, and `app/backend/api/` <!-- R1, R2, R3, R4, R5, R6 --> <!-- rework: add concurrent RunFixTabName/LaunchTriage vs Shutdown() -race test -->
- [x] T010 Wire frontend API client (`app/frontend/src/api/grid-v2-client.ts`, `app/frontend/src/api/plan-bindings-v2.ts`), mock server (`app/frontend/src/test-utils/grid-v2-mock-server.ts`), and `app/frontend/src/contexts/grid-v2-workspace-context.tsx` (`setHostOperator`, `setPlanOperator`, `isHostOperator`, `operatorPlanKeys`, `409 rev_conflict` conflict notice + refresh) <!-- R2, R3, R7, R8 --> <!-- rework: remove unused clearGridV2HostOperator wrapper -->
- [x] T011 Implement `<GridV2OperatorHandoffDialog>` in `app/frontend/src/components/grid/v2/grid-v2-operator-handoff-dialog.tsx` and update `app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx`, `grid-v2-pane-tab-bar.tsx`, `grid-v2-sidebar-rows.tsx`, `grid-v2-close-confirm-dialog.tsx`, `grid-v2-stage.tsx`, and `grid-v2-entry.tsx` for distinct `Plan OP` / `Host OP` / `Host + Plan OP` badges, Tab Toolbar + Plan Tab Toolbar + `Cmd+K` assignment/takeover/clear entry points, and atomic handoff flow <!-- R7, R8 -->
- [x] T012 Add Vitest unit tests (`grid-v2-operator-handoff-dialog.test.tsx` and updates to `grid-v2-pane-header.test.tsx`, `grid-v2-workspace-context.test.tsx`, `grid-v2-sidebar.test.tsx`, `grid-v2-close-confirm-dialog.test.tsx`, `plan-bindings-v2.test.ts`), desktop+mobile Playwright E2E spec `app/frontend/tests/e2e/grid-v2-operators.spec.ts` (with required JSDoc intent comments), and PR-evidence demo spec `app/frontend/tests/demo/grid-v2-operators.demo.ts` <!-- R7, R8 --> <!-- rework: align mobile E2E JSDoc Steps comment with test body and clean unused boundPlansCount -->

### Phase 4: Specs & Grid Skills Documentation

- [x] T013 [P] Update `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/api-v2.md`, and `docs/specs/surface-layout.md` to document Plan & Host Operator roles (`tab_<12>`), atomic takeover/handoff, optimistic concurrency, Tab-close reconciliation, retirement of `rk-daemon/_rk-operator`, and ephemeral one-shot headless chores <!-- R9 -->
- [x] T014 [P] Update Grid skill pages (`app/backend/cmd/grid/skill/operator.md`, `plan.md`, `skill.md`, `mux.md`) and update `app/backend/cmd/grid/skill_test.go` & `app/backend/internal/mcp/policy_test.go` to match role-based `tab_<12>` Operators and ephemeral headless chores <!-- R9 -->

## Execution Order

- T001 and T002 unblock all backend (T003–T009) and frontend (T010–T012) tasks.
- T003 and T004 unblock T005, T006, and T008.
- T007 can proceed in parallel with T005–T006 once T003 is in place.
- T010 unblocks T011 and T012.
- T013 and T014 can run in parallel once the final contract shapes in T001–T008 are locked.

## Acceptance

### Functional Completeness

- [x] A-001 R1: Assigning a non-terminal Tab (`webview`, `plan`, `settings`) as Plan Operator or Host Operator returns `400 invalid_request`; foreign Tabs return `422 foreign_tab`; retired or unknown Tabs return `404 not_found`; valid terminal assignments survive same-host Tab moves.
- [x] A-002 R2: `workspace.host_operator_tab_id` persists in schema v3 `state.db` (including additive backfill on existing schema v3 stores), appears on `GET /api/grid/workspace`, and mutates via `POST /api/grid/workspace/operator` with CAS `expected_rev` and idempotent `op_id`.
- [x] A-003 R3: `POST /api/grid/plan-bindings/operator` and `POST /api/grid/workspace/operator` perform atomic takeover under SQLite `IMMEDIATE` CAS locking, demote the prior Tab without killing it, return `previous_operator_tab_id` and a compact `OperatorHandoffSummary`, and deliver the handoff summary best-effort only when the target Tab is idle/ready.
- [x] A-004 R4: Closing a Tab or Page atomically clears `workspace.host_operator_tab_id`, `plan_bindings.operator_tab_id`, and `plan_issue_links` in SQLite, and separately reconciles `operator/state.yaml` via `operator.ReconcileTabClose` so interrupted worker attempts and Operator claims are reconciled without ever setting `DoneAt` or marking work succeeded.
- [x] A-005 R5: `grid operator`, `grid operator assign`, `POST /api/operator/start`, `HostLoop`, `autoNameTracker`, and MCP tool metadata operate on role-based Grid terminal Tabs (`host_operator_tab_id`) and create zero `rk-daemon/_rk-operator` tmux sessions or windows.
- [x] A-006 R6: `fix-tab-name` and `HostLoop` headless triage run as ephemeral one-shot headless subprocesses directly inside `gridd` with bounded concurrency, hard timeouts, and restart-safe run records, never injecting automated prompts into interactive Plan or Host Operator Tabs.
- [x] A-007 R7: The UI renders distinct role-aware badges (`Plan OP`, `Host OP`, `Host + Plan OP`) across Sidebar, Pane Tab Bar, Tab Toolbar, Plan Tab Toolbar, and Close Confirmation dialog, and exposes assignment/takeover/clear from the Tab Toolbar, Plan Tab Toolbar, and `Cmd+K`.
- [x] A-008 R8: Taking over an active Operator role opens `<GridV2OperatorHandoffDialog>`, states the prior Tab is demoted without being killed, completes atomic takeover with CAS guards, updates badges across all surfaces, and surfaces `409 rev_conflict` cleanly without silent overwrite.
- [x] A-009 R9: `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/api-v2.md`, `docs/specs/surface-layout.md`, `configs/fixtures/grid-v2/`, `internal/mcp/policy.go`, and `cmd/grid/skill/{operator,plan,skill,mux}.md` accurately document role-based Operators, handoff, Tab-close reconciliation, and ephemeral one-shot headless chores.

### Behavioral Correctness

- [x] A-010 R3: Concurrent takeover requests racing on the same plan or host Operator role serialize cleanly under `go test -race` with exactly one winner and `409 rev_conflict` for stale `expected_rev` or `expected_operator_tab_id`.
- [x] A-011 R4: Closing a `plan` view Tab leaves the plan binding, Plan Operator, and in-flight worker attempts intact; closing an Operator Tab leaves sibling worker Tabs and the plan binding intact.
- [x] A-012 R6: Triggering `fix-tab-name` or `HostLoop` triage when Plan and Host Operator Tabs are assigned and idle delivers zero terminal input to either interactive Operator Tab.

### Removal Verification

- [x] A-013 R5: No production code path in `gridd`, `cmd/grid/operator.go`, `api/operator_start.go`, `api/auto_name.go`, or `operatorloop/host_loop.go` launches `rk-daemon/_rk-operator` tmux windows or injects `fix-tab-name` prompts into an interactive Operator window.

### Scenario Coverage

- [x] A-014 R1: Go backend and `-race` tests pass (`just test-backend-race`) covering role assignment, atomic takeover races, Tab-close reconciliation, and ephemeral one-shot headless execution.
- [x] A-015 R7: Frontend TypeScript check, Vitest unit suites (`just test-frontend`), and desktop + mobile Playwright E2E tests (`just test-e2e grid-v2-operators.spec.ts`) pass covering Operator badges, Tab Toolbar / Plan Tab Toolbar / `Cmd+K` assignment, and takeover handoff UI.

### Edge Cases & Error Handling

- [x] A-016 R3: When the newly promoted Operator Tab is busy or its terminal stream is unavailable during takeover, the SQLite role takeover still commits atomically and returns `handoff_summary.delivered == false` with the full summary text intact.
- [x] A-017 R6: When an ephemeral headless chore times out, exits non-zero, or is interrupted by a `gridd` restart, it records failure/loss cleanly without hanging `gridd`, leaking child processes, or corrupting Tab titles.
- [x] A-018 R4: If `TabBindingCleaner` fails inside `CloseTab` or `ClosePage`, the entire SQLite transaction rolls back atomically (preserving the Tab, `host_operator_tab_id`, `plan_bindings`, and `plan_issue_links`) and post-close reconciliation does not fire.

### Code Quality

- [x] A-019 Pattern consistency: New Go closed-set types use `Parse*` and `//exhaustive:enforce` without raw external conversions, and all HTTP mutations use `POST` (Constitution §IX).
- [x] A-020 No unnecessary duplication: Shared contract types, validators, CAS helpers, and `<Dialog>` / Toolbar primitives are reused rather than duplicated.
- [x] A-021 Playwright Test Intent Comments: Every new Playwright `test()` in `app/frontend/tests/e2e/grid-v2-operators.spec.ts` carries a JSDoc `Proves:` + `Steps:` block and file-header setup comment per Constitution § Test Intent Comments.
- [x] A-022 Lint & build health: `just lint` (Go + frontend) and `tsc --noEmit` pass with zero errors.

### Security

- [x] A-023 R6: All ephemeral headless chore subprocess executions use `exec.CommandContext` with explicit argument slices and bounded context timeouts — zero shell string interpolation (Constitution §I).

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/tmux/operator_host.go:75` (`LaunchHostOperatorWindow`) — previously used only by `cmd/grid/operator.go` to create hidden `rk-daemon/_rk-operator` tmux windows; now unused outside tests after retiring the tmux singleton.
- `app/backend/internal/tmux/operator_run.go:120` (`LaunchHostOperatorRunWindow`) and `app/backend/internal/operatorloop/runner.go:228` (`openHostRunWindow` / `launchHostWindowFn`) — superseded in `gridd` by `HeadlessChoreRunner.LaunchTriage`, leaving tmux run-window launch paths used only by legacy tests and standalone `RunOnce`.
- `app/backend/internal/operatorloop/host_loop.go:71` (`HostLoopDeps.LaunchWindow` fallback branches at lines 847–849 and 1266–1268) — retained only for existing `host_loop_test.go` fixtures that inject `LaunchWindow`; production `HostLoop` always routes through `LaunchHeadlessTriage`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Store `host_operator_tab_id` as an additive column on `workspace` in schema v3 with idempotent backfill on open, exposed via `POST /api/grid/workspace/operator` | Keeps `schema_version = 3` intact while ensuring single-transaction atomicity with `CloseTab`/`ClosePage` and `WorkspaceDoc` reads | S:85 R:80 A:85 D:85 |
| 2 | Certain | Reject non-terminal Tabs (`kind != "terminal"`) on both Plan Operator and Host Operator assignment with `400 invalid_request` | Explicitly required by SHL-192 ("Any existing terminal Tab can be assigned...") and prevents binding Operator roles to webview/plan/settings Tabs | S:80 R:85 A:85 D:80 |
| 3 | Confident | Make handoff delivery into the newly promoted Operator Tab best-effort and idle-only (never blocking the committed SQLite takeover, and returning `handoff_summary.text` + `delivered: bool`) | Guarantees atomic takeover succeeds even if the target terminal is busy while still delivering compact handoff context automatically when ready | S:75 R:80 A:80 D:75 |
| 4 | Certain | Execute `fix-tab-name` and `HostLoop` headless triage via an in-process ephemeral one-shot headless runner inside `gridd` (`exec.CommandContext` + `gig run --stream`, bounded concurrency, per-chore timeouts) | Directly satisfies SHL-192, Constitution §I, and Constitution §III with zero `_rk-operator` tmux windows and zero interactive Operator prompt injection | S:85 R:85 A:90 D:85 |
| 5 | Confident | Keep read-only tmux session classifiers (`mux sessions`) tolerant of pre-existing legacy `_rk-operator` sessions while retiring all creation and routing in `gridd`, `grid operator`, `HostLoop`, `autoNameTracker`, skills, and MCP policy | Cleanly retires the singleton without breaking read-only inspection on machines that still have an old tmux server running | S:75 R:80 A:85 D:75 |
| 6 | Certain | Run `operator.ReconcileTabClose` as a post-commit hook on `CloseTab`/`ClosePage` (after atomic SQLite cleanup) to reconcile interrupted worker attempts and released Operator claims in `operator/state.yaml` without ever setting `DoneAt` | Preserves separate durable store ownership (`state.db` vs `operator/state.yaml`) while guaranteeing interrupted tasks and Operator bindings reconcile independently and never mark work succeeded | S:85 R:80 A:85 D:80 |

6 assumptions (4 certain, 2 confident, 0 tentative).
