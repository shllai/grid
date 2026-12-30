# Intake: Terminal 1:1 Line Height, Split Priority High, Resizable Sidebar & Recording Fixes

**Change**: 261230-rr6o-terminal-sizing-split-priority-sidebar-resize
**Created**: 2026-12-30

## Origin

> **Linear Plan**: Grid Pages (`960a9fcf1722`) — https://linear.app/shllai/project/grid-pages-960a9fcf1722
> **Issue**: `SHL-183` (parent `SHL-155`, blocks `SHL-186`) — https://linear.app/shllai/issue/SHL-183/terminal-11-line-height-split-priorityhigh-resizable-sidebar-and
>
> Implement the independent UI craft items agreed on SHL-155 (Items 1, 2, 4, 5):
>
> * **Constant 1:1 terminal rendering (`GridTerminal`):** Size `<canvas>` to exact grid CSS pixels (`targetW / dpr × targetH / dpr`, top-left aligned inside palette background) instead of `w-full h-full`; keep 1:1 cell size for read-only observers (clip/scroll, never stretch).
> * **Split terminal ownership (`GridTerminalSurface`):** Subscribe every visible non-read-only terminal with `priority: "high"` (hidden stack/pane tabs stay `"paused"`) so tab switches, sidebar resizes, and split drags resize all visible terminals immediately.
> * **Resizable left panel (`GridWorkspacePage`, `useSidebarResize`, `viewer-prefs`, `app/desktop/src/prefs.ts`):** Share `useSidebarResize()` with `min: 160px`, `default: 220px`, `max: 480px`, `45%` viewport cap, primary-button/zero-move/double-click reset, `pointer-events-none` during drag, focusable `role="separator"` keyboard controls, and `Cmd+K` actions.
> * **Recording bug fixes:** VS Code tile `flex flex-col` + `h-full`; Webview empty-state `my-auto`; minimal sidebar hover padding fix for badge overlap (temporary until Page rows land in M1).
>
> **Completion test:** Unit + Playwright desktop/mobile checks plus `just demo` evidence proving constant line height across resizes, live split resize, sidebar drag persistence, and fixed VS Code/Webview tiles.
>
> **In this PR** — Update the UI spec with the sizing, visibility and sidebar behavior verified here.

Initiated as a one-shot Linear-backed build issue (`SHL-183`) under parent `SHL-155`. Parent `SHL-155`'s 2026-12-30 alignment note confirms that Items 1, 2, 4, and 5a/5b/5c ship independently here while Item 3 (retiring `grid-terminal-utility-bar`, Tab Toolbar projection, and Page-level `<ComposeStrip>`) belongs to `SHL-186` (which `SHL-183` blocks).

## Why

