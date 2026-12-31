# Intake: Role-based Plan & Host Operators (tab_id) + ephemeral one-shot headless chores

**Change**: 261231-lxsu-role-based-operators-headless-chores
**Created**: 2026-12-31

## Origin

Initiated from Linear issue **SHL-192** under Plan **Grid Pages (`960a9fcf1722`)**, building directly on delivered API v2 / schema v3 foundations (`SHL-199`, `SHL-200`, `SHL-202`, `SHL-203`, `SHL-204`, `SHL-206`) and the Plan Machine Operator architecture (`SHL-150`, `docs/specs/plan-to-plan/spec-plan-machine.md`).

> Replace the hidden `rk-daemon/_rk-operator` tmux singleton with role-based Grid terminal Tabs and ephemeral headless chores per SHL-150:
>
> - **Plan Operator role (`plan → operator_tab_id`):** Any existing terminal Tab can be assigned as a plan's active Operator (0 or 1 per plan) from the Tab Toolbar, `Cmd+K`, or Plan Tab Toolbar. Atomic takeover/handoff demotes the prior Tab without killing it and passes a compact handoff summary. Optimistic concurrency guards conflicting plan edits.
> - **Optional Host Operator role (`host → operator_tab_id`):** Same role-binding mechanism (0 or 1 per host) for host-level operations and coordination across independently bound plans in the host’s single Workspace; retire the hidden `rk-daemon/_rk-operator` tmux window.
> - **Tab-close reconciliation:** Closing a worker or Operator Tab reconciles the interrupted task/binding separately and never marks work succeeded.
> - **Ephemeral one-shot headless chores:** Run automated background chores (`fix-tab-name`, headless triage) as ephemeral one-shot headless runs inside `gridd` — never injecting automated prompts into an interactive Operator Tab.
>
> **Completion test:** Backend + race tests for role assignment, atomic takeover, Tab-close reconciliation, and headless one-shot execution + Playwright tests for Operator badges and handoff UI.
>
> **In this PR** — Document Operator roles, handoff, close and headless work in the Operator spec and relevant Grid skills.

## Why

1. **Hidden tmux singleton breaks the Grid Pages model:** Previously, Host Operator chat (`grid operator`, `POST /api/operator/start`) and background triage runs (`operatorloop.HostLoop` via `tmux.LaunchHostOperatorRunWindow`) lived inside a hidden `_rk-operator` tmux session on `rk-daemon`. Under Grid Pages (one Workspace per host, multiple independent plans, public `tab_<12>` addresses backed by host `gmuxd`), operators should be ordinary, visible, addressable terminal Tabs rather than hidden tmux infrastructure.
2. **Interactive Operator chats were polluted by background chores:** `autoNameTracker` and `deliverOperatorRequest` injected `fix-tab-name` prompts into the interactive Operator window, mixing automated maintenance with human conversation and coupling background chores to whether an interactive chat existed or was idle.
3. **Incomplete role assignment, takeover, and close reconciliation:** While `plan_bindings.operator_tab_id` and basic `POST /api/grid/plan-bindings/operator` exist, there is no terminal-kind guard, no atomic takeover/handoff workflow (prior Tab demotion + compact handoff summary + optimistic conflict surfacing), no `host → operator_tab_id` binding, no UI controls in the Tab Toolbar / Plan Tab Toolbar / `Cmd+K` to assign/handoff/clear Operator roles, and Tab-close cleanup clears SQLite rows without separately reconciling interrupted worker attempts or operator claims in `operator/state.yaml`.
4. **Docs and skills drift:** `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/api-v2.md`, `app/backend/cmd/grid/skill/operator.md`, `plan.md`, `skill.md`, `mux.md`, and `internal/mcp/policy.go` still describe `rk-daemon/_rk-operator` and tmux-window triage runs.

## What Changes

### 1. Plan Operator Role (`plan → operator_tab_id`) & Atomic Takeover / Handoff

