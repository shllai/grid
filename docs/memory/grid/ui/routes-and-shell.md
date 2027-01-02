---
type: memory
description: "TanStack route vocabulary, unified / workspace shell, canonical /tab_<12> routing, ephemeral client-local shell tabs, host-scoped HTTP/WS routing, API v2 negotiation and non-blocking recovery."
---
# Routes and shell

**Domain**: grid/ui

## Page names and route boundaries

`app/frontend/src/router.tsx` nests the pages under `appLayoutRoute`. The route tree describes the implemented workspace, Tab and surface layout. The Page model in the Grid Pages specs has a separate implementation sequence.

| Spoken name | Path | Component |
|---|---|---|
| Grid (unified shell) | `/`, `/$tab` (exact `^/tab_[0-9a-hjkmnp-tv-z]{12}$`), `/workspace`, `/workspace/$workspace`, `/workspace/$workspace/$tab` | `GridV2ShellEntry` |
| Plan | `/plan/$id` | `PlanPage` |
| Not Found | unmatched path | `NotFoundPage` inside the layout below the persistent top bar |

The `/grid` variants redirect to `/workspace*` with history replacement and preserve the query and fragment. `/` routes directly into `GridV2ShellEntry` (retiring the separate `HostOverviewPage` route and closing SHL-159). The `/$tab` route renders `GridV2ShellEntry` (`initialTabId`) only when `isValidTabId` and `isCanonicalTabPath` pass; invalid Tab paths (`/tab_short`, `/tab_<12>/extra`, `/_grid/tab_<12>`), `/<server>/<window>`, `/board/*`, and other unmatched paths render `NotFoundPage` inside `AppLayout`. `/__controls`, `/__grid-terminal`, and `/__grid-v2` (`GridV2HarnessPage`) exist only in development builds. `useTopBarMode` resolves the deepest active page (treating `/` and `/tab_<12>` as workspace mode and Not Found as host mode without leaking unmatched parameters). `useOptionalRegisterTopBarSlot` in `top-bar-slot-context.tsx` registers the TopBar slot when `TopBarSlotProvider` is present and degrades to a no-op outside it.

`Shell` owns the desktop stage, including the sidebar, content and bottom bar, with pure-Grid navigation (`TopBar` renders `Workspace: <name>` or `Plan: <name>`, with no Quake drawer, Board switcher, or legacy server/window controls). The full-width status bar sits outside the inset stage. The sidebar has a separate mobile presentation.

### Ephemeral client-local shell tabs (`ClientTabsContext`)

`app/frontend/src/contexts/client-tabs-context.tsx` (`ClientTabsContext`) and `app/frontend/src/components/grid/v2/grid-v2-client-tab-pane.tsx` mount four ephemeral viewer-owned shell tabs strictly in client memory (`client:` IDs — never `tab_<12>`, never written to `state.db` or `localStorage`, zero `POST /api/grid/*` mutations, with optional client-only `splitBeside` next to a live host pane):

- **`WelcomeTab`** (`client:welcome`, `components/client-tabs/welcome-tab.tsx`): State A (non-blocking local `gridd` auto-start progress & failure retry), State B (0 hosts: copyable `shll install gridd` + Add/Link remote host, zero daemon jargon, zero `Open link in Grid` hero CTA), State C (connected 0-Page Get Started cards + shortcuts that auto-yield on Tab creation).
- **`SettingsTab`** (`client:settings`, `components/client-tabs/settings-tab.tsx`): Single inline `SettingsSurface` (`mode="tab"`, retiring `SettingsDialog`) with a header Host scope picker, bidirectional `?settings=` deep-link sync across all routes, and full offline support for app-scoped sections.
- **`HostOverviewTab`** (`client:host-overview:<hostKey>`, `components/client-tabs/host-overview-tab.tsx`): `<host> · Host` with Post-Reboot Restore card (`POST /api/grid/tabs/respawn-batch`), Host Health (`SystemCard` + `HostMetrics`), Listening Services (1-click `/proxy/:port/` Webview Tab), and `hop` Repos (filter, Scan preview, Clone & new, `+ New Page`), dropping redundant Pages/Plans grids.
- **`HostRecoveryTab`** (`client:host-recovery:<hostKey>`, `components/client-tabs/host-recovery-tab.tsx`): Non-blocking per-host recovery inside the stage (`auth_required`, `id_conflict`, `cert_error`, `version_incompatible`, `disconnected`, local server controls), replacing the retired full-window `BundledHostStatus` blocker while keeping all alternate hosts interactive in `GridV2Sidebar`.