1. **Distorted terminal line height and aspect ratio**: `<GridTerminal>` renders `<canvas className="block w-full h-full">` while the three renderer backends (`Canvas2DBackend`, `WebGL2Backend`, `WebGPUBackend`) size the canvas backing store strictly to integer grid cell dimensions (`targetW = cols * cellWidthPx`, `targetH = rows * cellHeightPx`). Stretching an integer-cell backing buffer to fill the arbitrary CSS box of the viewport causes visible row-spacing drift whenever the viewport height is not an exact multiple of `cellHeightCss`, warps glyphs during live resizes before the PTY catches up, and stretches read-only observer views whenever the owner's PTY dimensions differ from the observer's tile.
2. **Stale unfocused split terminals**: `GridTerminalSurface` currently subscribes visible unfocused split terminals with `priority: "normal"` (`!activeInStack ? "paused" : focused ? "high" : "normal"`). Because `app/backend/api/gmux_ws.go:427` derives ownership via `isOwner := !ctl.ReadOnly && prio == gmux.PriorityHigh && resp.Priority == gmux.PriorityHigh`, every unfocused visible terminal in a split gets `isOwner = false`, which disables `sendResizeIfOwner()`. As a result, dragging a split sash, resizing the sidebar, or switching tabs leaves unfocused visible terminals frozen at stale cols/rows until clicked.
3. **Unresizable workspace sidebar & incomplete drag/keyboard ergonomics**: `HostOverviewPage` and `PlanPage` already mount `useSidebarResize()`, but `GridWorkspacePage` omits it entirely — users on `/workspace*` cannot drag the left panel wider for long workspace/tab names or narrower for more terminal space. Meanwhile, the shared `useSidebarResize()` hook caps at `400px` (both `viewer-prefs.ts` and `app/desktop/src/prefs.ts`), lacks a `45%` viewport cap for narrower windows, starts drags on non-primary mouse buttons, persists on zero-movement clicks, lacks double-click reset, lacks focusable keyboard controls on `role="separator"`, and has no `Cmd+K` resize actions (violating Constitution §V Keyboard-First).
4. **Recording UI defects**:
   - `GridVSCodeSurface` wraps `<CodeSurface>` in `<div className="h-full w-full min-h-0 min-w-0">` without `flex flex-col`, so `<CodeSurface>`'s `flex-1` `<iframe>` and empty/pending states lose flex height and collapse instead of filling the tile.
   - `GridWebviewSurface`'s empty state (`data-testid="grid-webview-empty"`) combines `justify-center` with `overflow-y-auto`, which clips the top of the onboarding copy out of scroll reach in short split tiles.
   - `GridSidebar`'s `GridTabRow` (`pr-11`) and `GridWorkspaceRow` (`pr-2`) let the absolute `~52px` hover action cluster (`✎ ×`, `HOVER_CLUSTER_CLASS`) overlap the tab surface-count badge (`6 ✎ ×`) and long names on hover.

## What Changes

### 1. Constant 1:1 Terminal Rendering (`GridTerminal` & Shared Renderer)

- **Exact CSS pixel sizing across all backends**:
  - Add a shared helper in `app/frontend/src/lib/gmux/renderer/` (e.g., `syncPaneCanvasSize(canvas, targetW, targetH, dpr)`) called by `Canvas2DBackend.renderPane`, `WebGL2Backend.renderPane`, and `WebGPUBackend.renderPane` (or centrally in `GridRendererEngine.flushDirtyPanes` / each backend).
  - When updating `canvas.width = targetW` and `canvas.height = targetH` (where `targetW = Math.max(1, frame.cols * metrics.cellWidthPx)` and `targetH = Math.max(1, frame.rows * metrics.cellHeightPx)`), also synchronize inline CSS dimensions:
    ```ts
    const cssW = `${targetW / dpr}px`;
    const cssH = `${targetH / dpr}px`;
    if (canvas.style.width !== cssW) canvas.style.width = cssW;
    if (canvas.style.height !== cssH) canvas.style.height = cssH;
    ```
  - This guarantees every rendered cell row has constant CSS height `metrics.cellHeightPx / metrics.dpr` across all viewport heights, split resizes, sidebar drags, and DPR changes.
- **Top-left aligned canvas inside palette background (`app/frontend/src/components/grid-terminal/grid-terminal.tsx`)**:
  - Replace `<canvas className="block w-full h-full" ... />` with `<canvas className="block shrink-0" ... />` (keeping `style={{ imageRendering: "pixelated" }}` and `data-testid="grid-terminal-canvas"`).
  - Keep the outer container (`containerRef`) and `grid-terminal-viewport` painted with `activePalette.background` so any sub-cell remainder along the right/bottom edges blends seamlessly with the terminal background.
  - In `sendResizeIfOwner()`, compute `cols` and `rows` using the exact rendered cell CSS dimensions (`m.cellWidthPx / m.dpr` and `m.cellHeightPx / m.dpr`) so `cols * (cellWidthPx / dpr) <= viewportWidth` and `rows * (cellHeightPx / dpr) <= viewportHeight` — preventing 1px fractional-DPR overflow for interactive owners.
- **Read-only observer clip/scroll (never stretch)**:
  - When `!interactiveOwner` (read-only prop or non-owner observer), keep the canvas at 1:1 `targetW / dpr × targetH / dpr` and set `grid-terminal-viewport` overflow to `overflow-auto` (while `interactiveOwner` uses `overflow-hidden`) so an observer viewing a larger remote PTY clips/scrolls cleanly at true cell size instead of stretching.
  - In `getCellAtPointer()`, anchor pointer hit-testing to `canvasRef.current?.getBoundingClientRect() ?? vp.getBoundingClientRect()` (using `m.cellWidthPx / m.dpr` and `m.cellHeightPx / m.dpr`) so text selection, word/line clicks, mouse reporting, and OSC 8 link hover stay aligned even when an observer scrolls the viewport.

### 2. Split Terminal Ownership (`GridTerminalSurface`)

- **All visible non-read-only terminals subscribe at `priority: "high"`**:
  - In `app/frontend/src/components/grid/surfaces/grid-terminal-surface.tsx`, update stream priority derivation from:
    ```ts
    const priority: StreamPriority = !activeInStack
      ? "paused"
      : focused
        ? "high"
        : "normal";
    ```
    to:
    ```ts
    const priority: StreamPriority = !activeInStack
      ? "paused"
      : readOnly
        ? "normal"
        : "high";
    ```
    (accepting an optional `readOnly?: boolean` prop defaulting to `false`, passed through to `<GridTerminal readOnly={readOnly} />`).
  - Keep `focused={focused && activeInStack}` unchanged so only the focused split owns keyboard/IME focus, active cursor style, and docked `ComposeStrip`.
  - Hidden surfaces in a stack (`activeInStack === false`) remain `priority: "paused"`.
  - Because `gmux_ws.go:427` sets `isOwner = !ctl.ReadOnly && prio == PriorityHigh && resp.Priority == PriorityHigh`, every visible non-read-only split terminal becomes an interactive resize owner and immediately emits `resize` on tab switch, sidebar drag, and split sash drag.
  - Update `app/frontend/src/components/grid/surfaces/grid-surface-view.test.tsx` (specifically the existing priority test at line 399) to assert `priority: "high"` for visible unfocused non-read-only terminals, `"normal"` for visible read-only terminals, and `"paused"` for hidden stack tabs (`activeInStack: false`).

### 3. Resizable Left Panel (`GridWorkspacePage`, `useSidebarResize`, `ChromeContext`, `viewer-prefs`, `app/desktop/src/prefs.ts`)

- **Shared bounds (`160 / 220 / 480`) and 45% viewport cap**:
  - Update `SIDEBAR_WIDTH_BOUNDS` in `app/frontend/src/lib/viewer-prefs.ts` to `{ default: 220, min: 160, max: 480 }`.
  - Update `WIDTH_BOUNDS` in `app/desktop/src/prefs.ts` to `{ min: 160, max: 480 }` (keeping both files strictly aligned per their existing cross-file comments; update unit assertions in `app/desktop/src/prefs.test.ts` and `app/frontend/src/lib/shell.test.ts`).
  - Add a shared pure helper in `app/frontend/src/lib/viewer-prefs.ts`:
    ```ts
    export const SIDEBAR_VIEWPORT_MAX_RATIO = 0.45;
    export function effectiveSidebarMaxWidth(viewportWidth?: number): number {
      if (viewportWidth === undefined || !Number.isFinite(viewportWidth) || viewportWidth <= 0) {
        return SIDEBAR_WIDTH_BOUNDS.max;
      }
      return Math.max(
        SIDEBAR_WIDTH_BOUNDS.min,
        Math.min(SIDEBAR_WIDTH_BOUNDS.max, Math.floor(viewportWidth * SIDEBAR_VIEWPORT_MAX_RATIO)),
      );
    }
    ```
  - In `app/frontend/src/contexts/chrome-context.tsx`, track window viewport width (updating on `window.resize`) and clamp the exposed rendered `sidebarWidth` to `[SIDEBAR_WIDTH_BOUNDS.min, effectiveSidebarMaxWidth(viewportWidth)]` without mutating the stored user preference on passive window shrink — so `<Shell>`, `TopBar` (`SidebarHead`), `StatusBar` / `GridStatusBar`, and `useSidebarResize` stay pixel-locked on every desktop viewport width.
