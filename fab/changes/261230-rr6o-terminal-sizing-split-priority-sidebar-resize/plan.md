# Plan: Terminal 1:1 Line Height, Split Priority High, Resizable Sidebar & Recording Fixes

**Change**: 261230-rr6o-terminal-sizing-split-priority-sidebar-resize
**Intake**: `intake.md`

## Requirements

### Non-Goals

- Removing `grid-terminal-utility-bar`, projecting kind controls into a shell-owned Tab Toolbar, or moving `<ComposeStrip>` to Page-level `<Shell bottomBarChildren>` (`SHL-155` Item 3) — owned by `SHL-186`.
- Replacing sidebar tab surface-count badges with collapsible Page rows (M1) — owned by `SHL-186`; this change ships only the minimal hover-padding / badge-hide fix in `GridSidebar`.
- Modifying Go backend `/ws/grid/terminals` ownership rules — `app/backend/api/gmux_ws.go:427` already grants `isOwner = true` for `!ctl.ReadOnly && prio == PriorityHigh && resp.Priority == PriorityHigh`.

### Design Decisions

#### Exact 1:1 CSS Pixel Canvas Sizing Across All Renderer Backends
**Decision**: Synchronize `canvas.style.width = "${targetW / dpr}px"` and `canvas.style.height = "${targetH / dpr}px"` alongside `canvas.width = targetW; canvas.height = targetH` in a shared renderer helper invoked by `Canvas2DBackend`, `WebGL2Backend`, and `WebGPUBackend`, drop `w-full h-full` from `<canvas>`, and derive interactive owner `cols`/`rows` from `cellWidthPx / dpr` × `cellHeightPx / dpr`.
**Why**: Every backend already sizes the backing store to integer cell device pixels (`cols * cellWidthPx × rows * cellHeightPx`). Stretching `<canvas>` via CSS `w-full h-full` distorted line height whenever container pixels were not an exact multiple of cell height, warped text mid-resize, and stretched read-only observer views. Sizing CSS dimensions directly from `targetW / dpr × targetH / dpr` guarantees constant 1:1 cell geometry on every frame regardless of backend or DPR.
**Rejected**: Padding the backing buffer with extra blank pixels to match `viewportWidth × viewportHeight` (forces full GPU/2D reallocations on every 1px container drag and breaks observer clipping/scrolling).
*Introduced by*: 261230-rr6o-terminal-sizing-split-priority-sidebar-resize

#### Viewport-Capped Effective Sidebar Width in `ChromeContext`
**Decision**: Keep persisted `viewer.sidebarWidth` / `hexokit-sidebar-width` clamped to `[160, 480]` and apply the `45%` viewport cap (`effectiveSidebarMaxWidth(viewportWidth)`) to the rendered `sidebarWidth` exposed by `ChromeContext` (updating on `window.resize`) without overwriting the stored preference on passive window shrinks.
**Why**: `<Shell>`, `TopBar` (`SidebarHead`), `StatusBar`/`GridStatusBar`, and `useSidebarResize` all read `sidebarWidth` from `useChromeState()`. Clamping once in `ChromeContext` prevents any chrome misalignment at narrow desktop widths while restoring the user's preferred width when the window widens again.
**Rejected**: Clamping only inside `useSidebarResize` drag handlers (lets a `480px` saved width overflow narrow desktop viewports on reload or window shrink, or causes `TopBar`/`Shell`/`StatusBar` width drift).
*Introduced by*: 261230-rr6o-terminal-sizing-split-priority-sidebar-resize

### Grid Terminal: 1:1 Rendering & Observer Scroll

#### R1: Constant 1:1 `<canvas>` CSS Pixel Sizing
`<GridTerminal>` and all three renderer backends (`Canvas2DBackend`, `WebGL2Backend`, `WebGPUBackend`) SHALL size the display `<canvas>` backing buffer to `targetW = Math.max(1, frame.cols * metrics.cellWidthPx)` × `targetH = Math.max(1, frame.rows * metrics.cellHeightPx)` AND its inline CSS dimensions to `${targetW / metrics.dpr}px` × `${targetH / metrics.dpr}px`. `<canvas>` SHALL be top-left aligned (`block shrink-0`, NOT `w-full h-full`) inside a viewport/container painted with `activePalette.background`. Interactive owner `sendResizeIfOwner()` SHALL compute `cols = Math.floor(width / (metrics.cellWidthPx / metrics.dpr))` and `rows = Math.floor(height / (metrics.cellHeightPx / metrics.dpr))` (clamped to `[1, MAX_GRID_*]`) so an owner's 1:1 canvas never overflows its viewport.

