# Intake: Pane Tab Bar, Shared Tab Toolbar, Page Compose Targeting and Active-Work Close

**Change**: 261231-hp2n-pane-toolbar-compose-active-close
**Created**: 2026-12-31

## Origin

> Issue Brief: SHL-199 — Pane Tab Bar, shared Tab Toolbar, Page compose targeting and active-work close
>
> Own the Pane headers, terminal controls, close confirmation and Page-level compose strip. The sibling issue owns the sidebar, drop targets and footer.
>
> - With one Tab hide the Pane Tab Bar. Show a draggable grip, glyph, title, Operator indicator when applicable, kind controls and common actions on the Tab Toolbar.
> - At two or more Tabs show draggable titled pills and + above the toolbar. Avoid repeating the title below. Show terminal cwd or leave full space for the Plan bar. The shell owns copy Tab ID/link, split right/below, maximize, overflow and close. Project kind controls into the toolbar, including usage, Find and Export. Remove the terminal-only utility bar.
> - **Copy Tab ID** copies the bare ID, e.g. `tab_7kf3m9x2qp4d`. **Copy Link** uses SHL-198's shared formatter for the Tab's registered HTTPS origin and that ID, e.g. `https://grid.example.org/tab_7kf3m9x2qp4d`. Never substitute a local alias, short host, launch scheme or extra path prefix. If no canonical origin is available, explain why Copy Link is unavailable. Verify both actions after a same-host move. This supersedes the mock's link examples.
> - ⌘T and Pane + use the focused Pane, falling back to top-left. Expose the solo grip and Tab pills as drag sources. Active-work close identifies the session and offers Cancel or Terminate only. Use the same confirmation for every UI close entry point.
> - Dock one ComposeStrip in the Page shell with a target picker for visible terminals. Default to the last focused visible terminal. Keep it mounted when a Plan or webview gains focus. Hide only when no terminal is visible. Revalidate moved or closed targets before sending.
> - Verification: Frontend unit tests, desktop/mobile Playwright and a `just demo` recording covering solo and multi-Tab headers, both drag sources, split focus, stable compose height, target changes and Cancel/Terminate. Update the layout and compose specs. Leave role assignment to SHL-192 and link resolution to SHL-187.
> - Shared drag payload: Use `application/x-grid-tab+json` with `{host_id, tab_id}` (existing drag formats do not carry host + Tab identity). Resolve the current Page from state and validate the source host before moving. Test each side independently with the same payload.

Initiated via `/fab-new` from the Grid Pages plan (`960a9fcf1722`) issue `SHL-199`, building directly on the delivered Grid Pages API v2 stack (`SHL-202`–`SHL-206`).

## Why

1. **Current gap after the API v2 cutover (`SHL-205` / `SHL-206`)**: The v2 shell in `app/frontend/src/components/grid/v2/` (`grid-v2-entry.tsx`, `grid-v2-stage.tsx`, `grid-v2-tab-view.tsx`) intentionally landed with minimal placeholder chrome — a single basic pane header (`Split R` / `Split D` / `Close`), duplicated inner title bars inside every Tab view, an inline amber close-confirmation banner instead of a proper dialog, no docked `ComposeStrip` at the Page level, no drag sources on Pane headers, and no Copy Tab ID / Copy Link, Maximize, Overflow, Usage, Find, or Export controls.
2. **Consequence of leaving it unaddressed**: Users cannot inspect terminal context usage, search or export terminal scrollback, copy canonical Tab IDs or HTTPS links, maximize a split Pane, drag Tabs out of Panes onto Pages, compose into any visible split terminal without layout jumps when inspecting a Plan or Webview, or safely confirm active-work termination through a uniform modal guard. Furthermore, a separate inner terminal utility bar wastes vertical rows inside split terminals, while repeating the Tab title in both a Pane Tab Bar and toolbar starves Plan and Webview controls of width.
3. **Why this architecture**: Making each Pane's header adapt automatically to `pane.tab_ids.length` (1 row when solo, 2 zero-duplication rows at ≥2 Tabs), projecting all kind controls into the shell-owned Tab Toolbar, docking a single Page-level `ComposeStrip` with visible-terminal targeting and pre-send revalidation, and sharing a strict `application/x-grid-tab+json` drag payload lets `SHL-199` and sibling `SHL-200` (sidebar, drop targets, footer) build, test, and merge independently against the same host-scoped API v2 state (`GridV2WorkspaceContext`).

