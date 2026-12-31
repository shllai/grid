---
type: memory
description: "Platform-specific Grid chord resolution, v2 Page/Pane/Tab creation and close shortcuts, dialog and editor focus, command palette integration and terminal input dispatch."
---
# Keyboard shortcuts and focus

**Domain**: grid/ui

## Resolving a key

`app/frontend/src/lib/grid-chords.ts` translates binding IDs to workspace actions. `matchGridChord` uses the effective bindings from `lib/keybindings`, including stored overrides, shell mode and platform. It can accept injected bindings for tests. Preserve the binding ID when changing a label so user overrides still resolve.

1. In GUI keyboard capture only the effective `gui-capture-toggle` releases capture. Other keys pass to the guest.
2. An open dialog (`isModalOpen()` or `pendingCloseConfirmation !== null`) suppresses workspace matching. Input suppression filters bindings using `ignoreInputs` via `shouldSuppressChord`.
3. A matched action maps to Page/Pane/Tab navigation, maximize, close, creation, or sidebar commands. Unmodified `Escape` restores a maximized Pane. The question-mark shortcut opens help outside text entry.

`GridV2ShellEntry` (`app/frontend/src/components/grid/v2/grid-v2-entry.tsx`) installs a capture-phase `keydown` listener and dispatches actions against `GridV2WorkspaceContext`:

- `create-window` (`⌘T` / `Shift+Ctrl+T` in shell) creates a Terminal Tab in the selected Page's focused Pane (`createFocusedTab`), falling back to the top-left Pane when focus is unset or creating a solo Page when no Pages exist. Pane `+` targets its Pane directly with a 4-kind chooser (`Terminal`, `Webview`, `Plan`, `Settings`).
- `kill-window` (`⌘W` / `Shift+Ctrl+W` in shell) and `grid-terminate-surface` invoke `ctx.closeTab(focusedTab.id)`, opening `<GridV2CloseConfirmDialog>` when active work is present. See [workspace close handling](/grid/ui/workspace.md).
- `terminal-find` (`⌘F` / `Shift+Ctrl+F`) opens Find on a focused `terminal` Tab and dispatches `TERMINAL_FIND_OPEN_EVENT`.
- `window-prev` and `window-next` cycle Pages in `workspace.page_order` (`ctx.selectPage`).
- `grid-focus-prev-stack` and `grid-focus-next-stack` cycle visible split Tabs on the active Page (`getAdjacentVisibleTabId`).
- `grid-prev-surface` and `grid-next-surface` cycle stacked Tabs inside the active Pane (`getAdjacentTabInPane`).
- `grid-toggle-maximize` toggles Pane maximize (`ctx.toggleMaximizeTab`), and `Escape` clears `maximizedTabId`.

## Input ownership

A visible split can own terminal resizing while a sibling Pane has keyboard focus. The terminal keyboard and IME handlers reserve global chords for the shell (`shouldRefuseTerminalChord`, `isHostCycleChord`). [Terminal input](/grid/ui/terminal-input.md) also covers selection, paste, clipboard, Find, and Page-level `ComposeStrip` routing.

Global palette actions live in `hooks/use-global-palette-actions.ts` (Command Palette prefixes are `Pin:`, `View:`, and `Tab:`; the `StatusBar` cron chip is display-only) (`261231-zt4b-https-tab-links-handoff-cleanup`). Command Palette paste-jump (`lib/palette/tab-link.ts`) resolves pasted canonical `https://<fqdn>[:port]/tab_<12>` URLs strictly against registered hosts and bare `tab_<12>` against unambiguous host context without active-host inference on HTTPS URLs. `GridV2ShellEntry` registers route-scoped v2 Page, Tab Toolbar, and Operator actions into `PaletteActionsContext` via `useRegisterOptionalPaletteActions`: `New Tab`, `Split Right`, `Split Below`, `Maximize / Restore Pane`, `Copy Tab ID`, `Copy Link`, `Find in Terminal`, `Export Terminal (.txt)`, `Export Terminal (.md)`, `Focus Next Pane`, `Focus Previous Pane`, `Close Tab`, `Operator: Assign Focused Tab as Host Operator`, `Operator: Clear Host Operator`, `Operator: Focus Host Operator`, and per-bound-plan `Operator: Assign Focused Tab as Plan Operator (<planKey>)` / `Operator: Clear Plan Operator (<planKey>)` (`261231-lxsu-role-based-operators-headless-chores`). Settings destinations use `lib/settings-address.ts`. For key conflicts check `lib/grid-chords.test.ts`, the effective overrides and whether the active view has a modal, editable element or keyboard-capturing guest.