- **Terminal-kind & ownership validation (`internal/planbindings`, `internal/gridpages`):**
  - Extend `planbindings.TabOwnershipChecker` / `PlanBindingsCoordinator.CheckTabOwnershipTx` (or add kind verification inside the SQLite transaction) so assigning `operator_tab_id` rejects non-terminal Tabs (`kind != "terminal"`) with `400 invalid_request` (`ErrValidation`), while preserving `422 foreign_tab` for foreign Tabs and `404 not_found` (`retired: true|false`) for retired/unknown Tabs.
  - Keep cardinality at `0` or `1` active Operator Tab per bound plan (`plan_bindings.operator_tab_id`). Moving a Tab across Pages/Panes on the same host preserves `operator_tab_id`.
- **Optimistic concurrency & atomic takeover (`POST /api/grid/plan-bindings/operator`):**
  - Guard all plan-binding operator mutations with Workspace CAS `expected_rev` (returning `409 rev_conflict` with `current_rev` under SQLite `IMMEDIATE` transaction locking) plus idempotent `op_id`.
  - Support optional `expected_operator_tab_id *string` on `gridv2.SetPlanOperatorReq` (when provided and mismatched against the stored `operator_tab_id`, return `409 rev_conflict` so concurrent takeovers fail closed instead of silently overwriting) and optional `handoff_note string` / `deliver_handoff bool`.
  - Return takeover metadata on `gridv2.PlanBindingMutationResp`:
    - `previous_operator_tab_id` (`string,omitempty`) — the demoted Tab ID when a takeover or clear occurred.
    - `handoff_summary` (`*gridv2.OperatorHandoffSummary,omitempty`) — compact structured handoff snapshot built atomically from current host/plan state:
      - `role`: `"plan"` (or `"host"` for Host Operator)
      - `plan_key`: qualified `<org>:<project>` (when `role == "plan"`)
      - `from_tab_id`, `from_tab_title`
      - `to_tab_id`, `to_tab_title`
      - `active_attempts`: compact list of in-flight attempt keys/states (`issue_key`, `tab_id`, `stage`, `pr_number`)
      - `open_claims` / `needs_you`: compact counts/keys of waiting or escalated items
      - `note`: optional user-supplied handoff note (bounded)
      - `text`: compact single-block plain-text summary rendered server-side
      - `delivered`: `bool` (whether the compact handoff summary was delivered into the new Operator Tab)
  - **Demotion without killing:** Taking over demotes the prior Tab by updating `plan_bindings.operator_tab_id` atomically in SQLite; the prior Tab's `gmuxd` terminal process, layout placement, and history are never killed, closed, or injected with unsolicited prompts.
  - **Handoff delivery:** When takeover occurs and `deliver_handoff` is true (default for UI takeover), `gridd` delivers the compact handoff summary text to the newly promoted Operator Tab best-effort only if that terminal is idle/ready (never blocking the committed SQLite takeover; if busy/unavailable, `handoff_summary.delivered = false` and the summary text is still returned to the caller).

### 2. Optional Host Operator Role (`host → operator_tab_id`) & Retirement of `rk-daemon/_rk-operator`

- **Durable Host Operator binding (`internal/gridpages`, `internal/gridv2`, `configs/fixtures/grid-v2/`):**
  - Add `host_operator_tab_id TEXT NOT NULL DEFAULT ''` to the `workspace` table in `internal/gridpages/schema.go` (with an idempotent additive column check during `openWritable` / `openReadOnly` so existing schema v3 `state.db` files seamlessly default to `''` without bumping `schema_version = 3`).
  - Surface `host_operator_tab_id` (`omitempty`) on `gridv2.WorkspaceDoc` (Go) and `WorkspaceDocV2` (Frontend & Desktop TS contracts) and update `configs/fixtures/grid-v2/` fixtures & contract tests.
  - Add `POST /api/grid/workspace/operator` (`gridv2.PathWorkspaceOperator`) using the exact same role-binding semantics (0 or 1 terminal Tab per host, `expected_rev` CAS, optional `op_id`, optional `expected_operator_tab_id`, `operator_tab_id` = `tab_<12>` or `""` to clear, optional `handoff_note` / `deliver_handoff`, same `kind == "terminal"` & same-host ownership validation, atomic takeover demoting prior Tab without killing it, and compact host-level `OperatorHandoffSummary` summarizing bound plans, active attempts/watches, and waiting Tabs).
  - Add `grid operator assign --tab <tab_id> | --clear [--handoff-note ...] [--json]` and `grid operator status [--json]` (and update `grid plan bindings operator` to accept `--handoff-note`, `--expect-operator`, `--deliver-handoff` and display handoff summary).
