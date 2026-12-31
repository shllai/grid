---
type: memory
description: "Optional sibling service startup, systemd scope separation, tmux user-option registry and distinction between Grid and imported terminal state."
---
# Optional tmux services and metadata

**Domain**: grid/platform

## Sibling services

When the listener is available, `internal/serverboot` can run `internal/daemon.EnsureSiblings`. It returns quietly when `tmux` is absent. Each enabled service has its own session on the `grid-daemon` socket. These include `grid-code-server`, `grid-gui`, `grid-openai-mcp` and `grid-gh-hooks`. Grid workspace terminals use gmux. A fresh `gridd` can answer health checks without any tmux sessions.

`daemon.ServerRunning` accepts a live daemon tmux session or a healthy local headless server at the configured host and port. The sibling launcher resolves the Grid CLI through the launcher, sibling binary or PATH. This matters when the running executable is `gridd` and the sibling command is a `grid` verb.

On Linux inside a systemd unit, `internal/daemon/siblings.go` attempts to start a fresh sibling tmux server in a separate transient `grid-siblings.scope`. This keeps the service manager from treating long-lived siblings as children of the server job. Existing sockets, isolated rigs and hosts without systemd-run use the direct path.

## Server-Scoped User Options

`internal/tmux` uses `set-option -s` for server metadata. The scope is part of the name because a tmux format lookup can fall back from an inner scope to an outer one. Reusing the same key at two scopes would leak values after clearing the inner option. These keys describe tmux peers and compatibility operations. The native workspace store keeps its own bindings.

| Key | Meaning |
|---|---|
| `@rk_srv_session_order` | Ordered session names for that server |
| `@rk_srv_rank` | Server sorting rank |
| `@rk_srv_origin` | Origin stamped on a control connection |
| `@rk_srv_managed` | Managed server membership |
| `@rk_srv_operator_root` | Operator working root |
| `@rk_srv_plan_project` | Bound plan project on a tmux peer |
| `@rk_srv_ephemeral` | Temporary server marker |
| `@rk_srv_protected` | Protection against destructive operations |
| `@rk_srv_agent_preset` | Server-level agent preset |

Session, window and pane options use `@rk_ses_`, `@rk_win_` and `@rk_pane_` respectively. For example, `@rk_win_plan_issue` links a worker window to a Linear issue. The [GUI supervisor](/grid/platform/gui.md) stamps its own session metadata. Keep the literal wire names when inspecting these peers.