- **GIVEN** a live `<GridTerminal>` rendering at a fixed font size and DPR across viewport heights that are non-multiples of `cellHeightCss`
- **WHEN** the container resizes (window resize, split sash drag, or sidebar drag)
- **THEN** the `<canvas>` CSS dimensions equal `targetW / dpr × targetH / dpr` (constant `height / rows === cellHeightPx / dpr`), `<canvas>` is top-left aligned, and any sub-cell remainder shows `activePalette.background` with zero vertical or horizontal stretching.

#### R2: Read-Only Observer Clip/Scroll & Canvas-Anchored Hit-Testing
When `<GridTerminal>` is in read-only or non-owner observer mode (`!interactiveOwner`), `<canvas>` SHALL maintain exact 1:1 cell size (`targetW / dpr × targetH / dpr`) without stretching, `grid-terminal-viewport` SHALL use `overflow-auto` so oversized observed grids clip/scroll cleanly (while interactive owners use `overflow-hidden`), and `getCellAtPointer()` SHALL compute cell coordinates relative to `canvasRef.current.getBoundingClientRect()` (falling back to `viewportRef`) using `cellWidthPx / dpr` and `cellHeightPx / dpr`.

- **GIVEN** a read-only observer `<GridTerminal>` receiving a remote grid larger than its tile viewport
- **WHEN** the frame renders and the observer scrolls and selects text or hovers an OSC 8 link
- **THEN** `<canvas>` stays at exact 1:1 CSS pixels (`targetW / dpr × targetH / dpr`), the viewport scrolls without stretching, and pointer hit-testing resolves the exact cell under the cursor.

### Grid Terminal Surface: Split Ownership

#### R3: Visible Split Terminals Subscribe with `priority: "high"`
`GridTerminalSurface` SHALL accept an optional `readOnly?: boolean` prop (default `false`, forwarded to `<GridTerminal>`) and compute stream priority as:
- `"paused"` when `!activeInStack` (hidden stack/pane tab)
- `"normal"` when `activeInStack && readOnly`
- `"high"` when `activeInStack && !readOnly` (regardless of `focused`)

`focused={focused && activeInStack}` SHALL remain unchanged so keyboard/IME focus, active cursor style, and docked `ComposeStrip` remain bound to the single focused split.

- **GIVEN** a Grid workspace tab with two visible side-by-side non-read-only terminal splits (one focused, one unfocused) and one hidden terminal tab inside a stack
- **WHEN** the tab mounts or the user drags a split sash, resizes the sidebar, or switches tabs
- **THEN** both visible terminals subscribe with `priority: "high"`, hold interactive resize ownership (`isOwner: true`), and immediately emit updated `resize` dimensions, while the hidden stack terminal stays `priority: "paused"`.

### Resizable Left Panel: Bounds, Controls & Wiring

#### R4: Aligned `160–480px` Bounds & `45%` Viewport Cap
`SIDEBAR_WIDTH_BOUNDS` in `app/frontend/src/lib/viewer-prefs.ts` SHALL be `{ default: 220, min: 160, max: 480 }` and `WIDTH_BOUNDS` in `app/desktop/src/prefs.ts` SHALL be `{ min: 160, max: 480 }`. `viewer-prefs.ts` SHALL export `SIDEBAR_VIEWPORT_MAX_RATIO = 0.45` and `effectiveSidebarMaxWidth(viewportWidth)` returning `Math.max(160, Math.min(480, Math.floor(viewportWidth * 0.45)))` (falling back to `480` when `viewportWidth` is absent/invalid). `ChromeContext` SHALL clamp the rendered `sidebarWidth` to `[160, effectiveSidebarMaxWidth(viewportWidth)]` on viewport resize without overwriting persisted preference.