- **Retire hidden `rk-daemon/_rk-operator` tmux singleton:**
  - Retire `tmux.LaunchHostOperatorWindow` / `tmux.LaunchHostOperatorRunWindow` usage from `gridd` runtime paths (`api/operator_start.go`, `cmd/grid/operator.go`, `internal/operatorloop/host_loop.go`, `internal/operatorloop/runner.go`, `api/router.go` auto-name wiring).
  - Update `grid operator` and `POST /api/operator/start` so they resolve or spawn a visible Grid Pages terminal Tab on the host Workspace and bind it as `host_operator_tab_id` via `gridpages.Service` (or return the already-bound `host_operator_tab_id` idempotently) rather than launching a hidden `rk-daemon/_rk-operator` tmux window.
  - Update `internal/mcp/policy.go` (and `policy_test.go`) so MCP tool descriptions reference the role-based Host Operator `tab_<12>` instead of `rk-daemon/_rk-operator`.
  - Keep read-only tmux inspection helpers (`mux sessions` role classifier) tolerant of legacy tmux sessions without creating new `_rk-operator` sessions.

### 3. Tab-Close Reconciliation (Worker & Operator Tabs)

- **Atomic SQLite binding cleanup (`internal/gridpages`, `internal/planbindings`, `internal/gridv2`):**
  - Extend `gridv2.TabBindingCleanupResult` with `ClearedHostOperator bool` (`json:"cleared_host_operator,omitempty"`).
  - Inside `Store.CloseTab` and `Store.ClosePage` SQLite `IMMEDIATE` transactions, clear `workspace.host_operator_tab_id = ''` when it matches a closing Tab, in addition to invoking `planbindings.CleanupTabBindingsTx` (which clears `plan_bindings.operator_tab_id` and deletes `plan_issue_links` rows for the closing Tab). Plan bindings themselves and sibling Tabs remain intact.
- **Separate task & operator claim reconciliation (`internal/operator`, `internal/gridpages`, `internal/serverruntime`):**
  - Introduce `operator.ReconcileTabClose(statePath, tabID string, opts ReconcileTabCloseOptions) (TabCloseReconcileResult, error)` invoked via a post-close reconciliation hook wired on `gridpages.Service` / `api.Server` (on both `CloseTab` and `ClosePage`, non-replay commits):
    - **Worker Tab reconciliation:** Find every non-done `Attempt` in `operator/state.yaml` associated with the closed `tab_id` (matching `TabID` / `Pane` field — add explicit `TabID string` on `operator.Attempt` populated on Grid worker spawn alongside `Pane` for backward compatibility). Clear live terminal/pane binding (`Pane = ""`, `TabID = ""`, `PanePID = 0`, `Spawning = ""`), record a structured interruption note (`"worker tab <tab_id> closed before completion"`), stamp an interrupted/escalation marker so `Needs You` surfaces it cleanly, and **NEVER** set `DoneAt`, **NEVER** mark work succeeded, and **NEVER** transition Linear to `Done`.
    - **Operator Tab reconciliation:** Separately reconcile when the closed Tab held a Plan Operator role (`ClearedOperatorPlanKeys`) or Host Operator role (`ClearedHostOperator`): record a clear operator-unbound event/note on any in-flight operator-mode attempt/claim held by that closed Tab (releasing the claim so a subsequent Operator can pick it up, never marking the claimed task succeeded), and broadcast workspace/plan state updates so clients immediately drop stale Operator badges and reflect the cleared binding.
  - Ensure `CloseTab` / `ClosePage` for a `plan` view Tab never triggers worker/operator reconciliation and preserves both the plan binding and Plan Operator.

### 4. Ephemeral One-Shot Headless Chores Inside `gridd`

