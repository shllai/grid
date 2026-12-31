---
type: memory
description: "Grid terminal inspection, input validation, busy and waiting guards, send receipts and tmux injection boundaries."
---
# Agent messaging and terminal inspection

**Domain**: grid/automation

## Resolving a Grid target

`cmd/grid/mux_grid.go` sends Grid terminal operations to `/api/grid/terminals` through `internal/gridclient`. Outside a tool invocation, target selection uses explicit `--host`, then the configured default, then the local origin. [MCP](/grid/automation/mcp.md) confines tool calls to the serving machine.

`api/grid_terminals.go` resolves the target through the workspace store and checks the current gmux terminal and incarnation. A moved or replaced resource can produce `409 stale_target`. Resolve again before further writes. Never substitute a terminal by its position in a list.

| CLI | Server behavior |
|---|---|
| `grid mux panes` | GET the inventory for discovery. |
| `grid mux capture` | POST to `/capture` for scrollback and terminal metadata. |
| `grid mux await` | POST to `/await` with an explicit condition and timeout. Use `--after-active` when an initial idle sample could satisfy the condition too soon. |
| `grid mux send` | POST to `/send`. A supplied expected incarnation guards against a different process occupying the target. |
| `grid mux kill` | POST to `/kill`. Recheck activity and identity before terminating. |

## Interpreting a send

The server consults [agent sidecars](/grid/automation/agent-state.md). An active agent yields `409 agent_busy`. A waiting agent yields `409 agent_waiting` unless answering explicitly. `--force` bypasses activity gates. The result describes transport delivery only.

- Key sequences use `InputKey` and report `sent`. Raw paste uses `InputPaste` and reports `pasted`.
- Ordinary text uses `InputText`. Suppressing Enter yields `staged`. A successful subsequent Enter yields `delivered`.
- A broken connection or failed Enter can leave text in the terminal. Inspect the target before acting again. A second send could duplicate work.

The tmux delivery path in `internal/inject` uses a separate named buffer, paste, echo probe and submit checks. An unattended draft hold protects existing composer input. Do not infer those probe semantics from a gmux transport receipt.