- **GIVEN** a desktop user persists `sidebarWidth = 460` on a `1280px`-wide viewport and then narrows the window to `800px`
- **WHEN** the viewport resizes to `800px` and later returns to `1280px`
- **THEN** at `800px` `ChromeContext` exposes `sidebarWidth = 360` (`floor(800 * 0.45)`) across `<Shell>`, `TopBar`, `GridStatusBar`, and `useSidebarResize`, and at `1280px` the rendered width returns to `460`.

#### R5: Hardened `useSidebarResize`, `GridWorkspacePage` Wiring & `Cmd+K` Actions
`useSidebarResize()` (`app/frontend/src/hooks/use-sidebar-resize.tsx`) SHALL:
1. Ignore non-primary button presses (`e.button !== 0`) on `pointerdown`.
2. Track whether pointer movement occurred (`e.clientX !== startX`) and skip `persistSidebarWidth` on zero-move pointerup/pointercancel.
3. Clamp live drag widths and persisted widths to `[160, effectiveSidebarMaxWidth(window.innerWidth)]`.
4. Reset and persist width to `220px` on `onDoubleClick`.
5. Render the `role="separator"` handle as keyboard-focusable (`tabIndex={0}` with visible focus-visible styling and `aria-valuemax={effectiveMax}`) supporting `ArrowLeft`/`ArrowRight` (±16px; ±48px with `Shift`), `Home` (`160px`), `End` (`effectiveMax`), and `Enter`/`0` (reset `220px`), persisting each keyboard adjustment.

`GridWorkspacePage` SHALL call `useSidebarResize()`, pass `sidebarResizing` and `sidebarResizeHandle` to `<Shell>`, and apply `pointer-events-none select-none` to `data-testid="grid-workspace-content"` while `sidebarResizing` is true (and `HostOverviewPage` SHALL apply the same drag class to its content container for parity with `PlanPage`). `useGlobalPaletteActions` SHALL register `Sidebar: Widen` (`+40px`, opening sidebar if closed), `Sidebar: Narrow` (`-40px`), and `Sidebar: Reset width` (`220px`).

- **GIVEN** a desktop user on `/workspace/$ws/$tab`
- **WHEN** the user drags the sidebar handle, right-clicks it, clicks it without moving, double-clicks it, adjusts it via keyboard on the focused separator, or invokes `Sidebar: Widen` / `Sidebar: Narrow` / `Sidebar: Reset width` from `Cmd+K`
- **THEN** drags resize smoothly with `pointer-events-none` on content and persist across reload; right-click and zero-move click do not drag or persist; double-click / `Enter` / `0` / `Sidebar: Reset width` reset to `220px`; and arrow/Home/End/`Cmd+K` actions update and persist within `[160, effectiveMax]`.

### Recording Bug Fixes

#### R6: VS Code Tile Full-Height Layout
`GridVSCodeSurface` (`app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx`) SHALL render its outer container with `flex flex-col h-full w-full min-h-0 min-w-0`, and `CodeSurface` (`app/frontend/src/components/code-surface.tsx`) SHALL include `h-full` on its `<iframe>`, `code-surface-empty`, and `code-surface-pending` root elements.

- **GIVEN** a Grid tab containing a VS Code surface in solo or split layout
- **WHEN** the tile renders (reachable iframe, pending state, or unreachable empty state)
- **THEN** the `CodeSurface` content fills 100% of the tile's available height without collapsing to default iframe height.

#### R7: Webview Empty-State Scroll-Safe Centering
`GridWebviewSurface`'s empty state (`data-testid="grid-webview-empty"` in `app/frontend/src/components/grid/surfaces/grid-webview-surface.tsx`) SHALL NOT use `justify-center` directly on the `overflow-y-auto` scroll container; instead, it SHALL wrap its onboarding content in an inner column carrying `my-auto` inside the `overflow-y-auto` container.