- **Hardened pointer + keyboard controls in `app/frontend/src/hooks/use-sidebar-resize.tsx`**:
  - **Primary-button guard**: ignore `pointerdown` when `e.button !== 0` (right/middle click never starts a drag or captures the pointer).
  - **Zero-move guard**: track `moved = false` during the drag (`e.clientX !== startX` flips `moved = true`); on `pointerup`/`pointercancel`, only call `persistSidebarWidth(clamped)` if `moved` is true (plain clicks and double-clicks never write spurious prefs).
  - **Live clamping**: clamp drag moves to `[SIDEBAR_WIDTH_BOUNDS.min, effectiveMax]` where `effectiveMax = effectiveSidebarMaxWidth(window.innerWidth)`.
  - **Double-click reset**: `onDoubleClick` on the separator resets sidebar width to `SIDEBAR_WIDTH_BOUNDS.default` (`220`) and calls `persistSidebarWidth(SIDEBAR_WIDTH_BOUNDS.default)`.
  - **Focusable `role="separator"` keyboard controls**:
    - Add `tabIndex={0}` and visible focus-visible styling (`focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent-green` / lighting `.rk-sash` on focus-visible).
    - Set `aria-valuenow={sidebarWidth}`, `aria-valuemin={SIDEBAR_WIDTH_BOUNDS.min}`, `aria-valuemax={effectiveMax}`.
    - Handle `onKeyDown`:
      - `ArrowLeft`: narrow by `16px` (`48px` with `Shift`), clamped to `[min, effectiveMax]`, persisted via `persistSidebarWidth`.
      - `ArrowRight`: widen by `16px` (`48px` with `Shift`), clamped to `[min, effectiveMax]`, persisted via `persistSidebarWidth`.
      - `Home`: set to `SIDEBAR_WIDTH_BOUNDS.min` (`160`) and persist.
      - `End`: set to `effectiveMax` and persist.
      - `Enter` or `"0"`: reset to `SIDEBAR_WIDTH_BOUNDS.default` (`220`) and persist.
