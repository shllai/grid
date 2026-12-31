---
type: memory
description: "Grid terminal inspection, input validation, busy and waiting guards, send receipts and tmux injection boundaries."
---
# Agent messaging and terminal inspection

**Domain**: grid/automation

## Resolving a Grid target

`cmd/grid/mux_grid.go` sends Grid terminal operations to `/api/grid/terminals` through `internal/gridclient` using public Grid entity `target` IDs (`sfc_<ULID>`, `res_<ULID>`, `tab_<ULID>`, or canonical Grid refs; self-targeting inside a local Grid terminal resolves `GMUX_TERMINAL_ID` via read-only `state.db` to its public `sfc_<ULID>` before calling HTTP). `--mux` and `--expected-incarnation` are removed, and raw numeric terminal targets are rejected. Outside a tool invocation, target selection uses explicit `--host`, then the configured default, then the local origin. [MCP](/grid/automation/mcp.md) confines tool calls to the serving machine.

`api/grid_terminals.go` resolves the public target through the workspace store and verifies the stored private `(terminal_id, last_incarnation)` internally against the host `gmuxd`. A moved or replaced resource produces `409 stale_target` naming only the public target. Resolve again before further writes. Never substitute a terminal by its position in a list.

| CLI | Server behavior |
|---|---|
| `grid mux panes [--workspace <ws>]` | GET `/api/grid/terminals` (optional `?workspace=`) returning public workspace/tab/surface IDs with zero `mux_id`/`terminal_id`/`incarnation`. |
| `grid mux capture` | POST to `/capture` for scrollback and terminal metadata (`--- terminal <target> ---`). |
| `grid mux await` | POST to `/await` with an explicit condition and timeout. Use `--after-active` when an initial idle sample could satisfy the condition too soon. |
| `grid mux send` | POST to `/send`; server verifies stored incarnation internally against `gmuxd` before delivery. |
| `grid mux kill` | POST to `/kill`; terminates only that terminal session while leaving siblings and host `gmuxd` alive. |

## Interpreting a send

The server consults [agent sidecars](/grid/automation/agent-state.md). An active agent yields `409 agent_busy`. A waiting agent yields `409 agent_waiting` unless answering explicitly. `--force` bypasses activity gates. The result describes transport delivery only.

- Key sequences use `InputKey` and report `sent`. Raw paste uses `InputPaste` and reports `pasted`.
- Ordinary text uses `InputText`. Suppressing Enter yields `staged`. A successful subsequent Enter yields `delivered`.
- A broken connection or failed Enter can leave text in the terminal. Inspect the target before acting again. A second send could duplicate work.

The tmux delivery path in `internal/inject` uses a separate named buffer, paste, echo probe and submit checks. An unattended draft hold protects existing composer input. Do not infer those probe semantics from a gmux transport receipt.