- **GIVEN** a Grid webview surface with no URL mounted in a short split tile (smaller than the onboarding block height) and in a tall solo tile
- **WHEN** the empty state renders
- **THEN** in the tall tile the onboarding block is vertically centered, and in the short tile the top `://` heading starts cleanly at the top padding and the full onboarding block is reachable by vertical scrolling without top clipping.

#### R8: Minimal Sidebar Hover Padding & Badge Non-Overlap
In `app/frontend/src/components/grid/grid-sidebar.tsx`, `GridTabRow` SHALL reserve hover/focus-within right padding (`group-hover:pr-14 group-has-[:focus-visible]:pr-14`) and hide the `sfcIds.length > 1` surface-count badge on fine-pointer hover/focus-within (`group-hover:hidden group-has-[:focus-visible]:hidden coarse:inline`), and `GridWorkspaceRow` SHALL reserve `group-hover:pr-14 group-has-[:focus-visible]:pr-14` so the `✎ ×` hover action cluster never overlaps the surface-count badge or row text.

- **GIVEN** a sidebar tab row with multiple surfaces (showing the count badge) and a long workspace name
- **WHEN** a fine-pointer user hovers or focuses the row
- **THEN** the surface-count badge hides cleanly, the title/tags truncate before the `✎ ×` hover cluster (`pr-14`), and zero visual overlap occurs.

### Documentation & Verification

#### R9: UI Spec Update, Automated Tests & `just demo` PR Evidence
`docs/specs/ui-state.md` and `docs/specs/surface-layout.md` SHALL be updated with Standalone Grid sections documenting the verified 1:1 `<GridTerminal>` sizing & observer scroll/clip behavior, split terminal `priority: "high"` vs `"paused"` visibility/ownership rules, and desktop resizable sidebar bounds/45%-cap/keyboard/`Cmd+K` contract. Unit tests, Playwright desktop & mobile E2E tests (carrying Constitution § Test Intent Comments), and both web (`app/frontend/tests/demo/`) and Electron shell (`app/desktop/tests/demo/`) `just demo` specs SHALL verify all behaviors end-to-end.

- **GIVEN** the completed implementation
- **WHEN** unit tests, Playwright E2E specs, and `just demo` (web desktop+mobile and Electron shell) run on the isolated rig
- **THEN** all checks pass and prove constant terminal line height across resizes, live split resize, sidebar drag persistence, and fixed VS Code/Webview/sidebar tiles.

## Tasks

### Phase 1: Setup & Bounds Alignment

- [x] T001 [P] Update `SIDEBAR_WIDTH_BOUNDS` (`default: 220, min: 160, max: 480`), add `SIDEBAR_VIEWPORT_MAX_RATIO = 0.45` and `effectiveSidebarMaxWidth(viewportWidth)` in `app/frontend/src/lib/viewer-prefs.ts`, align `WIDTH_BOUNDS` (`min: 160, max: 480`) in `app/desktop/src/prefs.ts`, and update tests in `app/desktop/src/prefs.test.ts`, `app/frontend/src/lib/shell.test.ts`, and `app/frontend/src/lib/viewer-prefs-store.test.tsx` <!-- R4 -->

### Phase 2: Core Implementation

