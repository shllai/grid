---
type: memory
description: "Foreground gridd and development grid serve, startup and shutdown, server locks, shared scheduler and optional sibling services."
---
# Server boot and ownership

**Domain**: grid

## Entry points

`app/backend/cmd/gridd` runs the foreground headless server. `cmd/grid/serve.go` supplies optional local browser assets for development. Both call `internal/serverboot.Run`. Production binaries contain code bridge and tmux assets. The desktop build stages its own UI. [Service management](/grid/daemon-autostart.md) is a separate local operation.

## Startup order

1. Resolve the Grid state and configuration roots. Take `gridstore.AcquireWriterLock` on `grid/server.lock` before opening the store, binding the listener or starting background work. A second invocation fails with writer ownership information even on another TCP port.
2. Take `operator.AcquireProcessOwner` on `operator/state.yaml.lock` and `cron.AcquireProcessOwner` on both `cron/.lock` and the cron directory. The locks last for the process lifetime. A mutex serializes writers inside the owner. This also fences cooperating processes that use the file locks directly.
3. Open the store, resolve the durable host ID and update the lock metadata. Construct the Grid service used by the router and `internal/serverruntime`. `HostLoop`, plan ticks, Autopilot and cron respawn use server-owned operations. Calling the CLI from those operations could send the request back to the same handler.
4. Serve HTTP and WebSockets. An empty host has an identity and can answer health checks without a terminal engine or tmux. When tmux is available, `daemon.EnsureSiblings` runs after the listener binds. `daemon.ServerRunning` also recognizes the local Grid health endpoint so sibling commands work under OS supervision.

## Recovery

`SIGINT` and `SIGTERM` cancel the boot context. Pool cleanup includes the stdio executor and tmux command pipes. The independent terminal engine retains PTYs across a server restart. Clients refresh snapshots and ownership when the socket reconnects. See [terminal lifetime](/grid/terminal-lifetime.md).

For a startup conflict, inspect `grid doctor --json` and `grid daemon supervise diagnose --json`. Check the port owner, lock holder, schema and engine status independently. Never remove a lock file or reset state as a way to force startup. Tests exercise contention in `internal/gridstore/lock_test.go`, startup in `internal/serverboot/boot_test.go` and scheduling in `internal/serverruntime/runtime_test.go`.
