---
type: memory
description: "TanStack route vocabulary, shell composition, host-scoped HTTP and WebSocket routing, API negotiation and offline recovery."
---
# Routes and shell

**Domain**: grid/ui

## Page names and route boundaries

`app/frontend/src/router.tsx` nests the pages under `appLayoutRoute`. The route tree describes the implemented workspace, Tab and surface layout. The Page model in the Grid Pages specs has a separate implementation sequence.

| Spoken name | Path | Component |
|---|---|---|
| Host | `/` | `HostOverviewPage` |
| Grid | `/workspace`, `/workspace/$workspace`, `/workspace/$workspace/$tab` | `GridWorkspacePage` |
| Plan | `/plan/$id` | `PlanPage` |
| Not Found | unmatched path | `NotFoundPage` inside the layout below the persistent top bar |

The `/grid` variants redirect with history replacement and preserve the query and fragment. The splat catches unmatched server/window paths. `/__controls` and `/__grid-terminal` exist only in development builds. `useTopBarMode` resolves the deepest active page. The Not Found case uses host mode without leaking unmatched parameters.

`Shell` owns the desktop stage, including the sidebar, content and bottom bar. The full-width status bar sits outside the inset stage. The sidebar has a separate mobile presentation. See [sidebar dimensions](/grid/ui/sidebar.md), [workspace state](/grid/ui/workspace.md) and [Plan views](/grid/ui/plans.md).

## Host binding

`lib/host-connection.ts` exposes a React external store through `useHostConnection`. In viewer mode, root-relative HTTP requests use the page origin. In packaged mode `bootstrapBundledHostConnection` reads the desktop view binding and `connectToBoundHost` checks `/api/health`. The configured host key, durable server identity and effective connection origin have separate fields. An SSH tunnel can change the origin without changing the registered host.

- `hostFetch` and `buildHostRequestInit` apply API negotiation and restrict credentials to the intended origin. Grid currently negotiates API version 1 via `X-Grid-Api-Version`. An incompatible version or HTTP 426 blocks further incompatible writes.
- `resolveHostHttpUrl` and `resolveHostWsUrl` route server resources and streams from the packaged UI. A relative path on `grid-app://ui/` by itself would address an app asset.
- `hostStorageKey` scopes host-specific storage such as drafts. `hostKeyForConnection` keeps terminal stream IDs and reconnection timers separate across hosts.
- `BundledHostStatus` handles connection and recovery states before entering the workspace. HTTP 401 triggers `auth_required`. `submitHostAuthToken` retries with the selected host's in-memory credential. Certificate and version failures have separate diagnostics. Unavailable hosts never fall back to another machine.

See [desktop isolation](/grid/ui/desktop-shell.md) for the security checks performed outside React. Test routing with `grid-host-overview.spec.ts` and `grid-pure-gmux.spec.ts`, and host resolution with `lib/host-connection.test.ts`.
