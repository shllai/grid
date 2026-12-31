# Workspace, Page and Tab

[Grid Pages](https://linear.app/shllai/project/grid-pages-960a9fcf1722) design target · [SHL-150](https://linear.app/shllai/issue/SHL-150) · [SHL-185](https://linear.app/shllai/issue/SHL-185) · [SHL-187](https://linear.app/shllai/issue/SHL-187) · [SHL-188](https://linear.app/shllai/issue/SHL-188)

## One Workspace per host

A Workspace answers **where the work runs**. A Page answers **what to see together**. A Tab answers **which thing to act on**.

```text
Grid.app sidebar                          Selected Page on aws-01
▾ aws-01     (host = Workspace)            ┌─────────────────┬─────────────────┐
  ▾ Release  (Page)                       │ Pane A          │ Pane B          │
      Review (terminal Tab)               │ Review | Logs   │ Rollout         │
      Logs   (terminal Tab)               │                 │                 │
      Rollout (plan Tab)                  │ terminal        │ plan DAG        │
    Notes    (solo Page)                  └─────────────────┴─────────────────┘
▸ MacBook    (another Workspace)
```

| Concept | Lifetime and ownership | Alternative considered |
|---|---|---|
| Workspace | One per stable host. Its `gridd` stores all Pages, layouts and Tab references. A server restart keeps the host identity. | Many workspaces per server duplicated a grouping boundary and complicated terminal moves between engines. Pages provide the grouping. |
| Page (`pg_`) | Owns a layout on one host. Creating a standalone Tab creates a solo Page. Adding Tabs makes it a collapsible group. | A separate Group entity and mixed-host layouts would require coordinating multiple stores to perform one move. |
| Pane | A split layout box showing one selected Tab from its ordered Tabs. No user or agent address. | Exposing Stack or Pane IDs would tie commands and links to a layout that changes during a drag. |
| Tab (`tab_`) | The single public unit for a view, sends, CLI/MCP operations and role bindings. | Separate Surface, Resource and Stack identities made the user choose which layer to address or close. Remove them and `CloseDetach`. |

The sidebar exposes all registered hosts together. Selecting a Tab under another host navigates directly to its Workspace and preserves the previous layout. Putting both hosts in the tree does not mix their Pages. Cross-host live moves would have to transfer a process, filesystem context and authority. Refuse them in v1. See [shell behavior](../surface-layout.md).

## One canonical address

A Tab ID is stable and unique **within its host**. The portable address combines the registered HTTPS origin and the ID. For example, a reviewer can paste `https://aws-01.example.org/_grid/tab_01J9A` into Linear (ID shortened here). A CLI caller can supply a bare `tab_…` using the [host selection rules](../api.md). A Tab title, sidebar index, Page name, Pane position and private `(mux_id, terminal_id)` are all unsuitable addresses.

1. Recognize the reserved `/_grid/` path on a registered origin. Resolve the host and Tab together. An arbitrary website containing the path gains no Grid privileges.
2. Navigate to the Tab's **current** Page and Pane. A headless host must resolve the link without serving the desktop bundle. The same address works after a rename, split or move.
3. Report an unavailable host or missing Tab. Never substitute a similarly named target, a reused terminal slot or the current host.

HTTPS keeps a single clickable form for Linear, desktop, browsers and future mobile clients. Maintaining a public `grid://` scheme alongside it would split link handling. The packaged renderer's private `grid-app://ui/` origin is a separate implementation detail. Retire the old `/<server>/<window>` navigation, Boards and Quake drawer. See [SHL-161](https://linear.app/shllai/issue/SHL-161) and [SHL-187](https://linear.app/shllai/issue/SHL-187).

## What closes?

| Kind | One Tab represents | Explicit close |
|---|---|---|
| `terminal` | Exactly one terminal. To see two terminals side by side, split two Tabs. | Terminate that session, including its shell or agent. For active work name the target and offer **Cancel** or **Terminate**. Keep siblings and the engine alive. |
| `webview` | One URL. Stack multiple URLs using the Pane Tab Bar, eliminating a second nested strip. | Remove that view. |
| `plan` | One view of `project_ref`. Multiple Tabs can show the same project with independent pan, zoom and filters. | Remove only this view. Even the last close leaves the binding, scheduler and Plan Operator intact. |
| `settings` | Grid's existing registry-driven settings in a normal Tab. | Close the view. Keep one settings implementation. |

A per-host overview Tab remains an onboarding option ([SHL-159](https://linear.app/shllai/issue/SHL-159)). Its placement is open.

**Example.** Assign Review as Plan Operator, copy its link and drag it from Release onto Notes. Only layout changes. The link, `operator_tab_id`, engine terminal and running child stay the same. Switch to MacBook, quit Grid.app or restart `gridd` and the terminal survives. Explicitly terminate Review and the server must reconcile the interrupted claims and role. Logs keeps running. A closed terminal has no detached twin and its disappearance proves nothing about task success.

## Interactive references

Download or open these standalone HTML files locally. Both use scripted data. The **Tabs per pane** switch demonstrates the two header states. It is a mock control only.

- [Grid.app mock](mock.html) is the primary visual reference for hierarchy, agent rows, solo drag grip, toolbar and multi-host sidebar. Try moving a Tab to another Page, then toward another host.
- [Grid Pages design study](design-study.html) explores the host boundary, routing and Plan interactions. Try the DAG and List, the Inspector's blocking and related links, and the completion guard.

For differences between prototypes follow the [adopted shell refinements](https://linear.app/shllai/issue/SHL-186#comment-a1bac74f-da80-45df-bbf5-a73ec787f1e6) and [Plan refinements](https://linear.app/shllai/issue/SHL-191#comment-ad43d326-6c2d-4dfd-b536-d2378dee5daf).
