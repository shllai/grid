---
type: memory
description: "Agent hook target resolution, terminal lifecycle sidecars, tmux compatibility, offline identity reads and context handoff."
---
# Agent lifecycle facts

**Domain**: grid/automation

## Hook targets

`cmd/grid/agent_hook.go` and its provider adapters receive lifecycle events installed by `grid agent setup`. The hook checks `TMUX_PANE` first. Without that option target, Grid resolves `GMUX_TERMINAL_ID` and non-empty `GMUX_SOCKET` (including their `HEXOMUX_*` aliases) and requires a positive numeric terminal ID (no `<mux_id>` path segment). Missing targets and unknown moments return without writing.

The handler resolves the CLI, decodes the event, applies provider-specific lifecycle and ownership gates and uses the supplied process ID or resolves one. The tmux path applies batched pane options. The Grid path uses `applyGridAgentHookOps` and `gridstore.UpdateAgentState`.

## Offline writes

A hook writes a sharded JSON sidecar at `$XDG_STATE_HOME/grid/agent-state/<terminal_id>.json`. On-disk `terminal_id`, `incarnation`, and `pid` help identify the live process internally while remaining omitted (`json:"-"`) from public HTTP responses. State, state timestamp, agent session, turn and result describe its activity. The server reconciles those observations at startup and on reads. Hooks can still update sidecars during server downtime without acquiring workspace write authority. The hook's success exit status alone gives no guarantee that an event matched a terminal.

Transient idle is expected. [Autopilot](/grid/automation/autopilot.md) examines timestamps and sibling activity before inferring an attempt ended. [Terminal messaging](/grid/automation/agent-messaging.md) also distinguishes an active agent from one waiting for input.

## Identity and handoff

`grid gig-context` and `grid tab url` can inspect workspace identity via `gridstore.OpenDefaultReadOnlyStore`. `grid context` uses host-local notes in `internal/agentcontext` to pass a working summary across agent harnesses. The notes survive server downtime independently of terminal snapshots and Linear issue state.