- [x] T002 [P] Add shared `syncPaneCanvasSize` helper for `Canvas2DBackend`, `WebGL2Backend`, and `WebGPUBackend` in `app/frontend/src/lib/gmux/renderer/` (`canvas2d-backend.ts`, `webgl2-backend.ts`, `webgpu-backend.ts`, `types-renderer.ts` or new helper), update `app/frontend/src/components/grid-terminal/grid-terminal.tsx` (remove `w-full h-full`, top-left `block shrink-0` inside palette background, exact `cellWidthPx / dpr` × `cellHeightPx / dpr` owner resize math, observer `overflow-auto`, canvas-anchored `getCellAtPointer`), and add/update tests in `app/frontend/src/lib/gmux/renderer/engine.test.ts` and `app/frontend/src/components/grid-terminal/grid-terminal.test.tsx` <!-- R1, R2 -->
- [x] T003 [P] Update `app/frontend/src/components/grid/surfaces/grid-terminal-surface.tsx` to accept optional `readOnly?: boolean` and assign `priority = !activeInStack ? "paused" : readOnly ? "normal" : "high"` while preserving `focused={focused && activeInStack}`, and update `app/frontend/src/components/grid/surfaces/grid-surface-view.test.tsx` <!-- R3 -->
- [x] T004 Update `app/frontend/src/contexts/chrome-context.tsx` to track viewport width on `window.resize` and expose effective rendered `sidebarWidth` clamped to `[160, effectiveSidebarMaxWidth(viewportWidth)]` without overwriting persisted width on passive shrink, and add tests in `app/frontend/src/contexts/chrome-context.test.tsx` <!-- R4 -->
- [x] T005 Harden `app/frontend/src/hooks/use-sidebar-resize.tsx` with primary-button (`e.button === 0`) guard, zero-move persistence guard, live `[160, effectiveMax]` clamping, double-click reset to `220`, and focusable `role="separator"` (`tabIndex={0}`, `aria-valuemax={effectiveMax}`, Arrow/Shift+Arrow/Home/End/Enter/`0` keyboard controls), and add colocated unit tests in `app/frontend/src/hooks/use-sidebar-resize.test.tsx` <!-- R5 -->
- [x] T006 [P] Apply recording bug fixes: add `flex flex-col` on `app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx` + `h-full` on `app/frontend/src/components/code-surface.tsx`; replace `justify-center` with inner `my-auto` in `app/frontend/src/components/grid/surfaces/grid-webview-surface.tsx`; add `group-hover:pr-14 group-has-[:focus-visible]:pr-14` and hide tab surface-count badge on fine-pointer hover/focus-within in `app/frontend/src/components/grid/grid-sidebar.tsx`; add/update unit tests in `grid-surface-view.test.tsx`, `code-surface.test.tsx`, and `grid-sidebar.test.tsx` <!-- R6, R7, R8 -->

### Phase 3: Integration & Palette Parity

- [x] T007 Wire `useSidebarResize()` into `app/frontend/src/components/grid/grid-workspace-page.tsx` (`sidebarResizing`, `sidebarResizeHandle` on `<Shell>`, `pointer-events-none select-none` during drag on `grid-workspace-content`) and align `pointer-events-none select-none` during drag on `app/frontend/src/components/host-overview-page.tsx`; register `Sidebar: Widen`, `Sidebar: Narrow`, and `Sidebar: Reset width` in `app/frontend/src/hooks/use-global-palette-actions.ts`; add/update tests in `app/frontend/src/components/grid/grid-workspace-page.test.tsx` and palette tests <!-- R5 -->

### Phase 4: UI Spec, Playwright E2E & Demo Specs

- [x] T008 [P] Update `docs/specs/ui-state.md` and `docs/specs/surface-layout.md` with Standalone Grid authority sections documenting 1:1 `<GridTerminal>` canvas sizing & observer clip/scroll, split terminal `priority: "high"` vs `"paused"` visibility/ownership, and desktop resizable sidebar bounds/45%-cap/keyboard/`Cmd+K` contract <!-- R9 -->
- [x] T009 Add/extend Playwright E2E tests (with Constitution § Test Intent Comments) in `app/frontend/tests/e2e/grid-surface-polish.spec.ts` (or dedicated `app/frontend/tests/e2e/grid-ui-craft.spec.ts`) covering desktop and mobile viewports for constant terminal line height across resizes, live simultaneous split terminal resize, sidebar drag/keyboard/double-click/`Cmd+K` persistence and 45% cap, VS Code full-height tile, Webview empty-state scrollability, and sidebar hover badge non-overlap; run targeted Vitest, desktop prefs tests, and Playwright E2E checks via `just` <!-- R9 -->
- [x] T010 Add web demo spec (`app/frontend/tests/demo/grid-ui-craft.demo.ts`, desktop + mobile) and Electron shell demo spec (`app/desktop/tests/demo/grid-ui-craft.demo.ts`) proving constant line height across resizes, live split resize, sidebar drag persistence, and fixed VS Code/Webview tiles, and verify both lanes run cleanly via `just demo` <!-- R9 -->

## Execution Order

