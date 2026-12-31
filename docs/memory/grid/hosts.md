---
type: memory
description: "Direct hosts.yaml entries, desktop and CLI locking, target precedence, negotiation and retry boundaries."
---
# Host registry and client targeting

**Domain**: grid

## Shared direct hosts

`internal/hosts/store.go` and `app/desktop/src/hosts-yaml.ts` read `~/.config/grid/hosts.yaml` or `$GRID_CONFIG_DIR/hosts.yaml`. Schema version 1 stores optional `default_host` and ordered `hosts` entries with `name`, `url` and optional `canonical_url`. Keep secrets out of this file. Missing files produce an empty version-1 registry. Loading rejects malformed YAML, duplicate entries, unsupported versions, credentials embedded in URLs and forbidden credential keys. Both clients exercise `configs/fixtures/hosts-yaml/`.

`hosts.Update` locks the read-modify-write sequence. Go uses the lock file and a shared `.wlock` directory protocol that also works from Electron without a native flock dependency. Re-read while holding the lock and save atomically. Removing the selected default clears it in the same edit. Desktop-only SSH tunnel records and per-window selection stay separate from the direct-host registry.

## Resolution

- `grid hosts list` and `grid hosts default` inspect local configuration without requiring the service to be up. Set the default with `grid hosts default <name>` and clear it with `--clear`.
- `internal/gridclient/target.go` resolves an explicit `--host` name or normalized HTTP(S) origin first. Otherwise use `default_host`, then the local origin when unset. An empty explicit target, unknown name, dangling default or unsafe URL stops the operation. The diagnostic identifies the source and redacts credentials.
- `Client.EnsureCompatible` probes health and negotiates an overlapping API version. A compatible server with missing bounds can be used only when the client supports version 1. `Client.newRequest` applies the negotiated header and optional bearer token. A failed probe, timeout, or disconnect never triggers automatic `owner_host` failover or redirects a mutation to another host.
- A desktop (`Grid.app`), browser, or CLI with no local `gridd` daemon manages plans directly across multiple remote hosts via each host's API (`--host` / `HostConnection`). Whole-plan execution ownership moves only via deliberate handoff (`POST /api/plans/{id}/execution-host` or `bind --takeover`) while no workers are active for that plan, best-effort unbinding the handed-off plan on the prior owner host (`preserve_owner: true`) while `owner_host` fencing in `planmachine.Tick` stays fail-closed (261231-jobx-plan-host-execution-reconnect-reconciliation).
- A client timeout carries different risk for a launch and a keystroke. Look up a launch receipt (`GET /api/grid/ops/{opId}`) before retrying and reuse the same `op_id`. `doOnce` tracks whether a transport failure leaves a non-replayable operation ambiguous. See [API and streams](/grid/api-and-sockets.md).

## Command boundaries

The `cmd/grid` root installs host dispatch after assembling its commands. Grid workspace operations (`grid grid`), Grid terminal operations (`grid mux`) and `grid riff` use the host API. Local service controls, updates, hooks, credential storage and offline diagnostics stay on the invoking machine. MCP tools and calls use explicit target selection. Check the command's client constructor before assuming that a CLI default controls it.
