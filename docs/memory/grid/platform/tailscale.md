---
type: memory
description: "Embedded tsnet readiness and identity gating, loopback-only private transport, canonical URL selection, and Tailscale control routes."
---
# Tailscale connectivity

**Domain**: grid/platform

## Connection ownership

`internal/tailnet.Manager` owns the single supervised embedded `tsnet` backend per local Grid installation (`<state>/tsnet`), bus watcher, TLS listener, and status snapshots. Grid never invokes the system `tailscale` CLI, discovers host `tailscale serve` mappings, or falls back to the system network when embedded Tailscale is disabled or unready. The `Backend` interface lets unit and real-router integration tests drive lifecycle transitions without enrolling a live machine.

`grid tailscale on|off|logout|rename|status` and `grid whoami` communicate with local `gridd` using API v2 (`X-Grid-Api-Version: 2`). `GET /api/tailscale/status` and `POST /api/tailscale/{login,logout,rename,retry}` control the embedded node; disabling preserves enrolled `<state>/tsnet` keys so re-enabling or restarting reuses the same node identity, while `logout` clears enrolled state and persists `tailscale.enabled: false`.

## Readiness and origin selection

`off`, `starting`, `needs_login`, `needs_approval`, `tailnet_lock`, `waiting_cert`, `ready`, and `error` are distinct states. Status distinguishes `canReachHosts` (outbound `Manager.DialContext` available once the node is `Running` and Tailnet Lock is satisfied) from `canReceiveLinks` (verified active canonical HTTPS origin ready for inbound links). Key expiry (`Running` -> `NeedsLogin`) clears `canReachHosts`, `canReceiveLinks`, `canonicalUrl`, stale `authUrl`, and severs active private transport tunnels.

Canonical origin precedence (`api/canonical_origin.go`): (1) explicit validated `canonical_origin`, (2) ready embedded `tsnet` URL (`state == "ready"`), (3) none (ID-only). `grid whoami` reports `configured | tsnet | local-only` and never enrolls on inspection.

## Private local transport

`internal/tailnet.TransportServer` binds a dedicated loopback-only (`127.0.0.1:0`) HTTP `CONNECT` server over `Manager.DialContext` and atomically publishes a `0600` descriptor (`<state>/tailnet-transport.json`) with a per-boot random token. It enforces loopback-only callers, `CONNECT`-only method, absence of browser/guest/proxy headers (`Origin`, `Sec-Fetch-*`, `X-Forwarded-For`), constant-time Basic `Proxy-Authorization`, and `DestinationPolicy` (registered Grid hosts in `hosts.yaml` plus bounded explicit verification grants via loopback-only `POST /api/tailscale/transport/approve` authenticated with `X-Grid-Transport-Token` and `X-Grid-Api-Version: 2`).

`internal/tailnet.TransportClient` (Go) and `app/desktop/src/tailnet-transport.ts` + `app/desktop/src/tailnet-controller.ts` (TypeScript/Electron) share contract fixtures under `configs/fixtures/tailnet-transport/`. Direct non-tailnet HTTPS and local loopback traffic bypass the private transport completely.

### Desktop routing, isolation, and reconnect

- Each desktop host view runs in its own isolated Electron session (`persist:grid-host:<hostId>`) with per-session `grid-app://` protocol handling, strict CSP, outbound confinement, scoped WebSocket header stripping, and host-scoped in-memory `Authorization: Bearer` injection. Tailnet host sessions configure `session.setProxy({ mode: "fixed_servers", proxyRules, proxyBypassRules: "<local>" })` and warm Chromium's `HttpAuthCache` via `net.request` on `/api/health`; direct non-tailnet HTTPS and loopback sessions stay on `mode: "direct"`.
- Outbound tailnet requests fail closed when `<state>/tailnet-transport.json` is absent (zero OS DNS / system Tailscale fallback). `app.on("login")` denies untrusted web-tile guests (`persist:rk-web:<hostId>`) and offline views while authorizing trusted host views and main-process probes/prefetches matching the active descriptor. Probing unregistered candidate tailnet origins requests a bounded `health_verify` grant via loopback-only `POST /api/tailscale/transport/approve` and revokes it on completion.
- Non-active host background prefetch routes via `hosts:prefetch` IPC into each target host's own isolated `persist:grid-host:<hostId>` session. Bound host resources (`/present/`, `/files/`, `/code/`, `/proxy/`, or same-origin host URLs) render in iframes inside the host view's bound session.
- `main.ts` watches `<state>/tailnet-transport.json`, queries non-secret local status (`GET /api/tailscale/transport/status`), exposes `window.gridShell.transport` (`transport:status`, `transport:refresh`, `transport:status-changed`, `transport:reconnect`) without leaking secrets, surfaces a single local connectivity banner on local outages/restarts while keeping isolated single-VM outages scoped to that VM, and reconnects affected tailnet hosts and terminal muxes (`GridTerminalMux.reconnectNow`) without replaying disconnected input, duplicating remote workers, losing active Tab/focus/unread state, or starting any local terminal engine.
- Canonical HTTPS Tab URLs stay intact; `deeplink:open` (`window.gridShell.deeplink.open`), **Hosts → Open Link in Grid…**, the command palette, and the offline status screen provide paste-to-open for registered links when an external browser has no route to the tailnet origin.

## Listener policy

The embedded inbound TLS listener wraps the handler with `WhoIsMiddleware`. A missing lookup, lookup error, or empty identity denies access. On an untagged node the default comparison uses the node owner's numeric user ID. A tagged serving node or `tailscale.allow_tailnet_members` permits other identified tailnet callers. The request context carries the verified peer identity (`CallerIdentityFromContext`), which `api/peer_resolver.go` uses for display without spawning any system CLI.