- **Headless chore runner (`internal/headlesschore` or `internal/operatorloop`):**
  - Add a dedicated in-process ephemeral one-shot headless runner inside `gridd` that executes background chores directly via `exec.CommandContext` (explicit argument slice, zero shell strings — Constitution I) invoking `gig run --stream` (resolved via `riff.ResolveHeadlessPreset` with `riff.RoleFast` — Constitution III), with:
    - Bounded concurrency semaphore (configurable via `settings.EffectiveOperatorMaxConcurrentRuns()`),
    - Per-chore hard context timeout (e.g. `45s` for `fix-tab-name`, bounded ceiling for headless triage),
    - Clean cancellation on `gridd` shutdown,
    - Durable run record + log files under `$XDG_STATE_HOME/grid/operator/runs/` for observability and restart-safe orphaned-run cleanup (no tmux windows at all),
    - Injectable runner seam for deterministic Go unit and `-race` tests.
- **`fix-tab-name` headless chore (`api/auto_name.go`, `api/operator.go`, `api/router.go`):**
  - Refactor `autoNameTracker` and `fix-tab-name` requests for Grid Pages terminal Tabs to dispatch an ephemeral one-shot headless chore inside `gridd` instead of injecting a prompt into an interactive Operator Tab or tmux window.
  - Gather read-only subject context (Tab `cwd`, current title, recent scrollback/transcript tail, fab change/stage), run the one-shot headless prompt to produce a concise title, validate/sanitize the output, and update the Tab title via `gridpages.Service.UpdateTab` (bounded CAS retry).
  - Preserve per-Tab cooldown (`15m`), per-host min-gap (`60s`), and single-candidate-per-tick rate limits; drop excess candidates unstamped.
- **Headless triage chore (`internal/operatorloop/host_loop.go`):**
  - Replace `HostLoop`'s `tmux.LaunchHostOperatorRunWindow` on `rk-daemon/_rk-operator` with ephemeral one-shot headless runs managed directly by `gridd`'s headless runner.
  - Maintain bounded-parallel per-scope dispatch, durable `Record` persistence (`StartedAt`, `EndedAt`, `ExitCode`, `Outcome`, `Stream`), overflow `Queued: true` draining as slots open, and restart reconciliation that marks unfinished pre-restart records as lost without querying tmux.
- **Strict isolation invariant:** Automated background chores (`fix-tab-name`, periodic deterministic ticks, headless triage) MUST NEVER inject prompts into any interactive Plan Operator or Host Operator terminal Tab.

### 5. Frontend UI — Operator Badges, Assignment Entry Points & Handoff Dialog

- **Workspace Context & API client (`app/frontend/src/types/grid-v2.ts`, `api/grid-v2-client.ts`, `api/plan-bindings-v2.ts`, `contexts/grid-v2-workspace-context.tsx`):**
  - Add `host_operator_tab_id?: string` on `WorkspaceDocV2`, `OperatorHandoffSummaryV2`, `SetHostOperatorReqV2`, `SetHostOperatorRespV2`, updated `SetPlanOperatorReqV2` / `PlanBindingMutationRespV2`, and `cleared_host_operator?: boolean` on `TabBindingCleanupResultV2`.
  - Expose `setHostOperator(...)` and `setPlanOperator(...)` actions on `GridV2WorkspaceContext` with CAS `expected_rev`, optimistic conflict handling (`409 rev_conflict` → toast + workspace refresh), and derived per-Tab role metadata (`isHostOperator: boolean`, `operatorPlanKeys: string[]`, `isOperator: boolean`).
- **Operator Badges (role-aware):**
  - Update `GridV2TabToolbar`, `GridV2PaneTabBar`, `GridV2SidebarRows`, and `GridV2CloseConfirmDialog` so badges clearly distinguish:
    - **Plan Operator** (headset icon + `Plan OP` / tooltip with bound plan key(s)),
    - **Host Operator** (headset icon + `Host OP` / tooltip `"Host Operator"`),
    - Both roles when a Tab holds both (`Host + Plan OP`).
