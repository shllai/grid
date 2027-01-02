# Workspace, Page and Tab

[Grid Pages](https://linear.app/shllai/project/grid-pages-960a9fcf1722) (active in schema v3 / API v2) · [API v2 contract](api-v2.md) · [SHL-150](https://linear.app/shllai/issue/SHL-150) · [SHL-185](https://linear.app/shllai/issue/SHL-185) · [SHL-187](https://linear.app/shllai/issue/SHL-187) · [SHL-188](https://linear.app/shllai/issue/SHL-188) · [SHL-202](https://linear.app/shllai/issue/SHL-202) · [SHL-206](https://linear.app/shllai/issue/SHL-206)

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

## Public IDs

For Grid Pages, [SHL-198](https://linear.app/shllai/issue/SHL-198) defines a type prefix followed by **12 random lowercase Crockford Base32 characters**. Use the alphabet `0123456789abcdefghjkmnpqrstvwxyz`. The suffix carries 60 random bits and encodes neither time nor position.

| Entity | Example | What it identifies |
|---|---|---|
| Host | `host_y8m4k2qx7n3p` | The durable server identity, independent of its display name and network address |
| Page | `pg_3mx8k4qp9w2d` | A layout on that host |
| Tab | `tab_7kf3m9x2qp4d` | A single view, also used by CLI, MCP and Operator bindings |

Generate IDs once with a secure uniform random source (`crypto/rand`, exact 5-bit indexing into the 32-character alphabet with zero modulo bias). Enforce uniqueness at insertion through the transactional reservation boundary (`gridv2.IDReserver` / `gridv2.AllocateID`), retry collisions, and keep retired IDs durably unavailable for reuse. A stale link must never open a different Tab. Preserve IDs across server restarts and layout changes. Pane identifiers (`pane_<ULID>`) stay strictly internal to layout trees and are never public user, agent, CLI, or MCP addresses. Engine and terminal identifiers stay private to the server.

## One canonical address

Share a Tab by combining its host's registered HTTPS origin with its complete Tab ID in a single path segment. The `tab_` prefix identifies the route. One shared canonical formatter (`gridv2.FormatTabAddress`, run on the server and returned to clients as `canonical_url`) produces these values for **Copy Tab ID** and **Copy Link**.

```text
tab_7kf3m9x2qp4d
https://grid.example.org/tab_7kf3m9x2qp4d
```

Use `https://<fqdn>[:port]/tab_<id>` with a valid lowercase fully qualified DNS domain name and any nondefault port (omitting default `:443`). For Tailscale use the full machine name under the tailnet's DNS domain. For non-Tailscale deployments, configure an explicit `canonical_origin` in `~/.config/grid/config.yaml` (or via `POST /api/settings`). Precedence is: explicit `canonical_origin` override > ready embedded Tailscale (`tsnet`) > none (ID-only); removing `canonical_origin` returns to Tailscale discovery, and invalid explicit configuration fails visibly. The host serves the link directly using one trusted origin across `/api/health`, `grid whoami`, `state.db`, Tab URLs, handoff, resolution, and live UI refresh without inferring trust from request headers or public release-notes domains. No central redirect service, relay, extra path prefix, IP literal, short hostname, or local alias is allowed. Local aliases can differ between devices. If a host has no registered HTTPS origin, omit `canonical_url`, expose only the bare Tab ID, keep **Copy Tab ID** available, and explain why **Copy Link** is unavailable. See [API v2 contract](api-v2.md) and the shared fixtures under `configs/fixtures/grid-v2/`.

A Tab ID is unique within its host. A bare ID requires an unambiguous [host selection](../api.md#resolve-one-host-before-acting). For an HTTPS link, resolve the exact registered origin and Tab ID together. Preserve the previous host's layout and focus the Tab on its current Page and Pane. The URL survives a rename, split, same-host move or `gridd` restart. Report an unknown origin, offline host or missing Tab without substituting the active host, a similar name or a reused terminal slot.

### Opening a link

1. **Inside Grid.app**, resolve the canonical URL directly. An arbitrary website with a matching path gets no Grid privileges. Users can also paste a canonical link via **Open link in Grid** in **Command Palette (`Cmd+K`)** or the desktop **Hosts → Open Link in Grid…** menu (never promoted as a startup hero button on Welcome).
2. **In a browser** with a route to the host, `gridd` serves a small HTML page with **Open in Grid** and **Download Grid**. Keep both actions available if automatic launch is blocked or declined. A headless host needs no desktop bundle. When only Grid has a [tailnet connection](../hosts.md#local-access-and-tailscale), paste the same HTTPS URL into Grid.app to open it.
3. **At app launch**, the button passes the percent-encoded HTTPS link to the existing Electron handler. For the example above, the handoff is `grid://open?url=https%3A%2F%2Fgrid.example.org%2Ftab_7kf3m9x2qp4d`. Build it from the trusted origin and validated Tab ID. Reject arbitrary redirect targets. Grid.app revalidates the URL, resolves the registered host and applies normal authentication and authorization.

Only the HTTPS URL is shared. The `grid://` scheme launches the app. The private `grid-app://ui/` origin loads the packaged renderer. Retire old `/<server>/<window>` navigation, Boards and Quake drawer.

[SHL-161](https://linear.app/shllai/issue/SHL-161) records the decision. [SHL-199](https://linear.app/shllai/issue/SHL-199) covers the copy actions and [SHL-187](https://linear.app/shllai/issue/SHL-187) covers routing and browser handoff.

## What closes?

| Kind | One Tab represents | Explicit close |
|---|---|---|
| `terminal` | Exactly one terminal. To see two terminals side by side, split two Tabs. | Terminate that session, including its shell or agent. For active work name the target and offer **Cancel** or **Terminate**. Keep siblings and the engine alive. |
| `webview` | One URL. Stack multiple URLs using the Pane Tab Bar, eliminating a second nested strip. | Remove that view. |
| `plan` | One view of `project_ref`. Multiple Tabs can show the same project with independent pan, zoom and filters. | Remove only this view. Even the last close leaves the binding, scheduler and Plan Operator intact. |
| `settings` | Legacy persisted settings Tab (no new `kind: settings` rows are written to `state.db`; Settings now opens as an ephemeral client-local shell tab). | Close the view cleanly. Keep one settings implementation (`SettingsSurface`). |

## Ephemeral client-local shell tabs

Shell-owned onboarding, settings, host inspection/restore, and per-host connection recovery live inside the unified workspace stage as **ephemeral client-local shell tabs** (`client:` IDs, strictly in viewer memory — never written to `state.db` or `localStorage`, never assigned `tab_<12>`, and never issuing `POST /api/grid/*` mutations). The separate `/` `HostOverviewPage` route (closing [SHL-159](https://linear.app/shllai/issue/SHL-159)), the full-window offline blocker (`BundledHostStatus`), and the modal `SettingsDialog` overlay are retired; `/` routes directly into the unified workspace shell.

| Client tab (`client:`) | Purpose | Close / yield behavior |
|---|---|---|
| `Welcome` (`client:welcome`) | Startup & onboarding inside the live shell: State A (non-blocking local `gridd` auto-start progress & retry), State B (0 hosts: copyable `shll install gridd` + Add/Link remote host, with zero daemon jargon and no `Open link in Grid` hero CTA), State C (connected 0-Page Get Started cards & shortcuts). | Close anytime; State C auto-yields when a persisted Tab is created. |
| `Settings` (`client:settings`) | Single registry-driven `SettingsSurface` inline (`mode="tab"`, zero `role="dialog"` / focus trap / modal occlusion) with a header **Host** scope picker for host-scoped sections (`General`, `Agents`, `All`), bidirectional `?settings=` deep-link sync, and full offline functionality for app-scoped sections (`Hosts`, `Appearance`, `Shortcuts`, including `localDaemon.autoStart`). | Close anytime; supports client-only split beside a live Terminal with zero `state.db` writes. |
| `<host> · Host` (`client:host-overview:<hostKey>`) | Per-host overview & bulk post-reboot Restore: Post-Reboot Restore card (grouped by Page, checkboxes, `cwd`, `Resume <agent>` / `Fresh shell` badge, agent-resume toggle, `POST /api/grid/tabs/respawn-batch` with inline partial-failure reporting), Host Health (`SystemCard` + `HostMetrics`), Listening Services (1-click `/proxy/:port/` Webview Tab), and `hop` Repos (filter, Scan preview, Clone & new, `+ New Page`). Drops redundant Pages/Plans grids. | Close anytime; opening issues zero `POST /api/grid/*` mutations. |
| Per-host Recovery (`client:host-recovery:<hostKey>`) | Non-blocking per-host diagnostics strictly inside the stage (`auth_required`, `id_conflict`, `cert_error`, `version_incompatible`, `disconnected`, local server controls) while the sidebar keeps all healthy alternate hosts interactive. | Auto-closes when the host recovers or closes manually. |

**Example.** Assign Review as Plan Operator, copy its link and drag it from Release onto Notes. Only layout changes. The link, `operator_tab_id`, engine terminal and running child stay the same. Switch to MacBook, quit Grid.app or restart `gridd` and the terminal survives. Explicitly terminate Review and the server must reconcile the interrupted claims and role. Logs keeps running. A closed terminal has no detached twin and its disappearance proves nothing about task success.

## Interactive references

Download or open these standalone HTML files locally. Both use scripted data. The **Tabs per pane** switch demonstrates the two header states. It is a mock control only.

- [Grid.app mock](mock.html) is the primary visual reference for hierarchy, agent rows, solo drag grip, toolbar and multi-host sidebar. Try moving a Tab to another Page, then toward another host.
- [Grid Pages design study](design-study.html) explores the host boundary, routing and Plan interactions. Try the DAG and List, the Inspector's blocking and related links, and the completion guard.

For differences between prototypes follow the [adopted shell refinements](https://linear.app/shllai/issue/SHL-186#comment-a1bac74f-da80-45df-bbf5-a73ec787f1e6) and [Plan refinements](https://linear.app/shllai/issue/SHL-191#comment-ad43d326-6c2d-4dfd-b536-d2378dee5daf).