- **Wire `useSidebarResize()` into `GridWorkspacePage` + `pointer-events-none` during drag**:
  - Call `const { isDragging: sidebarResizing, sidebarResizeHandle } = useSidebarResize();` in `app/frontend/src/components/grid/grid-workspace-page.tsx`.
  - Pass `sidebarResizing={sidebarResizing}` and `sidebarResizeHandle={sidebarResizeHandle}` to `<Shell>`.
  - Add `${sidebarResizing ? " pointer-events-none select-none" : ""}` to `data-testid="grid-workspace-content"` (and apply the same guard to `HostOverviewPage`'s content container for consistency with `PlanPage`, ensuring embedded iframes / VS Code / webviews / terminals never swallow pointer events mid-drag).
- **`Cmd+K` Command Palette actions (`app/frontend/src/hooks/use-global-palette-actions.ts`)**:
  - Register keyboard-first sidebar width actions beside `Sidebar: Toggle` and `Sidebar: Focus` (Constitution §V):
    - `sidebar-widen`: `"Sidebar: Widen"` — widens by `40px` (opening sidebar if closed, clamping to `effectiveMax`, persisting).
    - `sidebar-narrow`: `"Sidebar: Narrow"` — narrows by `40px` (clamping to `min`, persisting).
    - `sidebar-reset-width`: `"Sidebar: Reset width"` — resets to `220px` and persists.

### 4. Recording Bug Fixes

- **VS Code tile full-height layout (`app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx` & `app/frontend/src/components/code-surface.tsx`)**:
  - Change `GridVSCodeSurface`'s wrapper `<div>` from `className="h-full w-full min-h-0 min-w-0"` to `className="flex flex-col h-full w-full min-h-0 min-w-0"`.
  - Ensure `<CodeSurface>`'s root elements (`<iframe>`, `code-surface-empty`, `code-surface-pending`) carry `h-full` alongside `flex-1` (`flex-1 h-full w-full border-0` on `<iframe>`, `flex-1 h-full min-h-0 ...` on empty/pending states) so the editor fills 100% of the tile height in both solo and split layouts.
- **Webview empty-state scroll-safe centering (`app/frontend/src/components/grid/surfaces/grid-webview-surface.tsx`)**:
  - In `data-testid="grid-webview-empty"`, replace `justify-center` on the `overflow-y-auto` container with an inner flex column carrying `my-auto` (`className="my-auto flex flex-col items-center gap-1 w-full"`) inside `className="h-full w-full flex flex-col items-center px-6 py-6 bg-bg-primary overflow-y-auto font-mono"`. When the tile is tall, `my-auto` centers vertically; when the tile is short (horizontal split or small viewport), the top stays flush and the entire onboarding block remains scrollable without top clipping.
- **Minimal sidebar hover padding fix for badge overlap (`app/frontend/src/components/grid/grid-sidebar.tsx`)**:
  - Temporary minimal fix until collapsible Page rows land in M1 (`SHL-186`):
  - On `GridTabRow`, keep rest padding compact while adding hover/focus-within right padding (`group-hover:pr-14 group-has-[:focus-visible]:pr-14`) and hiding the `sfcIds.length > 1` surface-count badge on hover/focus-within on fine pointers (`group-hover:hidden group-has-[:focus-visible]:hidden coarse:inline`) so the `✎ ×` hover action cluster (`~52px`) never collides with the count badge (`6 ✎ ×`) or tags/title.
  - On `GridWorkspaceRow`, add `group-hover:pr-14 group-has-[:focus-visible]:pr-14` so long workspace names truncate cleanly before the `✎ ×` hover cluster.

### 5. UI Spec Update & Verification

- **UI Spec update**:
  - Update `docs/specs/ui-state.md` and `docs/specs/surface-layout.md` with a concise Standalone Grid section documenting:
    1. `<GridTerminal>` constant 1:1 `<canvas>` CSS pixel sizing (`targetW / dpr × targetH / dpr`, top-left aligned in palette background, read-only observer clip/scroll without stretch).
    2. Split terminal visibility & stream priority contract (all visible non-read-only terminals subscribe `priority: "high"` for immediate resize ownership; visible read-only terminals use `"normal"`; hidden stack/pane tabs stay `"paused"`).
    3. Desktop resizable left sidebar contract (`160px` min, `220px` default, `480px` max, `45%` viewport cap, pointer primary-button/zero-move/double-click reset, `pointer-events-none` + transient occlusion during drag, focusable `role="separator"` keyboard controls, `Cmd+K` palette actions, and cross-host `viewer.sidebarWidth` / `hexokit-sidebar-width` persistence).
- **Tests & `just demo` evidence**:
  - **Unit tests**: renderer backends / `GridTerminal` 1:1 canvas CSS sizing & observer overflow (`grid-terminal.test.tsx`, `engine.test.ts`), `GridTerminalSurface` priority matrix (`grid-surface-view.test.tsx`), `useSidebarResize` pointer/keyboard/double-click/45%-cap behavior (`use-sidebar-resize.test.tsx`), `viewer-prefs` & `app/desktop/src/prefs.test.ts` `480px` bounds, `useGlobalPaletteActions` sidebar resize commands, `GridVSCodeSurface` flex-col/h-full, `GridWebviewSurface` `my-auto`, and `GridSidebar` hover padding/badge non-overlap (`grid-sidebar.test.tsx`).
  - **Playwright E2E** (with Constitution § Test Intent Comments): desktop + mobile checks verifying constant terminal line height across viewport/split/sidebar resizes, live simultaneous resize of unfocused visible split terminals, sidebar drag/keyboard/double-click persistence across reload, VS Code tile full-height rendering, Webview empty-state scrollability without clipping, and sidebar hover badge clearance.
  - **PR evidence (`just demo`)**: web demo spec (`app/frontend/tests/demo/`) covering desktop + mobile viewports, AND desktop shell demo spec (`app/desktop/tests/demo/`) required by Constitution § PR Evidence since `app/desktop/src/prefs.ts` is modified.

### Explicitly Out of Scope

- `SHL-155` Item 3 (removing `grid-terminal-utility-bar`, projecting kind controls into a shell-owned Tab Toolbar, and moving `<ComposeStrip>` to Page-level `<Shell bottomBarChildren>`) belongs to `SHL-186` and MUST NOT be implemented here.
- Collapsible Page rows replacing tab surface-count badges belong to `SHL-186` (M1); this change only applies the minimal hover padding/hide fix in `GridSidebar`.

## Affected Memory

- `hexokit/ui/grid-terminal`: (modify) Document 1:1 `<canvas>` CSS pixel sizing (`targetW / dpr × targetH / dpr`), top-left palette-background alignment, read-only observer clip/scroll without stretching, canvas-anchored pointer hit-testing, and `GridTerminalSurface` subscribing all visible non-read-only terminals at `priority: "high"` (hidden stack tabs `"paused"`).
- `hexokit/ui/sidebar`: (modify) Document `160–480px` bounds, `45%` viewport cap, primary-button/zero-move/double-click reset, focusable `role="separator"` keyboard controls, `GridWorkspacePage` adoption of `useSidebarResize()`, `pointer-events-none` during drag, and `GridSidebar` hover padding/badge non-overlap.
- `hexokit/ui/routes-and-shell`: (modify) Document `ChromeContext` viewport-capped effective `sidebarWidth` alignment across `Shell`, `TopBar`, and `GridStatusBar`, and `GridWorkspacePage` sidebar resize wiring.
- `hexokit/ui/keyboard-and-palette`: (modify) Document `Sidebar: Widen`, `Sidebar: Narrow`, and `Sidebar: Reset width` global palette actions and focusable separator keyboard controls.
- `hexokit/ui/lenses-and-layout`: (modify) Document `GridVSCodeSurface` `flex flex-col` + `CodeSurface` `h-full` layout contract and `GridWebviewSurface` empty-state `my-auto` scroll-safe centering.
- `hexokit/desktop-shell`: (modify) Update `viewer.sidebarWidth` bounds in `prefs.ts` documentation from `160–400px` to `160–480px`.

## Impact

- **Frontend terminal renderer & component**: `app/frontend/src/lib/gmux/renderer/{canvas2d-backend,webgl2-backend,webgpu-backend,engine}.ts`, `app/frontend/src/components/grid-terminal/grid-terminal.tsx`, `app/frontend/src/components/grid/surfaces/grid-terminal-surface.tsx`
- **Frontend sidebar resize, chrome & palette**: `app/frontend/src/hooks/use-sidebar-resize.tsx`, `app/frontend/src/contexts/chrome-context.tsx`, `app/frontend/src/lib/viewer-prefs.ts`, `app/frontend/src/components/grid/grid-workspace-page.tsx`, `app/frontend/src/components/host-overview-page.tsx`, `app/frontend/src/hooks/use-global-palette-actions.ts`
- **Frontend recording fixes**: `app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx`, `app/frontend/src/components/code-surface.tsx`, `app/frontend/src/components/grid/surfaces/grid-webview-surface.tsx`, `app/frontend/src/components/grid/grid-sidebar.tsx`
- **Desktop shell prefs**: `app/desktop/src/prefs.ts`, `app/desktop/src/prefs.test.ts`
- **Specs & Tests**: `docs/specs/ui-state.md`, `docs/specs/surface-layout.md`, colocated Vitest suites, Playwright E2E specs, and `app/frontend/tests/demo/` + `app/desktop/tests/demo/` demo specs.
- **No backend Go changes required**: `app/backend/api/gmux_ws.go:427` already grants `isOwner = true` when `!ctl.ReadOnly && prio == PriorityHigh && resp.Priority == PriorityHigh`.

## Open Questions

None — all four workstreams and their bounds, behaviors, and out-of-scope boundaries are explicitly specified in `SHL-183` and parent `SHL-155`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Sync `canvas.style.width = "${targetW / dpr}px"` and `canvas.style.height = "${targetH / dpr}px"` across all three renderer backends (`Canvas2DBackend`, `WebGL2Backend`, `WebGPUBackend`), drop `w-full h-full` from `<canvas>`, and derive owner `cols`/`rows` from `cellWidthPx / dpr` × `cellHeightPx / dpr` | Explicitly specified by SHL-183 (`targetW / dpr × targetH / dpr`, top-left aligned inside palette background); using exact rendered CSS cell dimensions prevents 1px fractional-DPR overflow | S:95 R:90 A:95 D:95 |
| 2 | Certain | Keep 1:1 `<canvas>` dimensions for read-only observers (`!interactiveOwner`), use `overflow-auto` on `grid-terminal-viewport` when observing (vs `overflow-hidden` for owners), and anchor pointer hit-testing to `canvas.getBoundingClientRect()` | Explicitly specified by SHL-183 (clip/scroll, never stretch) and keeps mouse selection/hover accurate when scrolled | S:85 R:90 A:90 D:85 |
| 3 | Certain | Subscribe all visible (`activeInStack`) non-read-only `GridTerminalSurface` instances with `priority: "high"`, visible read-only with `"normal"`, and hidden stack tabs with `"paused"`, while preserving `focused={focused && activeInStack}` for IME/cursor/compose | Explicitly specified by SHL-183 and directly matches `app/backend/api/gmux_ws.go:427` ownership derivation | S:95 R:95 A:95 D:95 |
| 4 | Certain | Raise `sidebarWidth` max from `400px` to `480px` in both `viewer-prefs.ts` and `app/desktop/src/prefs.ts`, and clamp rendered `sidebarWidth` in `ChromeContext` to `effectiveSidebarMaxWidth(viewportWidth)` (`min(480, floor(viewportWidth * 0.45))`, floored at `160`) without mutating persisted width on passive window shrink | Keeps `<Shell>`, `TopBar` (`SidebarHead`), `GridStatusBar`, and `useSidebarResize` aligned across desktop viewport sizes while preserving user preference on wider screens | S:80 R:85 A:85 D:75 |
| 5 | Certain | Make `useSidebarResize` separator focusable (`tabIndex={0}`) with `ArrowLeft`/`ArrowRight` (±16px, ±48px with `Shift`), `Home` (`160px`), `End` (`effectiveMax`), `Enter`/`0` + double-click reset (`220px`), primary-button (`e.button === 0`) and zero-move guards, `pointer-events-none select-none` during drag on `GridWorkspacePage` (and `HostOverviewPage`), and `Cmd+K` actions (`Sidebar: Widen`, `Sidebar: Narrow`, `Sidebar: Reset width`) | Explicitly specified by SHL-183 and Constitution §V Keyboard-First; step sizes follow existing keyboard resize conventions and are easily adjusted | S:80 R:90 A:85 D:75 |
| 6 | Confident | Document the verified sizing, visibility, and sidebar behavior in `docs/specs/ui-state.md` and `docs/specs/surface-layout.md` via Standalone Grid authority sections (matching `docs/specs/architecture.md`) | SHL-183 requires updating the UI spec in this PR; `ui-state.md` owns viewer preferences/sidebar state and `surface-layout.md` owns tile sizing/visibility | S:70 R:90 A:75 D:70 |
| 7 | Certain | Exclude `SHL-155` Item 3 (`grid-terminal-utility-bar` removal / Tab Toolbar / Page-level `ComposeStrip`) and keep `GridSidebar` hover padding/badge hide minimal (`group-hover:pr-14` + hiding tab surface-count badge on hover/focus-within) | Explicitly scoped out in `SHL-183` and `SHL-155` 2026-12-30 alignment comment (`SHL-186` owns Item 3 and collapsible Page rows) | S:95 R:95 A:95 D:95 |
| 8 | Certain | Collect both web (`app/frontend/tests/demo/`, desktop + mobile) and Electron shell (`app/desktop/tests/demo/`) `just demo` PR evidence | Constitution § PR Evidence mandates web desktop+mobile recordings for web UI changes and a shell recording whenever `app/desktop/src/` is modified | S:90 R:95 A:95 D:95 |

8 assumptions (7 certain, 1 confident, 0 tentative, 0 unresolved).