## What Changes

### 1. Adaptive Pane Header: Pane Tab Bar + Shared Tab Toolbar

Replace the placeholder header in `app/frontend/src/components/grid/v2/grid-v2-stage.tsx` with dedicated Pane header components (`grid-v2-pane-tab-bar.tsx` and `grid-v2-tab-toolbar.tsx`), driven per-Pane by `pane.tab_ids.length`:

| Tabs in this Pane | Row 1: Pane Tab Bar | Row 2 (or Row 1 when solo): Shared Tab Toolbar |
|---|---|---|
| **1 (solo)** | **Hidden** (not rendered) | Single header row (~36–40px): draggable grip (`⋮⋮`) + kind glyph + title + Operator badge (when bound) on the left; kind-projected controls in the middle; shell-owned common actions on the right. |
| **≥ 2 (multi-Tab)** | Draggable titled pills (kind glyph, title, unread/Operator indicator, inline `×` close button) + trailing Pane **`+`** button | Same height as solo toolbar. **Never repeats the active Tab's title.** Terminal shows its working directory (`cwd`) + Operator badge if applicable; Plan omits the title caption completely so the Plan bar gets full width; Webview shows its URL input; Settings shows its section switcher. |

- **Zero internal ID leakage**: Internal `pane_<ULID>` IDs MUST remain strictly out of DOM attributes, `data-testid`s, drag payloads, and public callbacks (address everything by `tab_<12>` and split tree `path`).
- **Demo toggle excluded**: The mock's "Tabs per pane" switch is demo-only and MUST NOT be added to production UI.
- **SHL-183 geometry preserved**: Panes remain `flex flex-col h-full min-h-0 min-w-0 overflow-hidden`, all visible writable terminal splits keep `priority: "high"`, hidden stacked Tabs use `priority: "paused"`, and only `selection.focused_tab_id` receives keyboard/IME/active-cursor focus.

### 2. Kind-Projected Controls & Removal of Inner Utility/Title Bars

Remove the duplicated inner header rows inside `app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx` (and guarantee no `grid-terminal-utility-bar` exists) so Tab bodies fill 100% below the shell-owned Tab Toolbar. Project kind-specific controls into the Tab Toolbar slot:

- **Terminal (`kind === "terminal"`)**:
  - **Context Usage**: Update `gridV2TabToWindowInfo` in `app/frontend/src/lib/grid-v2-view-adapters.ts` to parse `reconciled.terminal.agent.context_usage` (supporting both JSON and 15-field pipe-delimited formats) into `PaneContextUsage` on `WindowInfo` and its active `PaneInfo`. Render `<TtyUsagePopover win={view.windowInfo} tileWidth={paneWidth} compact hasRightActions />` in the Tab Toolbar so narrow splits fold `[bar] pct · tokens · t/s` progressively.
  - **Find**: Toolbar button (`Find in terminal`) + `terminal-find` chord (`⌘F`) + `TERMINAL_FIND_OPEN_EVENT` opening `<GridTerminal>`'s controlled `FindBar` (`findOpen` / `onFindOpenChange`) on the focused live terminal Tab.
  - **Export**: Toolbar control (`Export terminal text` → `.txt` and `.md` choices) wired to `<GridTerminal>`'s `exportGridTranscript` via a clean imperative handle / callback prop on `GridTerminal` (so export is directly reachable from the Tab Toolbar without opening Find first).
  - **Non-live state**: When `liveState !== "live"`, keep an explicit `Respawn Terminal` action accessible in the body and Overflow menu.
