---
type: memory
description: "GridSidebar workspace and Tab rows, unread state, resize persistence, keyboard access, embedded-view shielding and Plans panel."
---
# Sidebar and status rows

**Domain**: grid/ui

## Selection and row signals

`app/frontend/src/components/grid/grid-sidebar.tsx` renders `GridWorkspaceRow` and `GridTabRow`. The sidebar adapter translates Grid state for the shared `StatusDot` and PR components. The Tab row subscribes to `useWindowUnread(workspace.slug, tab.id)` and resolves unread with the active state. The left agent glyph and right unread slot can coexist. Selecting a row marks its output read without completing any worker.

Rows use full-width hit areas with extra height on coarse pointers. Render at most two inline tags from the workspace tag styles plus an overflow count. On hover and keyboard focus the row reserves right-hand space for actions and hides the competing surface count. Editing disables drag reorder. The Tab ID in `data-grid-tab-drop` carries the stable drop target through rerenders.

`GridSidebarPlans` mounts `PlansSection` when the plans section is visible and session context exists. This panel combines discovered and bound projects. Its Needs You total aggregates configured, error-free rows. Fine-pointer flyouts expose the workspace binding, progress and actions. See [Plan navigation](/grid/ui/plans.md).

## Width and interaction

`ChromeContext` separates preferred width from the rendered width. The bounds in `lib/viewer-prefs.ts` and `app/desktop/src/prefs.ts` agree on 160–480 px with a default of 220 px. The effective upper bound is `max(160, min(480, floor(0.45 × viewportWidth)))`. A passive shrink never overwrites a wider saved preference.

`hooks/use-sidebar-resize.tsx` handles the primary button, tracks pointer movement and saves after a genuine drag. The transient occlusion signal and pointer shielding keep iframes, desktop guests and terminals from intercepting the drag. Double-click resets. The separator exposes the effective bounds and current value to assistive technology.

| Input | Effect |
|---|---|
| Left / Right | Adjust by 16 px, or 48 px with Shift |
| Home / End | Minimum or current cap |
| Enter / 0 | Reset to default within bounds |
| Palette Widen / Narrow / Reset | Adjust by 40 px or restore the default. Widen opens a closed sidebar. |

`grid-ui-craft.spec.ts` and `grid-sidebar.spec.ts` exercise the workspace sidebar. The resize hook also serves Host and Plan views. When debugging a split resize check [visible terminal priority](/grid/ui/terminal-input.md) before changing keyboard focus.
