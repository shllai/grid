# Grid architecture

A developer opens Grid.app on a Mac, starts a worker on a Linux VM and closes the laptop. The worker keeps running. Later the developer can inspect the same terminal from the CLI, or reopen the desktop and move the Tab beside its plan. Three choices make this possible.

1. **The host owns the work.** Each client addresses the selected host's `gridd` over the [connection for that host](hosts.md#local-access-and-tailscale). The server persists layout and runs the scheduler even with zero viewers.
2. **Terminals outlive the server.** An independent `gmuxd` owns the live processes. Restarting `gridd` reconnects to that engine.
3. **A Tab has a durable address.** The host and `tab_id` identify the target. Moving it changes the layout without invalidating links, sends or Operator assignments.

```text
          Clients                                 Work host (local or remote)

  Grid.app (Electron + React) ─┐             ┌─ SQLite     layout, bindings, operations
                              ├─ HTTP/WS ──► gridd ────── Linear + GitHub
  grid (CLI, scripts, hooks) ─┘             └─ HMXP v1 ── gmuxd ── PTYs and children
```

## Which decisions apply when?

| Scope | Adopted design | Implementation boundary |
|---|---|---|
| [Grid Client–Server Architecture](https://linear.app/shllai/project/grid-client-server-architecture-70174c527c42) | [Server, clients, installation and engine lifetimes](client-server.md) · [API and recovery](api.md) | [Default switch](https://github.com/shllai/grid/pull/19) delivered the headless service and packaged desktop. That baseline still had multiple Workspaces per host and engines per Workspace. |
| [Grid Pages](https://linear.app/shllai/project/grid-pages-960a9fcf1722) | [Workspace and Tab identity](grid-pages/index.md) · [Layout](surface-layout.md) · [Viewer state](ui-state.md) · [Plan execution](plan-to-plan/spec-plan-machine.md) | The target below supersedes those cardinalities and the old routing model. Individual issue links track delivery. [SHL-195](https://linear.app/shllai/issue/SHL-195) is the end-to-end qualification step. |

These are decisions about product behavior. For the interfaces available in a particular build, use its CLI help, `grid skill plan` and [implementation notes](../memory/grid/index.md).

## Why a clean cutover?

The initial installation has one test user. A compatibility period would require maintaining two address spaces, layout schemas and close behaviors during the redesign. [SHL-185](https://linear.app/shllai/issue/SHL-185) chooses a clean store and matching current builds. Drop old ID mappings, aliases, dual reads and migration code. Keep version checks and exclusive ownership so an incompatible client fails safely.

Use disposable state, ports, credentials and engine sockets for qualification. A breaking change gives no permission to reset a live store, restart a running terminal to consolidate engines or replay a command. Test server restart and actual engine loss separately. The [SHL-178](https://linear.app/shllai/issue/SHL-178) review allowed the defaults PR to proceed by exception. Packaged macOS-to-Linux and launchd continuity evidence remained outstanding at that decision. A merge carries no public release authorization.