- **Webview (`kind === "webview"`)**:
  - Compact URL form (`aria-label="Webview URL"`) projected into the Tab Toolbar submitting `onUpdateWebviewUrl(tab.id, urlDraft)`. Keep empty-URL onboarding centered with `my-auto` inside a scrolling container (preserving SHL-183).
- **Plan (`kind === "plan"`)**:
  - Project Plan controls (`DAG | List` segmented control calling `onUpdatePlanMode`, project reference label, zoom readout) into the Tab Toolbar; in multi-Tab Panes drop the left title caption so the Plan bar gets maximum width. Leave Plan Operator role assignment strictly to `SHL-192`.
- **Settings (`kind === "settings"`)**:
  - Project section selector controls (`hosts`, `connections`, `appearance`) calling `onUpdateSettingsSection` into the Tab Toolbar.

### 3. Shell-Owned Common Tab Toolbar Actions & Copy Tab ID / Copy Link Contract

Every Tab Toolbar renders shell-owned common actions on the right (with container-width / `tileWidth` folding into the Overflow menu at narrow split widths so buttons never clip or wrap):

1. **Copy Link** icon button (visible on wide Panes, always in Overflow menu)
2. **Split Right** (`onSplitTab(tab.id, "h")`)
3. **Split Below** (`onSplitTab(tab.id, "v")`, folds into Overflow on very narrow Panes)
4. **Maximize / Restore Pane** (`toggleMaximizeTab(tab.id)`, restores on click or `Escape`; communicates when the Pane already fills the Page)
5. **Overflow (`…`)** menu (floating popover using `@floating-ui/react` + `useOccludes("transient", open)`):
   - `New Tab` (`⌘T` hint — adds in this Pane)
   - `Rename Tab` (updates via `ctx.updateTab(tab.id, { title })`)
   - `Move to Page` (lists other same-host Pages + `New Page`, calling `ctx.moveTab(tab.id, ...)`)
   - `Copy Tab ID` (always available)
   - `Copy Link` (enabled when canonical origin exists; disabled with inline explanation when unavailable)
   - Folded kind / layout actions (`Find in terminal`, `Export (.txt / .md)`, `Split Right`, `Split Below`, `Maximize / Restore`, `Respawn Terminal` when exited)
   - `Close Tab` (routes through unified close confirmation)
   - **Explicitly excluded**: Plan Operator role assignment (`SHL-192`).
6. **Close (`×`)** button (routes through unified close confirmation).

**Copy Tab ID & Copy Link exact contract** (supersedes `mock.html` examples):

