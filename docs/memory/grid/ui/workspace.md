---
type: memory
description: "GridV2WorkspaceProvider multi-host slices and CAS mutation queue, split geometry, close confirmation and mixed-surface lifecycle."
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

## Grid Pages API v2 modules

The clean-break API v2 Page and Tab consumer stack centers on `GridV2ShellEntry` (`app/frontend/src/components/grid/v2/grid-v2-entry.tsx`):

- **Non-plan HTTP client** (`app/frontend/src/api/grid-v2-client.ts`): sends `X-Grid-Api-Version: 2`, accepts per-call `HostConnection`, validates public IDs client-side (rejecting `pane_<ULID>`), parses all 16 `GridV2ErrorCode` envelopes into `GridV2ClientError`, and omits `/api/grid/plan-bindings*` methods.
- **Multi-host state** (`app/frontend/src/contexts/grid-v2-workspace-context.tsx`): `GridV2WorkspaceProvider` accepts `hosts?: HostConnection[]` (synthesizing from `ShellHostsContext` inside the Electron desktop shell), prefetches `ReconciledWorkspaceV2` into isolated per-host slices, measures round-trip latency and classifies loopback vs. unavailable hosts (`isLoopbackHostConnection`, `formatHostStatusLabel`), and prevents background auto-fetches (`skipIfMutating: true`) from overwriting in-flight mutations or newer cached revisions. It provides per-host serialized CAS mutation queues, `selection` (`selected_page_id`, `focused_tab_id`, `visible_tab_ids`), one-action cross-host `selectHost` / `selectHostPage` / `selectHostTab` preserving the outgoing host's selection and layout, host-targeted `createSoloPageOnHost` / `createTopLeftTabOnHost` / `moveTabOnHost` (with client-side `"Tabs stay on <host>"` guard) / `renamePageOnHost` / `renameTabOnHost` / `closePageOnHost` / `closeTabOnHost`, live splits, safe close with `pendingCloseConfirmation`, and server-formatted Tab addresses with bare-ID fallback.
- **Shell, sidebar, layout, adapters, and footer** (`app/frontend/src/lib/grid-v2-layout.ts`, `grid-v2-view-adapters.ts`, `grid-v2-tab-drag.ts`, `app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx`, `grid-v2-sidebar-rows.tsx`, `grid-v2-footer.tsx`, `grid-v2-stage.tsx`, `grid-v2-tab-view.tsx`): `GridV2ShellEntry` composes `<Shell>` + `useSidebarResize()` with `GridV2Sidebar`, `GridV2Stage`, and `GridV2Footer`, registers `TopBarSlot` via `useOptionalRegisterTopBarSlot`, renders an identifiable offline diagnostic stage when the selected host is unavailable, computes split geometry and live split stream posture (`high` for all visible writable splits, `normal` read-only, `paused` hidden; keyboard/cursor on `focused_tab_id` only), wires `application/x-grid-tab+json` drag sources on sidebar rows and pane headers/pills, and adapts `WindowInfo`/kind views with zero `pane_` DOM leakage.
- **Verification**: tested against `configs/fixtures/grid-v2/` via `GridV2MockServer` (`app/frontend/src/test-utils/grid-v2-mock-server.ts`, with `richHarness` multi-host fixtures), unit/component suites (`grid-v2-client.test.ts`, `grid-v2-layout.test.ts`, `grid-v2-tab-drag.test.ts`, `grid-v2-view-adapters.test.ts`, `grid-v2-workspace-context.test.tsx`, `grid-v2-sidebar.test.tsx`, `grid-v2-footer.test.tsx`, `grid-v2-entry.test.tsx`, `shell-grid-v2.test.ts`), and Playwright E2E/demo on the dev-only `/__grid-v2` harness route (`grid-v2-pages.spec.ts`, `grid-v2-sidebar-footer.spec.ts`, `grid-v2-pages.demo.ts`, `grid-v2-sidebar-footer.demo.ts`).

## Design Decisions

### Multi-host Workspace prefetch slices in `GridV2WorkspaceProvider`
**Decision**: Extend `GridV2WorkspaceProvider` to accept `hosts?: HostConnection[]` (and synthesize multi-host lists from `ShellHostsContext` when in the Electron desktop shell), prefetching `ReconciledWorkspaceV2` and measuring round-trip latency into per-host slices while keeping unavailable hosts identifiable and isolated.
**Why**: The single multi-host sidebar tree requires displaying Pages and Tabs for all registered hosts simultaneously and supporting one-action cross-host Tab selection that preserves the outgoing host's layout and selection without cross-host state leakage.
**Rejected**: Fetching only the active host's workspace (hides other hosts' Pages/Tabs behind a separate switcher) or creating a separate duplicate store outside `GridV2WorkspaceProvider` (splits CAS mutation serialization and risks selection drift).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer
