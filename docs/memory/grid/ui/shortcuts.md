---
type: memory
description: "Platform-specific Grid chord resolution, GUI capture, dialog and editor focus, command palette integration and terminal input dispatch."
---
# Keyboard shortcuts and focus

**Domain**: grid/ui

## Resolving a key

`app/frontend/src/lib/grid-chords.ts` translates existing binding IDs to workspace actions. `matchGridChord` uses the effective bindings from `lib/keybindings`, including stored overrides, shell mode and platform. It can accept injected bindings for tests. Preserve the binding ID when changing a label so user overrides still resolve.

1. In GUI keyboard capture only the effective `gui-capture-toggle` releases capture. Other keys pass to the guest.
2. An open dialog suppresses workspace matching. Input suppression filters bindings using `ignoreInputs`.
3. A matched action maps to workspace navigation, stack or surface selection, maximize, close, creation or sidebar commands. Unmodified Escape can restore a maximized view. The question-mark shortcut opens help outside text entry.

`GridWorkspacePage` installs a capture-phase listener and dispatches actions against the current workspace. `window-prev` and `window-next` move between Tabs. `grid-prev-surface` and `grid-next-surface` cycle inside a stack. `kill-window` maps to smart surface close and `grid-terminate-surface` requests termination. See [close handling](/grid/ui/workspace.md).

## Input ownership

A visible split can own terminal resizing while a sibling has keyboard focus. The terminal keyboard and IME handlers reserve global chords for the shell. [Terminal input](/grid/ui/terminal-input.md) also covers selection, paste, clipboard and Find routing. The mobile stack bar uses the active terminal registry for input.

Global palette actions live in `hooks/use-global-palette-actions.ts`. Route-specific actions register the current targets, so a Plan action can change the selected project and a workspace action can target an active Tab. Settings destinations use `lib/settings-address.ts`. For key conflicts check `lib/grid-chords.test.ts`, the effective overrides and whether the active view has a modal, editable element or keyboard-capturing guest.
