---
type: memory
description: "Config and state roots, settings writes and locking, listener configuration, environment overrides and test isolation."
---
# Configuration and state

**Domain**: grid

## Which directory owns a value?

`app/backend/internal/buildid` defines the Grid profile. `internal/apphome` derives paths from the active home name (`grid`). `internal/settings` and `internal/hosts` honor a nonblank `GRID_CONFIG_DIR` override. Setting `XDG_CONFIG_HOME` alone does not move them.

| Default path | Owner and behavior |
|---|---|
| `~/.config/grid/config.yaml` | `settings.Load` reads the registry. `settings.Stamp` fingerprints the source for change detection. |
| `~/.config/grid/hosts.yaml` | The [host registry](/grid/hosts.md) holds origins and the optional CLI default. |
| `${XDG_STATE_HOME:-~/.local/state}/grid/` | Per-user state root. `apphome` derives paths for Linear accounts, code server, context notes, tailnet, logs and other services. |
| `<state>/grid/state.db` | [Workspace persistence](/grid/grid-store.md). The second `grid` directory is intentional. |
| `<state>/mux/` and `<state>/agent-state/` | Engine sockets, lifecycle metadata and ephemeral hook telemetry. |

`internal/settings/write.go` takes an exclusive sidecar lock on `config.yaml.lock`. The sidecar keeps a stable inode across atomic replacement of the YAML file. `Update` reloads under the lock and lets the callback decline a write. `Save` replaces the whole document. A writer that reads before acquiring the lock can wipe another client's change.

## Listener settings

`internal/config.Load` defaults to `127.0.0.1` on port `6133`. A valid `GRID_PORT` overrides the configured `port`. `GRID_HOST` sets the bind address. The code server uses a valid `GRID_CODE_SERVER_PORT` or the resolved Grid port plus two. Client host selection is separate from the listener address.

`GRID_API_TOKEN` configures optional bearer authentication. OAuth app settings select a client ID and redirect URI. The credentials for connected Linear accounts live under the state root. See [Linear accounts](/grid/automation/linear-accounts.md).

## Canonical HTTPS origin (`canonical_origin`)

Set `canonical_origin` in `~/.config/grid/config.yaml` (or live via `POST /api/settings`) to pin a single validated HTTPS FQDN origin (with optional nondefault port, default `:443` omitted) for non-Tailscale deployments. Precedence is: explicit `canonical_origin` > ready embedded `tsnet` > none (ID-only). Clearing `canonical_origin` returns immediately to embedded Tailscale discovery. Invalid explicit values (non-HTTPS, IP literals, single-label names, paths, queries, fragments, credentials, invalid ports) fail visibly (`400` on `POST /api/settings`, startup error on `gridd`/`grid serve`, fail-closed reload on live file edits). Request headers and system Tailscale Serve are never trusted.

## Isolated tests

Changing only the port still shares the store and locks. Use the project's isolated test recipes with disposable `HOME`, `GRID_CONFIG_DIR`, `XDG_STATE_HOME`, tmux sockets and ports. Check [boot ownership](/grid/daemon-lifecycle.md) before investigating contention.