- **Three assignment entry points:**
  1. **Tab Toolbar (`grid-v2-tab-toolbar.tsx`):** For any terminal Tab, provide an Operator action/menu (clicking the Operator badge or overflow menu items: *Assign as Plan Operator…*, *Assign as Host Operator*, *Clear Operator Role*).
  2. **Plan Tab Toolbar (`grid-v2-tab-toolbar.tsx` / plan bar):** Show the plan's active Operator Tab pill (or `"No Operator"`) with a compact menu to assign any existing terminal Tab on the host, trigger atomic takeover to another terminal Tab, focus the current Operator Tab, or clear the Operator role.
  3. **Command Palette (`Cmd+K` in `grid-v2-entry.tsx`):** Register keyboard-accessible actions for the focused terminal Tab and bound plans (*Operator: Assign Focused Tab as Plan Operator*, *Operator: Assign Focused Tab as Host Operator*, *Operator: Clear Operator Role*, *Operator: Focus Host Operator*).
- **Operator Handoff Dialog (`grid-v2-operator-handoff-dialog.tsx`):**
  - When assigning a new terminal Tab to a role already held by a different Tab, open a concise modal showing:
    - Role (`Plan Operator (<plan_key>)` or `Host Operator`),
    - Current Operator Tab (explicitly noting it will be **demoted, not killed**),
    - Target Operator Tab,
    - Optional handoff note input + compact handoff summary preview,
    - **Cancel** and **Confirm Takeover** actions.
  - After takeover completes, display confirmation toast (including whether handoff summary was delivered or available to copy if the new Tab was busy) and immediately update badges across Sidebar, Pane Tab Bar, Tab Toolbar, and Plan Tab Toolbar.

### 6. Documentation & Grid Skills ("In this PR")

- **Specs:**
  - Update `docs/specs/plan-to-plan/spec-plan-machine.md` (§ Who operates the plan?) with complete decisions for Plan Operator (`plan → operator_tab_id`), Host Operator (`host → operator_tab_id`), atomic takeover/handoff, optimistic concurrency (`expected_rev` / `expected_operator_tab_id`), Tab-close reconciliation (worker vs Operator, never marking succeeded), retirement of `rk-daemon/_rk-operator`, and ephemeral one-shot headless chores (`fix-tab-name`, headless triage).
  - Update `docs/specs/grid-pages/api-v2.md` with `host_operator_tab_id`, `POST /api/grid/workspace/operator`, takeover/handoff fields on `POST /api/grid/plan-bindings/operator`, and `cleared_host_operator` on `TabBindingCleanupResult`.
  - Update `docs/specs/surface-layout.md` to reflect Plan/Host Operator badges, Tab Toolbar & Plan Tab Toolbar assignment controls, `Cmd+K` actions, and the handoff confirmation dialog.
- **Grid Skills (`app/backend/cmd/grid/skill/`):**
  - Update `operator.md` (rewrite from `rk-daemon/_rk-operator` tmux singleton to role-based `tab_<12>` Host & Plan Operators, handoff summary, Tab-close reconciliation, and ephemeral headless chores).
  - Update `plan.md`, `skill.md`, and `mux.md` (plus `app/backend/cmd/grid/skill_test.go`) so every skill reference aligns with role-based `tab_<12>` Operators and ephemeral headless chores.

### 7. Verification & Completion Tests

- **Go backend + `-race` tests (`just test-backend-race`):**
  - Plan Operator & Host Operator assignment, clearing, non-terminal rejection (`400`), foreign Tab rejection (`422`), retired/unknown Tab rejection (`404`).
  - Atomic takeover & handoff: demotes prior Tab without killing its terminal, computes & returns compact handoff summary, delivers best-effort when idle, skips delivery cleanly when busy, rejects conflicting concurrent takeovers with `409 rev_conflict` under `-race`.
  - Tab-close reconciliation: worker Tab close reconciles interrupted attempt without marking succeeded / `DoneAt` / Linear `Done`; Plan Operator Tab close & Host Operator Tab close clear bindings atomically and release claims separately; Page close reconciles all affected Tabs atomically; Plan view Tab close leaves bindings & Operators untouched.
  - Ephemeral one-shot headless chores: `fix-tab-name` and headless triage execute as bounded one-shot subprocess runs inside `gridd` with timeouts, concurrency caps, and restart-safe orphaned-record cleanup; prove zero `_rk-operator` tmux window creation and zero prompt injection into interactive Operator Tabs.