- T001 blocks T004 and T005 (shared bounds and `effectiveSidebarMaxWidth` helper).
- T004 and T005 block T007 (`GridWorkspacePage` integration and `Cmd+K` palette resize actions).
- T002, T003, and T006 are independent of T001/T004/T005 and can proceed in parallel.
- T002–T007 block T009 and T010 (E2E and demo verification).
- T008 can proceed alongside Phase 3/4 once contracts are finalized.

## Acceptance

### Functional Completeness

- [x] A-001 R1: All three renderer backends (`Canvas2DBackend`, `WebGL2Backend`, `WebGPUBackend`) sync `<canvas>` inline CSS dimensions to `targetW / dpr × targetH / dpr`, `<canvas>` omits `w-full h-full` (top-left `block shrink-0` inside palette background), and `sendResizeIfOwner` uses `cellWidthPx / dpr` × `cellHeightPx / dpr`
- [x] A-002 R2: Read-only/non-owner `<GridTerminal>` keeps 1:1 `<canvas>` dimensions with `overflow-auto` on `grid-terminal-viewport` (never stretching) and canvas-anchored pointer hit-testing in `getCellAtPointer`
- [x] A-003 R3: `GridTerminalSurface` subscribes visible (`activeInStack`) non-read-only terminals with `priority: "high"`, visible read-only terminals with `"normal"`, and hidden stack terminals with `"paused"`, preserving `focused={focused && activeInStack}`
- [x] A-004 R4: `SIDEBAR_WIDTH_BOUNDS` (`app/frontend/src/lib/viewer-prefs.ts`) and `WIDTH_BOUNDS` (`app/desktop/src/prefs.ts`) both enforce `min: 160, max: 480` (`default: 220`), `effectiveSidebarMaxWidth` enforces the `45%` viewport cap, and `ChromeContext` clamps rendered `sidebarWidth` on viewport resize without overwriting stored preference
- [x] A-005 R5: `useSidebarResize` enforces primary-button-only drags, zero-move persistence guard, live `[160, effectiveMax]` clamping, double-click reset to `220`, and focusable `role="separator"` keyboard controls; `GridWorkspacePage` wires `useSidebarResize()` into `<Shell>` with `pointer-events-none select-none` during drag (and `HostOverviewPage` matches); `useGlobalPaletteActions` registers `Sidebar: Widen`, `Sidebar: Narrow`, and `Sidebar: Reset width`
- [x] A-006 R6: `GridVSCodeSurface` wrapper carries `flex flex-col h-full w-full min-h-0 min-w-0` and `CodeSurface` root elements carry `h-full`
- [x] A-007 R7: `GridWebviewSurface` `grid-webview-empty` uses inner `my-auto` inside `overflow-y-auto` without `justify-center` on the scroll container
- [x] A-008 R8: `GridSidebar` `GridTabRow` applies `group-hover:pr-14 group-has-[:focus-visible]:pr-14` and hides the `sfcIds.length > 1` badge on fine-pointer hover/focus-within, and `GridWorkspaceRow` applies `group-hover:pr-14 group-has-[:focus-visible]:pr-14`
- [x] A-009 R9: `docs/specs/ui-state.md` and `docs/specs/surface-layout.md` document the verified sizing, visibility, and sidebar behavior

### Behavioral Correctness

- [x] A-010 R1: Resizing a live `<GridTerminal>` container across heights that are non-multiples of cell height keeps rendered CSS line height constant (`canvas.getBoundingClientRect().height / rows === cellHeightPx / dpr`)
- [x] A-011 R3: In a multi-pane split tab, dragging a split sash, resizing the sidebar, or switching tabs resizes both focused and unfocused visible terminals immediately without clicking the unfocused pane first

### Scenario Coverage