- **Copy Tab ID**: Copies the bare validated Tab ID (`tab_7kf3m9x2qp4d`) via `copyToClipboard(tab.id)` and announces via toast.
- **Copy Link**: Consumes the server-formatted `tab.canonical_url` validated through `gridV2TabAddressView(tab)` / `parseCanonicalTabUrl` (`app/frontend/src/types/grid-v2.ts`, matching SHL-198's `gridv2.FormatTabAddress`):
  - Valid example: `https://grid.example.org/tab_7kf3m9x2qp4d` (strictly `https://<fqdn>[:port]/tab_<12>`, default `:443` omitted).
  - **MUST NEVER** fabricate a URL from `window.location.origin`, local alias, short hostname, IP literal, `grid://` launch scheme, or extra path prefix (`/workspace/...`, `/grid/...`).
  - **Unavailable origin**: When `address.canCopyLink === false` (host has no registered HTTPS FQDN origin), **Copy Tab ID** stays enabled, while **Copy Link** is disabled/unavailable and clearly surfaces `NO_CANONICAL_ORIGIN_REASON` (`"Copy Link requires a registered HTTPS FQDN origin on this host; Copy Tab ID is still available."`) via tooltip/aria-description/overflow subtext (and toast if triggered from palette).
  - **Same-host move invariance**: After moving a Tab to another Page or a new Page on the same host, both Copy Tab ID and Copy Link produce the exact same `tab_<12>` and `https://<fqdn>[:port]/tab_<12>`.

### 4. Shared Drag-and-Drop Payload (`application/x-grid-tab+json`) & Both Drag Sources

Create a shared pure module `app/frontend/src/lib/grid-v2-tab-drag.ts` that both `SHL-199` (Pane drag sources + stage drops) and `SHL-200` (sidebar drag sources + sidebar Page/`+` drop targets) can use independently:

```ts
export const GRID_V2_TAB_DRAG_MIME = "application/x-grid-tab+json";

export interface GridV2TabDragPayload {
  host_id: string; // validated host_<12>
  tab_id: string;  // validated tab_<12>
}
```

- **Helpers**:
  - `writeGridV2TabDragData(dataTransfer, payload)`: sets `effectAllowed = "move"`, writes `GRID_V2_TAB_DRAG_MIME` JSON (`{ host_id, tab_id }`) and `text/plain` (`tab_id`).
  - `readGridV2TabDragData(dataTransfer)` / `parseGridV2TabDragPayload(raw)`: parses JSON and validates `isValidHostId(host_id)` and `isValidTabId(tab_id)`.
  - `hasGridV2TabDragType(dataTransfer)`: checks `dataTransfer.types.includes(GRID_V2_TAB_DRAG_MIME)`.
  - `resolveGridV2TabDragMove(workspace, payload)`: validates `payload.host_id === workspace.host_id` (returning a structured cross-host refusal reason like `"Tabs stay on <hostName>"` on mismatch) and resolves the Tab's **current** `page_id` from live `workspace.tabs[payload.tab_id]` state (never from stale drag data).
- **Drag sources exposed by `SHL-199`**:
  1. **Solo Tab Toolbar grip/title caption** (`draggable="true"`, `data-testid="grid-v2-solo-drag-{tabId}"`, `data-drag-source="solo-grip"`): one continuous drag handle covering the `⋮⋮` grip, kind glyph, and title when `pane.tab_ids.length === 1`.
  2. **Multi-Tab Pane Tab Bar pills** (`draggable="true"`, `data-testid="grid-v2-pane-pill-{tabId}"`, `data-drag-source="pane-pill"`): every pill when `pane.tab_ids.length >= 2`, with the inner pill `×` button stopping drag start (`draggable={false}` / `onDragStart` guard).
- Both drag sources call `pinDragImage(e)`, write `application/x-grid-tab+json`, and flip `TileDragContext` to `"move"` for the drag duration (so native Electron web-tile guests hide cleanly).
- Wire Pane stage drop handling on `GridV2Stage` using `resolvePageDropTarget` (`tab_pane` / `split_tab`) + `readGridV2TabDragData` + `resolveGridV2TabDragMove` so drags within a Page (and synthetic `application/x-grid-tab+json` drops in tests) validate host ownership, resolve the current Page from state, and invoke `ctx.moveTab(...)`.

### 5. `⌘T` and Pane `+` Targeting + Keyboard / Palette Wiring

- **`⌘T` (`create-window`)**: When `selectedPage` exists, calls `ctx.createFocusedTab(selectedPage.id, { kind: "terminal", title: "Terminal" }, { focus: true })` — which uses `placement.mode = "focused"` (focused Pane on the Page, falling back to top-left Pane when focus is unset/invalid). When no Page exists on the host, creates a solo Page (`ctx.createSoloPage(...)`).
- **Pane `+`** (trailing button in the Pane Tab Bar, plus `New Tab` in the Tab Toolbar Overflow menu): Opens a compact Tab-kind picker (`Terminal`, `Webview`, `Plan`, `Settings`) targeting that Pane (`ctx.createTabInAnchorPane(pane.active_tab_id, spec, { focus: true })`, falling back to `ctx.createFocusedTab(selectedPage.id, spec, { focus: true })` / top-left if the anchor is absent). Clicking `+` on the focused Pane uses the focused Pane; clicking `+` on an unfocused split Pane targets that Pane directly.
- **Command Palette (`Cmd+K`)** (Constitution Principle V): Register Grid v2 Page/Tab actions in `PaletteActionsContext` when `GridV2ShellEntry` is mounted: `New Tab (⌘T)`, `Split Right`, `Split Below`, `Maximize / Restore Pane`, `Copy Tab ID`, `Copy Link`, `Find in Terminal`, `Export Terminal (.txt)`, `Export Terminal (.md)`, `Close Tab`, `Focus Next Pane`, `Focus Previous Pane`.

### 6. Unified Active-Work Close Confirmation Modal

Replace the inline amber banner in `grid-v2-entry.tsx` with a dedicated modal component (`app/frontend/src/components/grid/v2/grid-v2-close-confirm-dialog.tsx`) built on `Dialog` (`app/frontend/src/components/dialog.tsx`, providing `useFocusTrap` + `useOccludes("modal", true)`):

- **Single path for every UI close entry point**: Solo toolbar `×`, multi-Tab pill `×`, Overflow menu `Close Tab`, `⌘W` / `kill-window` chord, Command Palette `Close Tab`, and sidebar Tab/Page close buttons all invoke `ctx.closeTab(tabId)` / `ctx.closePage(pageId)`, which populates `ctx.pendingCloseConfirmation` when active work is detected (either from live reconciled `terminal.active_work` or from a server `409 active_work_confirmation_required` response).
- **Session identification**: Clearly identifies the target session(s):
  - For a Tab: `"Terminate {tab.title}?"`, Tab ID (`tab_<12>`), host display name, working directory / running command if available, Operator role notice if assigned (`"This Tab is assigned as Plan Operator. Closing it leaves the plan running without an assigned Operator."`), and reassurance that sibling terminals remain open.
  - For a Page: `"Terminate active work on {page.title}?"`, listing the active terminal Tab title(s) and ID(s) on that Page.
- **Actions — Cancel or Terminate ONLY**:
  - `Cancel` (`data-testid="grid-v2-close-cancel"`): dismisses modal, keeps session alive.
  - `Terminate` (`data-testid="grid-v2-close-confirm-terminate"`): calls `ctx.confirmPendingClose()` (`confirm_active_work: true`).
  - Zero detach / "keep running in background" option.
- Non-active-work closes (idle terminals, webviews, plans, settings) proceed immediately without prompting.

### 7. Page-Level Docked `ComposeStrip` with Visible-Terminal Target Picker & Pre-Send Revalidation

Dock a single Page-level `ComposeStrip` at the bottom of `<main>` in `grid-v2-entry.tsx` (below `GridV2Stage`) via a dedicated controller (`app/frontend/src/components/grid/v2/grid-v2-page-compose.tsx`):

- **Visible terminal derivation**:
  - `visibleTerminalTabs`: all Tabs in `selection.visible_tab_ids` (for the active `selectedPage`) with `kind === "terminal"`. On narrow mobile viewports where only the focused Pane is rendered, filter to the rendered Pane's active Tab if it is a terminal — wait: preserve `docs/specs/compose.md` ("Hide the strip only when the Page has zero visible terminal Tabs"); on desktop splits where a terminal Pane and a Plan/Webview Pane are both visible, `visibleTerminalTabs` includes every visible terminal Pane on the Page.
  - **Mount/unmount invariant**:
    - Mounted whenever `visibleTerminalTabs.length > 0` — **including when focus moves to a sibling Plan, Webview, or Settings Pane** (zero unmount, zero height jump, zero PTY resize).
    - Hidden (`return null`) **only** when `visibleTerminalTabs.length === 0`.
- **Target picker & default tracking**:
  - Track the last focused visible terminal per `${hostKey}:${selectedPage.id}`. Whenever `selection.focused_tab_id` changes to a Tab in `visibleTerminalTabs`, update that Page's active compose target to that terminal Tab.
  - When focus shifts to a non-terminal visible Tab (Plan, Webview, Settings), keep the current target terminal selected and visible.
  - If the current target is no longer in `visibleTerminalTabs` (hidden in a stacked Pane, moved to another Page, or closed), automatically fall back to `visibleTerminalTabs[0]`, or hide the strip if none remain visible.
  - Expose an interactive target picker chip inside the docked `ComposeStrip` (`data-testid="grid-v2-compose-target-picker"`), opening an anchored listbox of all `visibleTerminalTabs` (showing each terminal's title, `cwd` or glyph, and active checkmark; `useOccludes("transient", open)`).
  - Drafts and sent-history are scoped per host and target (`draftKey = grid-v2:${workspace.host_id}:${targetTab.id}`), preserving unsent drafts independently across targets and hosts.
- **Pre-send revalidation**:
  - Immediately before sending (`submit` / `insert` / `enter`), read the latest live workspace snapshot via a ref/validator from `GridV2WorkspaceContext` and verify:
    1. `currentWorkspace.host_id === expectedHostId`
    2. `currentSelection.selected_page_id === expectedPageId`
    3. `currentWorkspace.tabs[targetTabId]` exists, has `page_id === expectedPageId`, and has `kind === "terminal"`
    4. `currentSelection.visible_tab_ids.includes(targetTabId)`
    5. `currentReconciledTabs[targetTabId]?.terminal?.state === "live"`
  - If any check fails (target was moved, hidden, closed, exited, or host changed), reject the send before transmitting any bytes so `ComposeStrip` preserves the unsent draft, display a clear error toast explaining why delivery was aborted, and let the picker re-derive a valid target.
- **Delivery**:
  - Maintain a lightweight per-Tab live HMXP stream registry (`app/frontend/src/components/grid/v2/grid-v2-terminal-registry.ts`, keyed by `${hostKey}:${tabId}`) populated via the delegating `GridTerminalMux` Proxy in `GridV2TabView` when `liveViews` mounts `<GridTerminal>`.
  - Deliver via the registered owner HMXP handle (`chunkPastePayloads` + `inputPaste` + `inputKey("Enter")` for `"submit"`, `inputKey("Enter")` for `"enter"`, `inputPaste` for `"insert"` — honoring the full `docs/specs/compose.md` input contract). When no live WS mux handle is attached (e.g., `/__grid-v2` mock E2E/demo harness), fall back to `sendGridV2Terminal({ tab_id, text, enter })` (`POST /api/grid/terminals/send`) after passing the exact same pre-send revalidation.
- **ComposeStrip prop extension**: Add an optional `targetPicker?: ReactNode` prop to `ComposeStripProps` in `app/frontend/src/components/compose-strip.tsx` so the Page-level docked strip renders the interactive visible-terminal picker chip cleanly inside the strip's row/header without breaking existing `ComposeStrip` consumers or tests.

### 8. Spec Updates, Memory Hydration & Verification

- **Update `docs/specs/surface-layout.md`**: Document the shared `application/x-grid-tab+json` (`{ host_id, tab_id }`) drag payload, solo grip & pill drag sources, Copy Tab ID / Copy Link unavailable-origin behavior, and unified Cancel/Terminate active-work confirmation across all UI close entry points.
- **Update `docs/specs/compose.md`**: Document the Page-level target picker chip, host+tab draft scoping, stable height across sibling non-terminal focus shifts, and exact pre-send revalidation checks.
- **Unit tests (Vitest)**:
  - `grid-v2-tab-drag.test.ts` (payload serialization, validation, live Page resolution, cross-host refusal)
  - `grid-v2-pane-header.test.tsx` (1-Tab solo vs ≥2-Tab multi-Tab header, zero duplicate title, Operator indicator, terminal cwd/usage/Find/Export, Plan bar, Webview URL, Copy Tab ID & Copy Link with/without canonical origin & after same-host move, both drag sources, Pane `+` & `⌘T`)
  - `grid-v2-close-confirm-dialog.test.tsx` (Cancel/Terminate only, session/Operator identity, every close entry point)
  - `grid-v2-page-compose.test.tsx` (visible-terminal picker, last-focused default, stable mount on Plan/Webview focus, hide at 0 terminals, per-target draft isolation, pre-send revalidation rejecting moved/closed/hidden targets)
  - Updated `grid-v2-entry.test.tsx` and `grid-v2-view-adapters.test.ts` (`context_usage` JSON & pipe parsing)
- **Playwright E2E (desktop 1280×800 & mobile 375×812)** with JSDoc `Proves:` + `Steps:` comments:
  - Solo vs multi-Tab headers (Pane Tab Bar hide/show, no title duplication, terminal cwd + usage/Find/Export, Plan bar)
  - Copy Tab ID & Copy Link (registered origin vs no-origin explanation, verified before and after a same-host move)
  - Both drag sources (solo grip and multi-Tab pill emitting `application/x-grid-tab+json`, same-host move and cross-host rejection)
  - Split focus + stable Page-level `ComposeStrip` height when clicking between terminal and sibling Plan/Webview, target picker switching between visible split terminals, hiding when 0 terminals are visible, and pre-send revalidation after target closes/moves
  - Active-work close confirmation (Cancel preserves terminal, Terminate closes it) across toolbar `×`, pill `×`, overflow menu, and `⌘W`
- **`just demo` recording** (`app/frontend/tests/demo/grid-v2-pane-shell.demo.ts`, desktop + mobile): End-to-end visual proof of solo and multi-Tab headers, both drag sources, split focus, stable compose height, target picker changes, Copy Tab ID/Link, and Cancel/Terminate close confirmation.

## Affected Memory

- `grid/ui/workspace`: (modify) document the v2 adaptive Pane Tab Bar and shared Tab Toolbar, solo grip and Tab pill drag sources (`application/x-grid-tab+json`), Copy Tab ID / Copy Link contract, `⌘T` / Pane `+` targeting, and unified active-work close modal.
- `grid/ui/terminal-input`: (modify) document terminal kind controls projected into the shell Tab Toolbar (usage, Find, Export; retirement of the terminal-only utility bar) and Page-level docked `ComposeStrip` visible-terminal target picker with pre-send revalidation.
- `grid/ui/shortcuts`: (modify) document `⌘T` focused-pane creation (with top-left fallback), `⌘W` unified active-work close, `⌘F` focused terminal Find, and Command Palette registrations for v2 Tab Toolbar actions.

## Impact

- **Primary frontend components**:
  - `app/frontend/src/components/grid/v2/grid-v2-entry.tsx` (mount Page-level compose, unified close modal, `⌘T`/`⌘W`/`⌘F` + Command Palette wiring, remove placeholder header/banner)
  - `app/frontend/src/components/grid/v2/grid-v2-stage.tsx` (render `GridV2PaneTabBar` + `GridV2TabToolbar`, Pane container width measurement, `TileDragContext` posture, stage drop target using `application/x-grid-tab+json`)
  - `app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx` (remove duplicated inner headers, project kind controls, wire `GridTerminalMux` Proxy stream registry, controlled `FindBar`, and transcript export handle)
  - New files under `app/frontend/src/components/grid/v2/`: `grid-v2-pane-tab-bar.tsx`, `grid-v2-tab-toolbar.tsx`, `grid-v2-close-confirm-dialog.tsx`, `grid-v2-page-compose.tsx`, `grid-v2-terminal-registry.ts`
  - New shared drag module: `app/frontend/src/lib/grid-v2-tab-drag.ts`
  - Targeted updates to `app/frontend/src/components/compose-strip.tsx` (optional `targetPicker` slot), `app/frontend/src/components/grid-terminal/grid-terminal.tsx` (imperative export callback/ref), `app/frontend/src/lib/grid-v2-view-adapters.ts` (`context_usage` parsing into `WindowInfo`), and `app/frontend/src/contexts/grid-v2-workspace-context.tsx` (live snapshot accessor for pre-send revalidation & active-work confirmation metadata)
- **Specs & Tests**:
  - `docs/specs/surface-layout.md`, `docs/specs/compose.md`
  - `app/frontend/tests/e2e/grid-v2-pages.spec.ts` (and/or dedicated `grid-v2-pane-shell.spec.ts`)
  - `app/frontend/tests/demo/grid-v2-pane-shell.demo.ts`
  - `app/frontend/src/test-utils/grid-v2-mock-server.ts` (ensure `POST /api/grid/terminals/send` and `context_usage` fixtures are supported for E2E & demo)
- **No backend / desktop Electron main-process changes required**: All host-scoped v2 HTTP routes (`/api/grid/tabs`, `/split`, `/move`, `/close`, `/update`, `/terminals/send`) and `canonical_url` formatting are already shipped in `SHL-202`–`SHL-206`.

## Open Questions

None — all UI contracts, drag payload schema, canonical link rules, close semantics, and scope boundaries are specified by `SHL-199`, `docs/specs/surface-layout.md`, `docs/specs/compose.md`, `docs/specs/grid-pages/index.md`, `docs/specs/grid-pages/api-v2.md`, and `docs/specs/grid-pages/mock.html`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `application/x-grid-tab+json` with `{ host_id, tab_id }` in a shared `grid-v2-tab-drag.ts` module | Explicit requirement in SHL-199 brief; existing MIME types (`application/x-window-drag`, `application/x-grid-page-reorder`) do not carry host + Tab identity. Enables independent SHL-199 / SHL-200 development. | S:95 R:85 A:95 D:95 |
| 2 | Certain | Consume server-formatted `tab.canonical_url` via `gridV2TabAddressView` / `parseCanonicalTabUrl` for Copy Link, bare `tab_<12>` for Copy Tab ID, with explicit unavailable reason when origin is absent | Explicitly required by SHL-199 and `docs/specs/grid-pages/api-v2.md` (SHL-198 formatter), superseding `mock.html` examples. | S:95 R:90 A:95 D:95 |
| 3 | Certain | Keep sidebar/drop targets/footer (`SHL-200`), Plan Operator role assignment (`SHL-192`), canonical link routing (`SHL-187`), and demo-only "Tabs per pane" toggle out of scope | Explicitly partitioned in the SHL-199 issue brief and plan structure. | S:95 R:90 A:95 D:95 |
| 4 | Certain | Render the unified active-work close confirmation via the shared `<Dialog>` primitive with Cancel and Terminate buttons only | Matches existing modal primitive (`dialog.tsx` provides `useFocusTrap` + `useOccludes("modal", true)`) and satisfies SHL-199's Cancel/Terminate-only contract across every UI close entry point. | S:90 R:85 A:90 D:90 |
| 5 | Certain | Expose an imperative export callback/handle on `<GridTerminal>` so the Tab Toolbar's Export control invokes `handleExport` for `.txt` and `.md` directly | Avoids duplicating scrollback-loading logic (`ScrollbackManager.loadAllForInspection`) while keeping `FindBar` intact and removing any terminal-only utility bar. | S:75 R:85 A:85 D:75 |
| 6 | Confident | Pane `+` opens a compact Tab-kind chooser (`Terminal`, `Webview`, `Plan`, `Settings`) targeting that Pane, while `⌘T` immediately creates a Terminal Tab in the focused Pane (falling back to top-left) | Matches `mock.html`'s `tabChoices` menu on `+` while keeping `⌘T` a fast single-chord keyboard action; both honor focused-Pane targeting with top-left fallback. | S:70 R:85 A:80 D:65 |
| 7 | Confident | Extend `ComposeStrip` with an optional `targetPicker` slot and deliver via a per-Tab HMXP stream registry with fallback to `POST /api/grid/terminals/send` after live state revalidation | Reuses the full `ComposeStrip` input contract (`docs/specs/compose.md`, per-target drafts, readline keys, sent-history recall) without breaking existing consumers, and enables full E2E/demo verification on `/__grid-v2` as well as live `gmuxd` terminals. | S:75 R:80 A:85 D:75 |
| 8 | Confident | Fold secondary Tab Toolbar controls progressively into the Overflow (`…`) menu using pane `ResizeObserver` width (`tileWidth`) and CSS container queries, and render the focused Pane cleanly on mobile viewports | Follows `mock.html` container breakpoints and `TTY_TELEMETRY_FOLD_WIDTHS` so narrow split Panes and 375px mobile viewports never clip or wrap controls. | S:70 R:80 A:80 D:70 |

8 assumptions (5 certain, 3 confident, 0 tentative, 0 unresolved).