Persisted `TabKind` stays closed at `"terminal" | "webview" | "plan" | "settings"` matching schema v3's SQLite `tabs.kind CHECK` constraint (`app/backend/internal/gridpages/schema.go`) and `docs/specs/grid-pages/api-v2.md`; no new `kind: settings` rows are created, while legacy persisted `kind: settings` Tabs remain renderable and closable. See [sidebar dimensions](/grid/ui/sidebar.md), [workspace state](/grid/ui/workspace.md), [Settings and viewer preferences](/grid/ui/settings.md), and [Plan views](/grid/ui/plans.md).

### In-app Tab link handling

`app/frontend/src/lib/tab-ref.ts`, `lib/terminal-links.ts`, `lib/palette/tab-link.ts`, and `app/frontend/src/app.tsx` classify canonical `https://<fqdn>[:port]/tab_<12>` URLs and bare `tab_<12>` references (with unambiguous host context). Canonical HTTPS URLs match origins strictly against registered hosts without inferring the target from the active host, surface visible errors on unregistered origins without fallback, leave external `/tab_<12>` sites alone to open externally, and never expose `grid://` as a shareable link. `lib/shell.ts` exposes `onShellDeepLinkError` so rejected `grid://open` or unregistered-origin Electron handoffs render visible diagnostics in the renderer.

### Grid Pages footer

`GridV2Footer` (`app/frontend/src/components/grid/v2/grid-v2-footer.tsx`) renders live host-scoped status across seven segments: active host (status dot + host-switcher popover), `Page / Tab` titles with kind icons, focused terminal git branch (when present), `gridd` health (zero private engine or terminal IDs), active host terminal Tab count, live activity summary (`<N> waiting`, `<N> running`, or `Local`/`Idle` with a jump popover), and a keyboard shortcuts modal trigger. On desktop (`>= 640px`), `GridV2Footer` mounts in `<Shell statusBarChildren>` as full-width attached frame chrome; on mobile (`< 640px`), a compact single-row footer (`host · Page / Tab · activity`) renders at the bottom of the content column with zero horizontal overflow.

## Host binding

`lib/host-connection.ts` exposes a React external store through `useHostConnection`. In viewer mode, root-relative HTTP requests use the page origin. In packaged mode `bootstrapBundledHostConnection` reads the desktop view binding and `connectToBoundHost` checks `/api/health`. The configured host key, durable server identity and effective connection origin have separate fields. An SSH tunnel can change the origin without changing the registered host.

- `hostFetch` and `buildHostRequestInit` apply API negotiation (`X-Grid-Api-Version: 2`) and restrict credentials to the intended origin. An incompatible version or HTTP 426 blocks further incompatible writes.
- `resolveHostHttpUrl` and `resolveHostWsUrl` route server resources and streams from the packaged UI. A relative path on `grid-app://ui/` by itself would address an app asset.
- `hostStorageKey` scopes host-specific storage such as drafts. `hostKeyForConnection` keeps terminal stream IDs and reconnection timers separate across hosts.
- `HostRecoveryTab` handles per-host connection and recovery states inside the live stage without blocking the sidebar. HTTP 401 triggers `auth_required`; `submitHostAuthToken` retries with the selected host's strictly in-memory credential (cleared immediately on submit, never written to disk or `localStorage`). `id_conflict` requires explicit **Replace Host Identity**; TLS `cert_error` fails closed with zero bypass; version failures have dedicated diagnostics. Unavailable hosts never fall back to another machine.

See [desktop isolation](/grid/ui/desktop-shell.md) for the security checks performed outside React. Test routing with `host-overview-and-restore.spec.ts`, `client-tabs-and-offline-shell.spec.ts`, `grid-v2-tab-links.spec.ts`, and `not-found.spec.ts`, and host resolution with `lib/host-connection.test.ts`.