- [x] A-012 R1: Unit tests cover 1:1 canvas CSS sizing across renderer backends and `<GridTerminal>` owner resize math
- [x] A-013 R2: Unit tests verify read-only observer `overflow-auto`, 1:1 canvas preservation, and scrolled canvas-anchored `getCellAtPointer`
- [x] A-014 R3: Unit tests in `grid-surface-view.test.tsx` verify `"high"` (visible focused and unfocused non-read-only), `"normal"` (visible read-only), and `"paused"` (hidden stack)
- [x] A-015 R4: Unit tests in `app/desktop/src/prefs.test.ts`, `shell.test.ts`, `viewer-prefs-store.test.tsx`, and `chrome-context.test.tsx` verify `160–480px` bounds and `45%` viewport clamping without mutating persisted width
- [x] A-016 R5: Unit tests in `use-sidebar-resize.test.tsx`, `grid-workspace-page.test.tsx`, and palette tests verify primary-button/zero-move/double-click/keyboard separator controls, `pointer-events-none` during drag, and `Cmd+K` resize actions
- [x] A-017 R6: Unit tests verify `GridVSCodeSurface` `flex flex-col` and `CodeSurface` `h-full`
- [x] A-018 R7: Unit tests verify `GridWebviewSurface` `grid-webview-empty` omits `justify-center` on the scroll container and uses inner `my-auto`
- [x] A-019 R8: Unit tests in `grid-sidebar.test.tsx` verify hover padding and badge hide classes on `GridTabRow` and `GridWorkspaceRow`
- [x] A-020 R9: Playwright desktop and mobile E2E tests (with Constitution § Test Intent Comments) pass on the isolated rig, and both web and Electron shell `just demo` specs exist and run cleanly

### Edge Cases & Error Handling

- [x] A-021 R4: Narrow desktop viewports where `floor(viewportWidth * 0.45) < 160` still floor `effectiveSidebarMaxWidth` at `160` (never inverting `min > max`)
- [x] A-022 R5: Right-click or middle-click on the sidebar separator starts no drag, and a zero-pixel click emits no `persistSidebarWidth` write; unmounting mid-drag cleans up listeners and body cursor

### Code Quality

- [x] A-023 Pattern consistency: New code follows existing TypeScript/React/Tailwind patterns, type narrowing over `as` casts, and uses named constants rather than magic numbers
- [x] A-024 No unnecessary duplication: Canvas CSS sizing logic is shared across all three renderer backends via one helper, and sidebar width clamping/bounds are shared via `viewer-prefs.ts`
- [x] A-025 Comment discipline: Comments state non-obvious invariants or cross-file contracts only — no line-by-line narration or change-ID/PR citations; all Playwright `test()` blocks carry JSDoc **Proves:** and **Steps:** intent comments
- [x] A-026 Scope hygiene: `SHL-155` Item 3 (`grid-terminal-utility-bar`, Tab Toolbar, Page-level `ComposeStrip`) is untouched

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- None — this change adds new functionality without making existing code redundant

## Deferred Findings

- should-fix — `app/frontend/src/components/desktop-shell/host-menu.tsx` — Unstaged modification present in the worktree (`hostCountRef` cleanup and `useEffect` to `useLayoutEffect`) outside `rr6o`'s scope and not part of commit `8abddc37`; exclude or revert it before committing/pushing `rr6o`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `16px` (`48px` with `Shift`) for separator `ArrowLeft`/`ArrowRight` steps and `40px` for `Cmd+K` `Sidebar: Widen` / `Sidebar: Narrow` | Standard accessible splitter step granularity; easily reversible if tuned later | S:80 R:95 A:85 D:80 |
| 2 | Certain | Keep `GridTerminal` `sendResizeIfOwner` using `cellWidthPx / dpr` and `cellHeightPx / dpr` so integer grid CSS size never exceeds viewport dimensions on fractional DPR | Directly follows from `targetW / dpr = cols * (cellWidthPx / dpr)` | S:90 R:90 A:95 D:95 |
| 3 | Confident | Place the new E2E coverage in `app/frontend/tests/e2e/grid-ui-craft.spec.ts` (or extend `grid-surface-polish.spec.ts`) and create paired `grid-ui-craft.demo.ts` specs under both `app/frontend/tests/demo/` and `app/desktop/tests/demo/` | Keeps the SHL-183 verification cohesive and enables `just demo grid-ui-craft --before main` to run both web (desktop + mobile) and Electron shell lanes in one command | S:80 R:90 A:90 D:80 |

3 assumptions (2 certain, 1 confident, 0 tentative).