- **Frontend Vitest + Playwright E2E + `just demo`:**
  - Vitest tests for `GridV2WorkspaceContext`, `GridV2TabToolbar`, `GridV2OperatorHandoffDialog`, `GridV2CloseConfirmDialog`, and `GridV2SidebarRows`.
  - Playwright E2E tests (desktop + mobile) with required JSDoc intent comments proving: Operator badges (Plan OP & Host OP), assigning from Tab Toolbar / Plan Tab Toolbar / `Cmd+K`, atomic takeover handoff modal (demotes prior Tab without killing, moves badge, displays handoff), and closing an Operator Tab updates badges cleanly.
  - `just demo` Before/After recordings (desktop + mobile) attached to PR.

## Affected Memory

- `grid/automation/operator`: (modify) Document role-based Host & Plan Operators (`tab_<12>`), retirement of `rk-daemon/_rk-operator`, ephemeral one-shot headless chores inside `gridd`, and Tab-close reconciliation in `operator/state.yaml`.
- `grid/automation/plan-machine`: (modify) Document Plan Operator atomic takeover/handoff, optimistic concurrency guards, and worker/Operator Tab-close reconciliation invariants.
- `grid/grid-store`: (modify) Document additive `workspace.host_operator_tab_id` column in schema v3 and atomic host-operator clearing on Tab/Page close.
- `grid/api-and-sockets`: (modify) Document `POST /api/grid/workspace/operator`, enhanced `POST /api/grid/plan-bindings/operator` takeover/handoff payload, and updated `POST /api/operator/start`.
- `grid/cli`: (modify) Document updated `grid operator` / `grid plan bindings operator` verbs and updated Grid skill pages.
- `grid/ui/workspace`: (modify) Document Plan & Host Operator badges, Tab Toolbar & Plan Tab Toolbar assignment controls, `Cmd+K` Operator actions, and the Operator Handoff dialog.
- `grid/ui/sidebar`: (modify) Document distinct Plan Operator and Host Operator row badges and live updates on takeover/close.
- `grid/ui/shortcuts`: (modify) Document `Cmd+K` Operator role assignment, takeover, clear, and focus actions.

## Impact

- **Backend Go packages:**
  - `app/backend/internal/gridv2/` (`types.go`, `api.go`, `reserve.go`, `fixtures_test.go`)
  - `app/backend/internal/gridpages/` (`schema.go`, `sqlite.go`, `store_ops.go`, `service.go`, `plan_coordinator.go`, `operator_bridge.go`)
  - `app/backend/internal/planbindings/` (`service.go`, `tx.go`, `cleanup.go`, `errors.go`)
  - `app/backend/internal/operator/` (`schema.go`, new `reconcile_tab_close.go` + tests)
  - `app/backend/internal/operatorloop/` (`host_loop.go`, `runner.go`, `exec.go`, new ephemeral headless chore runner + tests)
  - `app/backend/internal/serverruntime/` (`host_loop.go`, `plan_env.go`, `plan_bindings.go`, `runtime.go`)
  - `app/backend/internal/mcp/` (`policy.go`, `policy_test.go`)
  - `app/backend/api/` (`grid_v2.go`, `plan_bindings_v2.go`, `auto_name.go`, `operator.go`, `operator_start.go`, `router.go`, tests)
  - `app/backend/cmd/grid/` (`operator.go`, `plan_bindings.go`, `skill/operator.md`, `skill/plan.md`, `skill/skill.md`, `skill/mux.md`, `skill_test.go`)
- **Shared contract fixtures:** `configs/fixtures/grid-v2/` (`manifest.json`, `workspace.json`, `operations.json`)
- **Frontend & Desktop TypeScript:**
  - `app/desktop/src/grid-v2-contract.ts`
  - `app/frontend/src/types/grid-v2.ts`
  - `app/frontend/src/api/grid-v2-client.ts`, `plan-bindings-v2.ts`
  - `app/frontend/src/contexts/grid-v2-workspace-context.tsx`
  - `app/frontend/src/lib/grid-v2-view-adapters.ts`
  - `app/frontend/src/components/grid/v2/` (`grid-v2-tab-toolbar.tsx`, `grid-v2-pane-tab-bar.tsx`, `grid-v2-sidebar-rows.tsx`, `grid-v2-close-confirm-dialog.tsx`, `grid-v2-entry.tsx`, new `grid-v2-operator-handoff-dialog.tsx`, tests)
  - `app/frontend/tests/e2e/` (Playwright E2E tests) & `app/frontend/tests/demo/` (`just demo` spec)
