---
type: memory
description: "Embedded tsnet readiness and identity gating, host tailscale serve discovery, canonical URL selection and Tailscale control routes."
---
# Tailscale connectivity

**Domain**: grid/platform

## Connection ownership

`internal/tailnet.Manager` owns the embedded tsnet backend, bus watcher, TLS listener and current status. The backend interface also lets unit tests drive network transitions without enrolling a real machine. `internal/tailnet/enroll.go` supports standalone enrollment without starting the HTTP server.

`grid tailscale on` enables the embedded path. The API exposes `GET /api/tailscale/status` and POST actions for login, logout, rename and retry. The host state hub delivers Tailscale status to viewers. Login and retry against a disabled manager report a conflict.

## Readiness and origin selection

`off`, `starting`, `needs_login`, `needs_approval`, `tailnet_lock`, `waiting_cert`, `ready` and `error` are distinct states. A successful identity login can still be waiting for approval or a certificate. The manager publishes the embedded HTTPS URL as canonical once ready. It separately detects the system's `tailscale serve` mapping for the Grid listen port and uses that URL as the fallback when available. An enabled but unready embedded backend can return `ErrNotReady` for outbound dialing.

## Listener policy

The embedded listener wraps the handler with `WhoIsMiddleware`. A missing lookup, lookup error or empty identity denies access. On an untagged node the default comparison uses the node owner's numeric user ID. A tagged serving node or the allow-members setting permits other identified tailnet callers. The request context carries the verified peer identity. This middleware is specific to the embedded listener. A separate reverse proxy has its own network policy.
