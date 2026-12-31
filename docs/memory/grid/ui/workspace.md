---
type: memory
description: "GridWorkspaceContext mutation queue, route and focus reconciliation, split geometry, close choices and mixed-surface lifecycle."
---
# Workspace state and the split layout

**Domain**: grid/ui

## Authoritative state and local focus

`app/frontend/src/contexts/grid-workspace-context.tsx` keeps the host listing and selected workspace document in React state and refs. A Tab contains a tree of split and stack nodes. Stacks select one surface. Surface IDs point into the workspace's surface collection, with resource identity separate from position. A focused stack override applies only to its Tab and a stack that still exists.

Route fragments can select a surface within a Tab. The context finds the owning stack, updates focus and persists the active surface if needed. A fragment is handled once for the target so background refreshes do not pull keyboard focus back from the user.

`enqueueTask` serializes mutations, including after a previous rejection. `enqueueWorkspaceMutation` reads the latest document when the operation reaches the front of the queue. Requests carry `expected_rev`. Successful replies update both the ref and React state before optional reconciliation. On `rev_conflict` the context accepts the server's current document, refreshes host and workspace, and reports the external update. It never blindly repeats a destructive request. `store_corrupt` carries the store path into a separate recovery state.

## Rendering and manipulation

`components/grid/grid-stage.tsx` lays out the tree. `GridStack` owns surface tabs, `GridSplitSash` handles the split divider, and `lib/grid-layout.ts` centralizes geometry. The outer 18 px targets a root split. At corners the nearest edge wins. Tile edge bands are 25% of the relevant dimension, clamped to 28–110 px. Minimum tile dimensions are 150 × 100 px. The drag ghost and preview distinguish a valid operation from an invalid drop before committing it.

`GridCloseDialog` confirms explicit termination of a live terminal surface or a Tab containing live terminals (Cancel vs. Terminate). `CloseDetach`, `detached_resources`, `unattached_terminals`, and `/resources/{resId}/attach` are removed: switching tabs/workspaces, moving surfaces, disconnecting, quitting Grid.app, or restarting `gridd` preserves running terminals, while explicit close terminates only the closed session(s) and leaves sibling terminals and the host `gmuxd` alive. `GridStatusBar` renders single host engine health from `workspaceData.engine` without private engine or terminal IDs.

## Surface consumers

- `GridTerminalSurface` derives stream priority from visibility and read-only posture. See [terminal interaction](/grid/ui/terminal-input.md).
- `GridVSCodeSurface` uses a full-height shrinkable flex wrapper. The `CodeSurface` frame and pending and empty states fill that height. `codeServerWorkspaceSrc` encodes the workspace path and resolves the host's `/code/` endpoint.
- `GridWebviewSurface` distinguishes an empty stored URL from an unreachable destination before rendering error UI. The empty prompt uses auto margins inside a scrolling container so a short split keeps its top text accessible. Browser frames and desktop guests require different visibility and teardown handling.
- `GridGuiSurface` handles the remote desktop. Keyboard capture has priority over workspace commands. See [shortcuts](/grid/ui/shortcuts.md).

Coverage spans `grid-workspace.spec.ts`, `grid-surface-polish.spec.ts`, `grid-ui-craft.spec.ts` and the component tests beside `GridStack` and `GridSurfaceView`.

## Grid Pages API v2 isolated modules

The clean-break API v2 Page and Tab consumer stack lives beside the current wiring with an isolated activation entry point (`GRID_V2_ACTIVATION_POINT` in `app/frontend/src/components/grid/v2/grid-v2-entry.tsx`):

- **Non-plan HTTP client** (`app/frontend/src/api/grid-v2-client.ts`): sends `X-Grid-Api-Version: 2`, accepts per-call `HostConnection`, validates public IDs client-side (rejecting `pane_<ULID>`), parses all 16 `GridV2ErrorCode` envelopes into `GridV2ClientError`, and omits `/api/grid/plan-bindings*` methods.
- **Host-scoped state** (`app/frontend/src/contexts/grid-v2-workspace-context.tsx`): `GridV2WorkspaceProvider` keeps isolated per-host slices, per-host serialized CAS mutation queues, `selection` (`selected_page_id`, `focused_tab_id`, `visible_tab_ids`), solo/top-left/focused/anchor-pane creation, live splits, same-host moves with `cross_host_move_forbidden` guard, safe close with `pendingCloseConfirmation`, and server-formatted Tab addresses with bare-ID fallback.
- **Layout & existing view adapters** (`app/frontend/src/lib/grid-v2-layout.ts`, `app/frontend/src/lib/grid-v2-view-adapters.ts`, `app/frontend/src/components/grid/v2/grid-v2-stage.tsx`, `grid-v2-tab-view.tsx`): compute split geometry, Tab-ID-addressed drop targets, live split stream posture (`high` for all visible writable splits, `normal` read-only, `paused` hidden; keyboard/cursor on `focused_tab_id` only), and `WindowInfo`/kind view adapters with zero `pane_` DOM leakage.
- **Verification**: tested independently against `configs/fixtures/grid-v2/` via `GridV2MockServer` (`app/frontend/src/test-utils/grid-v2-mock-server.ts`), unit/component suites (`grid-v2-client.test.ts`, `grid-v2-layout.test.ts`, `grid-v2-view-adapters.test.ts`, `grid-v2-workspace-context.test.tsx`, `grid-v2-entry.test.tsx`, `shell-grid-v2.test.ts`), and Playwright E2E/demo on the dev-only `/__grid-v2` harness route (`grid-v2-pages.spec.ts`, `grid-v2-pages.demo.ts`).
