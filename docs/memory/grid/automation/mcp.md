---
type: memory
description: "MCP tool policy, HTTP and stdio transports, local-only targeting, execution guardrails and the optional OpenAI tunnel."
---
# MCP tools and connector

**Domain**: grid/automation

## Policy and dispatch

`internal/mcp/policy.go` defines an explicit `Table` of allowed commands. Each row specifies arguments, result handling, annotations and bounds. Registering a CLI command alone does not expose it. `schema.go` validates rows, including the 45-second `ToolTimeoutCap`. Check both argument construction and output conversion when adding a tool.

`cmd/grid/mcp_runner.go` runs validated argv through a fresh Cobra tree with isolated output buffers, explicit stdin and a deadline. `mcp.WithToolChild` marks the context. The subprocess executor uses `GRID_MCP_TOOL_CHILD=1`. Both paths enforce the tool boundary.

`cmd/grid/grid_client.go` rejects a tool child's explicit `--host` and selects the local origin independently of the interactive CLI default. This prevents a call to one server from mutating another through user preferences. The [planning fallback](/grid/automation/planning.md) also excludes tool children.

## Transports

`grid mcp` serves stdio. `internal/mcp/http.go` serves stateless streamable HTTP at `/mcp`. JSON-RPC calls use POST. GET and DELETE are explicitly bound and return 405 because the handler does not keep sessions. The transport exception does not extend to `/api/*`. Origin validation uses configured trusted origins independently of the incoming Host header.

## Optional OpenAI connector

`internal/openaimcp` validates the tunnel identifier, manages versioned `bin/current/tunnel-client` installation and builds a profile beneath the connector's state directory. Its `api-key` file is mode 0600 and never returned through status APIs. The daemon supervises the tunnel process. The client connects outbound and relays to the local MCP endpoint without requiring a public inbound listener. The tunnel shares the same tool restrictions. Diagnose installation, key presence and tunnel health separately from the tool's own result.