- **Specs:** `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/api-v2.md`, `docs/specs/surface-layout.md`

## Open Questions

None — all design boundaries are grounded in SHL-192, SHL-150, `spec-plan-machine.md`, `api-v2.md`, and `surface-layout.md`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Store `host_operator_tab_id` as an additive column on `workspace` in schema v3 with idempotent column backfill on open, exposed via `POST /api/grid/workspace/operator` | SHL-192 specifies the same `0..1` role-binding mechanism on the host's single Workspace; keeping schema v3 avoids breaking `426 incompatible_schema_version` checks on existing v3 stores while keeping all Workspace reads snapshot-consistent | S:85 R:80 A:85 D:85 |
| 2 | Certain | Enforce `kind == "terminal"` for both Plan Operator and Host Operator assignments (rejecting non-terminal Tabs with `400 invalid_request`), while allowing one terminal Tab to hold multiple plan bindings and/or Host Operator if explicitly assigned | SHL-192 states "Any existing terminal Tab can be assigned as a plan's active Operator (0 or 1 per plan)" and existing `planbindings` + `operatorPlanKeys[]` already model `0..N` plans per Tab | S:80 R:85 A:85 D:75 |
| 3 | Confident | On explicit atomic takeover, compute and return a compact structured `OperatorHandoffSummary` in the API response, demote the prior Tab without killing or injecting into it, and deliver the compact handoff summary best-effort to the new Operator Tab only if idle/ready | Satisfies SHL-192's atomic takeover/handoff requirement without blocking the SQLite commit or risking prompt injection into a busy or demoted interactive terminal | S:75 R:80 A:80 D:70 |
| 4 | Certain | Execute ephemeral one-shot headless chores (`fix-tab-name`, headless triage) inside `gridd` via `exec.CommandContext` invoking `gig run --stream` (`riff.ResolveHeadlessPreset`, `riff.RoleFast`) with bounded concurrency, hard timeouts, and injectable test seams | Directly required by SHL-192, Constitution I (`exec.CommandContext`, no shell strings), and Constitution III (delegate agent resolution to `gig`) | S:85 R:85 A:90 D:85 |
| 5 | Confident | Retire `rk-daemon/_rk-operator` creation and routing across `gridd`, `grid operator`, `HostLoop`, `autoNameTracker`, skills, and MCP policy while leaving read-only `mux sessions` legacy role classification tolerant of pre-existing tmux sessions | Retires the hidden tmux singleton completely for all new operations without crashing read-only `mux sessions` inspection on hosts with leftover legacy tmux sessions | S:75 R:80 A:85 D:75 |
| 6 | Certain | Reconcile Tab close separately from SQLite binding cleanup via a post-close hook updating `operator/state.yaml` (`ReconcileTabClose`), marking interrupted worker attempts and releasing Operator claims without ever setting `DoneAt` or writing Linear `Done` | Directly encodes SHL-192's Tab-close reconciliation requirement and `spec-plan-machine.md`'s completion-guard invariant while keeping `state.db` and `operator/state.yaml` write ownership cleanly decoupled | S:85 R:80 A:85 D:80 |
| 7 | Certain | Render role-aware badges (`Plan OP`, `Host OP`, or `Host + Plan OP`) in Tab Toolbar, Pane Tab Bar pills, Sidebar rows, and Plan Tab Toolbar, and open a dedicated Operator Handoff Dialog when taking over from an active Operator Tab | Aligns SHL-192's UI requirements with `docs/specs/surface-layout.md`, `docs/specs/status-pyramid.md`, and Constitution V (keyboard-first `Cmd+K` parity) | S:75 R:90 A:85 D:75 |

7 assumptions (5 certain, 2 confident, 0 tentative, 0 unresolved).
