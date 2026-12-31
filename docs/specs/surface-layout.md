# Grid.app layout

[Workspace and Tab model](grid-pages/index.md) · [Mock](grid-pages/mock.html) · [Design study](grid-pages/design-study.html) · [SHL-155](https://linear.app/shllai/issue/SHL-155) · [SHL-186](https://linear.app/shllai/issue/SHL-186)

## One sidebar for all hosts

A separate host switcher makes the user pick a Workspace before seeing the desired Tab. Instead show a collapsible section per host with its local, latency or availability indicator and **+** for a new Page. Select a row to navigate in one action. Keep offline hosts identifiable.

A solo Page renders as one flat row. Multiple Tabs make a collapsible group. Keep the [status channels](status-pyramid.md) independent and reserve room for rename and close when hovered or keyboard-focused. The footer shows the host, Page / Tab, branch, service state, terminal count, running activity and shortcuts.

## Who owns the title and drag handle?

| Tabs in this Pane | Pane Tab Bar | Tab Toolbar |
|---|---|---|
| One | Hidden | The single header carries the drag grip, glyph, title, Operator badge, kind controls and common actions. |
| Two or more | Draggable titled pills and **+** | A second row shows the active Tab's controls. Drop the duplicate title. A terminal can show its working directory and a plan gets room for its Plan bar. |

The shell always owns [Copy Tab ID and Copy Link](grid-pages/index.md#one-canonical-address), split right or below, maximize, overflow and close. Kinds contribute only their controls, such as terminal usage, Find and Export, a URL field or plan controls. A separate inner terminal utility bar wastes rows. A single crowded tab strip would starve the URL and Plan controls of space. The number of Tabs in **each Pane** determines the header automatically.

- Drag a sidebar Tab, a pill or the solo toolbar grip onto a Page or **+** on the same host. Preserve the live Tab and focus its destination. Refuse a cross-host drop with a hint such as “Tabs stay on aws-01”.
- `⌘T` and Pane **+** use the focused Pane, falling back to top-left. Page-row **+**, CLI additions, agents and plan spawns use top-left so an unrelated focus change cannot redirect them.
- [Compose](compose.md) docks once per Page. Clicking a sibling Plan or webview keeps the strip mounted while a terminal remains visible. This avoids a height jump and an unnecessary PTY resize.

## Terminal geometry and visibility

[SHL-183](https://linear.app/shllai/issue/SHL-183) established these constraints before the shell redesign. Preserve them across Page moves, split drags and [sidebar resizing](ui-state.md).

- Canvas2D, WebGL2 and WebGPU share `syncPaneCanvasSize`. Backing size is `max(1, cols × cellWidthPx)` by `max(1, rows × cellHeightPx)`. Derive CSS dimensions by dividing each by device pixel ratio. Align top left and paint extra space with the palette background. Stretching the canvas to fill a fractional row changes line height.
- The interactive owner floors each viewport dimension divided by its CSS cell size to compute PTY geometry. Observers retain 1:1 dimensions and can scroll an oversized remote grid. Use the canvas bounding rectangle for pointer, selection and OSC 8 coordinates after scrolling.
- Every visible writable split subscribes at `high` priority so all resize immediately. A visible read-only observer uses `normal`. A hidden Tab uses `paused`. Only the focused active Tab gets keyboard, IME and active-cursor treatment.
- Editor wrappers and their frames, pending and empty states fill available height with shrinkable flex children. Center webview onboarding with auto margins inside a scrolling container so short splits retain access to the top.
