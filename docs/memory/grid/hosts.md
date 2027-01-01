---
type: memory
description: "Direct hosts.yaml entries, desktop and CLI locking, target precedence, negotiation and retry boundaries."
---
# Host registry and client targeting

**Domain**: grid

## Shared direct hosts

`internal/hosts/store.go` and `app/desktop/src/hosts-yaml.ts` read `~/.config/grid/hosts.yaml` or `$GRID_CONFIG_DIR/hosts.yaml`. The shared version 2 contract stores remote HTTPS `hosts` (`{ url, host_id? }`), verified `default_host` (`host_<12>`), and optional disposable `cache` keyed by `host_id` (`name`, `instance_color`). Keep secrets out of this file. Missing files produce an empty registry. Loading rejects malformed YAML, duplicate URLs or `host_id`s, remote HTTP or loopback entries in v2, unsupported versions (e.g. `version: 3`), credentials embedded in URLs, and forbidden credential keys, and never silently overwrites unsupported or unreadable files. Legacy version 1 entries import direct HTTPS origins safely as unverified while keeping unresolved/ambiguous choices visible for review. Both clients exercise `configs/fixtures/hosts-yaml/`.

`hosts.Update` / `mutateHostsYaml` locks the read-modify-write sequence. Go uses the lock file and a shared `.wlock` directory protocol that also works from Electron without a native flock dependency. Re-read while holding the lock and save atomically. Removing the selected default clears it and prunes its cache entry in the same edit. Electron retires `hosts.json` and SSH tunnel host management: per-viewer selection, sidebar order, per-host `lastPaths`, local loopback discovery, and retired SSH host notices live in `<userData>/prefs.json`, with directory `fs.watch` detecting CLI and local `gridd` edits while open.

## Resolution

- `grid hosts list` and `grid hosts default` inspect local configuration without requiring the service to be up. Set the default with `grid hosts default <name>` and clear it with `--clear`.
- `internal/gridclient/target.go` resolves an explicit `--host` name or normalized HTTP(S) origin first. Otherwise use `default_host`, then the local origin when unset. An empty explicit target, unknown name, dangling default or unsafe URL stops the operation. The diagnostic identifies the source and redacts credentials.
- `Client.EnsureCompatible` probes health and negotiates an overlapping API version. A compatible server with missing bounds can be used only when the client supports version 1. `Client.newRequest` applies the negotiated header and optional bearer token. A failed probe, timeout, or disconnect never triggers automatic `owner_host` failover or redirects a mutation to another host.
- A desktop (`Grid.app`), browser, or CLI with no local `gridd` daemon manages plans directly across multiple remote hosts via each host's API (`--host` / `HostConnection`). Whole-plan execution ownership moves only via deliberate handoff (`POST /api/plans/{id}/execution-host` or `bind --takeover`) while no workers are active for that plan, best-effort unbinding the handed-off plan on the prior owner host (`preserve_owner: true`) while `owner_host` fencing in `planmachine.Tick` stays fail-closed (261231-jobx-plan-host-execution-reconnect-reconciliation).
- A client timeout carries different risk for a launch and a keystroke. Look up a launch receipt (`GET /api/grid/ops/{opId}`) before retrying and reuse the same `op_id`. `doOnce` tracks whether a transport failure leaves a non-replayable operation ambiguous. See [API and streams](/grid/api-and-sockets.md).

## Command boundaries

The `cmd/grid` root installs host dispatch after assembling its commands. Grid workspace operations (`grid grid`), Grid terminal operations (`grid mux`) and `grid riff` use the host API. Local service controls, updates, hooks, credential storage and offline diagnostics stay on the invoking machine. MCP tools and calls use explicit target selection. Check the command's client constructor before assuming that a CLI default controls it.
