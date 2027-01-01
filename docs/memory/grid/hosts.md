---
type: memory
description: "Verified version 2 hosts.yaml registry, desktop and CLI locking, legacy v1 import, target precedence, identity verification, negotiation and retry boundaries."
---
# Host registry and client targeting

**Domain**: grid

## Shared verified host registry (version 2)

`internal/hosts/store.go` and `app/desktop/src/hosts-yaml.ts` share `~/.config/grid/hosts.yaml` (or `$GRID_CONFIG_DIR/hosts.yaml`) in schema version 2 (`docs/specs/hosts.md#shared-registry-format-version-2`). Only remote HTTPS registrations appear in `hosts` as `{url, host_id?}`; a missing `host_id` marks an unverified offline entry. `default_host` references a verified `host_<12>` ID. Optional `cache` keyed by `host_id` holds offline display metadata (`name`, `instance_color`) owned by each host's own Settings API (`config.yaml` / `GET /api/health`) and refreshed including cleared values. Deleting `cache` leaves registrations, identity checks, and `default_host` intact.

Missing files yield an empty version-2 registry. Loading rejects malformed YAML, credentials embedded in URLs, forbidden credential keys anywhere in the document, remote HTTP, loopback/unspecified addresses, duplicate URLs or `host_id`s, unknown v2 fields, and unsupported schema versions (`version != 1 && version != 2`) without modifying disk. Legacy version-1 files are imported safely in memory: direct HTTPS entries load as unverified v2 entries, remote HTTP and loopback/SSH records are dropped and surfaced in `LegacyIssues`, and unresolved or ambiguous legacy defaults remain visible for review (`LegacyDefaultName`) without silently retargeting commands to localhost or overwriting disk. Both Go and Electron share cross-language fixtures in `configs/fixtures/hosts-yaml/` (`v2-cases.json` + `v2-*.yaml`).

`hosts.Update` / `mutateHostsYaml` serializes read-modify-write under both the `.lock` flock and the shared `.wlock` directory protocol compatible with Electron. Re-read while holding the lock and write atomically via `fsatomic.WriteFile` / exclusive temp-file rename. Removing the default host clears `default_host` and prunes its `cache` entry in the same edit. Localhost is discovered separately and never stored in `hosts.yaml`. Electron retires `hosts.json` and SSH tunnel host management: per-viewer selection, sidebar order, per-host `lastPaths`, local loopback discovery, and retired SSH host notices live in `<userData>/prefs.json`, with directory `fs.watch` detecting CLI and local `gridd` edits while open.

## Resolution and identity verification

- `grid hosts list`, `grid hosts default`, and `grid hosts remove` inspect or edit local configuration offline. `grid hosts add <url>` normalizes `https://` origins or bare `*.ts.net` names, probes `/api/health` to verify `host_id` (and verifies any distinct advertised canonical origin reports the exact same `host_id`), or saves unverified offline with `--no-probe` / `--offline`. `grid hosts update-url` accepts an explicit URL change only after probing the new URL and confirming the exact same `host_id`. `grid hosts replace-identity --confirm <host_id>` confirms an explicit identity replacement and clears `default_host` if it referenced the replaced ID.
- Cached display labels are never trusted for routing. CLI shorthand labels resolve via `File.ResolveVerified` only when unambiguous across verified entries; duplicate display labels fail closed listing candidate `host_id`s and URLs.
- `internal/gridclient/target.go` resolves an explicit `--host` (`host_<12>`, `https://` origin, bare `*.ts.net`, loopback `http://`, or unambiguous verified label) first, then verified `default_host`, then the separately discovered local origin. Remote HTTP, embedded credentials (redacted in errors), ambiguous labels, unverified targets, dangling defaults, and unresolved legacy defaults fail closed before any request.
- `Client.EnsureCompatible` probes `GET /api/health`, negotiates an overlapping API v2 version, and verifies the live `host_id` matches `Target.HostID` before sending any request — stopping on identity mismatch (`ErrKindIdentityMismatch`). `Client.newRequest` applies the negotiated header and optional bearer token (`GRID_API_TOKEN`, never persisted to `hosts.yaml`). A failed probe, timeout, or disconnect never triggers automatic `owner_host` failover or redirects a mutation to another host.
- Plan execution handoff (`POST /api/plans/{id}/execution-host`) verifies the destination peer's `host_id` before switching, rejects ambiguous destination labels, names the machine needing peer registration when missing, and keeps `owner_host` fencing in `planmachine.Tick` fail-closed.
- A client timeout carries different risk for a launch and a keystroke. Look up a launch receipt (`GET /api/grid/ops/{opId}`) before retrying and reuse the same `op_id`. `doOnce` tracks whether a transport failure leaves a non-replayable operation ambiguous. See [API and streams](/grid/api-and-sockets.md).

## Command boundaries

The `cmd/grid` root installs host dispatch after assembling its commands. Grid workspace operations (`grid grid`), Grid terminal operations (`grid mux`), `grid riff`, `grid plan`, `grid operator`, and `grid cron` use the host API. Local service controls, updates, hooks, credential storage, and offline diagnostics stay on the invoking machine. MCP tools and calls use explicit target selection (`resolveMCPHost` enforces remote HTTPS / loopback HTTP and unambiguous verified selectors).
