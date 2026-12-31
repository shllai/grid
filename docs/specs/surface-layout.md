# Grid.app layout

[Workspace and Tab model](grid-pages/index.md) · [Mock](grid-pages/mock.html) · [Design study](grid-pages/design-study.html) · [SHL-155](https://linear.app/shllai/issue/SHL-155) · [SHL-186](https://linear.app/shllai/issue/SHL-186)

## One sidebar for all hosts

A separate host switcher makes the user pick a Workspace before seeing the desired Tab. Instead show a collapsible Workspace section per registered host (with a top-level collapse-all / expand-all toggle), showing its local/remote icon, `Local` (loopback) or measured RTT `<N> ms` indicator, or explicit unavailable state (`Offline`, `Disconnected`, `Auth required`, `Cert error`, `Incompatible`), and **+** for a new solo Page on that host. Select any Page or Tab row to navigate and switch hosts in one action while preserving the outgoing host's layout and selection. Keep unavailable hosts identifiable with disabled **+** and never redirect an action to a different host.

A solo Page renders as one flat Tab row. Multiple Tabs make a collapsible group with indented child rows when expanded. Keep the [status channels](status-pyramid.md) independent (`current` vs `lit`, CLI/kind glyph, lower-right execution badge, inline linked PR chip, Operator headset, right-aligned host-scoped unread pip) and reserve room on hover and keyboard focus for accessible row actions (top-left **+**, inline rename with drag disabled while editing, keyboard `Move to Page` / `New Page`, `Copy Tab ID` / `Copy Link`, and common shell `Close`).

The footer (`GridV2Footer`) displays live host-scoped context: active **host** (with host-picker popover), **Page / Tab**, focused terminal **branch**, **gridd** health (zero private engine or terminal IDs), **terminal count**, **activity** summary (with jump popover), and keyboard **shortcuts** modal. Desktop renders the footer as full-width attached frame chrome below the stage; mobile (`< 640px`) renders a compact single-row footer (`host · Page / Tab · activity`) with zero horizontal overflow.

## Who owns the title and drag handle?

| Tabs in this Pane | Pane Tab Bar | Tab Toolbar |
|---|---|---|
| One | Hidden | The single header carries the drag grip, glyph, title, Operator badge, kind controls and common actions. |
| Two or more | Draggable titled pills and **+** | A second row shows the active Tab's controls. Drop the duplicate title. A terminal can show its working directory and a plan gets room for its Plan bar. |

The shell always owns [Copy Tab ID and Copy Link](grid-pages/index.md#one-canonical-address), split right or below, maximize, overflow, close, and role-based Operator assignment/handoff controls. Role badges distinguish **Plan Operator** (`Plan OP`), **Host Operator** (`Host OP`), and combined (`Host + Plan OP`) across the Sidebar, Pane Tab Bar, Tab Toolbar, and active-work Close Confirmation dialog. Terminal Tabs can be assigned, taken over, or cleared from the **Tab Toolbar** (Operator badge/menu and Overflow), the **Plan Tab Toolbar** (active Operator pill/menu), and **Command Palette (`Cmd+K`)**; assigning a role already held by another Tab opens the **Operator Handoff Dialog** confirming the prior Tab is demoted without being killed and surfacing an optional handoff note. **Copy Tab ID** copies the bare `tab_<12>` ID. **Copy Link** copies only the server-formatted `canonical_url` (`https://<fqdn>[:port]/tab_<12>`, never a local alias, short hostname, `grid://` scheme, or extra path prefix); when a host has no registered HTTPS FQDN origin, Copy Tab ID stays available while Copy Link is disabled with an explicit explanation (`Copy Link requires a registered HTTPS FQDN origin on this host; Copy Tab ID is still available.`). Both values stay identical after a same-host Page move. Kinds contribute only their controls, such as terminal usage, Find and Export, a URL field or plan controls. A separate inner terminal utility bar wastes rows. A single crowded tab strip would starve the URL and Plan controls of space. The number of Tabs in **each Pane** determines the header automatically.

- Drag a sidebar Tab, a Pane Tab Bar pill, or the solo Tab Toolbar grip (`⋮⋮` + glyph + title) using `application/x-grid-tab+json` (`{ host_id, tab_id }`, excluding the pill's inline `×` close button from drag initiation) onto another Page row, child Tab row, Pane, or **+** on the same host. Drop handling resolves the source Tab's current Page from live host state and validates `host_id` before moving, preserving the `tab_<12>` ID, live process, and Operator binding, and focusing the destination. Refuse any cross-host dragover or drop with `"Tabs stay on <host>"` and zero move requests.
- `⌘T` and Pane **+** use the focused Pane, falling back to top-left. Page-row **+**, CLI additions, agents and plan spawns use top-left so an unrelated focus change cannot redirect them.
- Every UI close entry point (solo toolbar `×`, pill `×`, overflow `Close Tab`, `⌘W`, Command Palette, sidebar close) shares a single active-work confirmation modal identifying the affected session(s) and Operator role (if bound) and offering **Cancel** or **Terminate** only. Idle terminals and non-terminal Tabs close immediately without prompting.
- [Compose](compose.md) docks once per Page. Clicking a sibling Plan or webview keeps the strip mounted while a terminal remains visible. This avoids a height jump and an unnecessary PTY resize.

## Terminal geometry and visibility

[SHL-183](https://linear.app/shllai/issue/SHL-183) established these constraints before the shell redesign. Preserve them across Page moves, split drags and [sidebar resizing](ui-state.md).

- Canvas2D, WebGL2 and WebGPU share `syncPaneCanvasSize`. Backing size is `max(1, cols × cellWidthPx)` by `max(1, rows × cellHeightPx)`. Derive CSS dimensions by dividing each by device pixel ratio. Align top left and paint extra space with the palette background. Stretching the canvas to fill a fractional row changes line height.
- The interactive owner floors each viewport dimension divided by its CSS cell size to compute PTY geometry. Observers retain 1:1 dimensions and can scroll an oversized remote grid. Use the canvas bounding rectangle for pointer, selection and OSC 8 coordinates after scrolling.
- Every visible writable split subscribes at `high` priority so all resize immediately. A visible read-only observer uses `normal`. A hidden Tab uses `paused`. Only the focused active Tab gets keyboard, IME and active-cursor treatment.
- Editor wrappers and their frames, pending and empty states fill available height with shrinkable flex children. Center webview onboarding with auto margins inside a scrolling container so short splits retain access to the top.
