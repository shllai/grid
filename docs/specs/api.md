# Host API and recovery

[Client–server design](client-server.md) · [Tab addresses](grid-pages/index.md) · [API v2 contract](grid-pages/api-v2.md) · [Plan Machine](plan-to-plan/spec-plan-machine.md)

## Resolve one host before acting

Direct hosts live in `~/.config/grid/hosts.yaml` or `$GRID_CONFIG_DIR/hosts.yaml`. The [CLI registry](../../app/backend/internal/hosts/store.go) and [desktop reader](../../app/desktop/src/hosts-yaml.ts) share names, origins and `default_host`. Preserve other entries during offline edits. Keep credentials out of the file.

| Request | Target |
|---|---|
| CLI host operation | Explicit `--host`, then `grid hosts default`, then local if neither is configured. Set with `grid hosts default <name>` or clear with `--clear`. |
| Grid.app | The registered host of the view. Switching windows leaves the CLI default alone. The desktop can own its SSH tunnel. |
| Grid Pages link | Resolve [`https://<fqdn>[:port]/tab_<id>`](grid-pages/index.md#one-canonical-address) against the exact registered HTTPS origin. A local alias or the active host cannot override the link. |
| Service control, local hooks and offline recovery | Local machine. |
| MCP | Explicit scope and allowlisted operations. Never inherit an unrelated viewer's current selection. |

An offline, unknown, unauthorized or incompatible target must return a host-specific error and recovery path. Silently trying localhost could execute the right command on the wrong machine.

## Connect and negotiate

1. Bind HTTP and WebSocket traffic to that host. Use loopback locally and authenticated HTTPS/WSS or a trusted tunnel remotely. Preserve certificate and origin checks. Keep authentication per host, including recovery from HTTP 401.
2. Read `GET /api/health`. Identify the host by durable `host_id` / `host.id` (`host_<12>`), independent of display name. Inspect `serverMode`, `schema_version` (`3`), API range (`2..2`), and `capabilities` — including request-derived execution-readiness probes (`hop`, `git`, `gh`, `wt`, `fab`, `linearAuth`) — before enabling optional operations. The API version is independent of package versions and HMXP framing.
3. Use GET for reads and POST for mutations under `/api/`. Negotiate `X-Grid-Api-Version: 2` ([API v2](grid-pages/api-v2.md)). Malformed versions return 400 and missing (on write) or incompatible versions (`1`, `99`, etc.) fail with HTTP 426 (`incompatible_api_version`) with zero state mutation. Keep `GET /api/health` available for diagnosis. An incompatible store schema (non-v3 `state.db`) is refused read-only without modifying the database. A client must never bypass this by editing the store.
4. Subscribe to `/ws/state` and `/ws/grid/terminals` for the selected host. Refresh snapshots and terminal ownership before accepting input after reconnect. An outage on one host leaves the other usable.

## Resolve ambiguous operations

A lost response after a launch leaves two possibilities. The server may already have spawned the worker, or the request may never have arrived. For `POST /api/grid/riff`, `POST /api/plans/{id}/issues/{key}/retry`, `POST /api/plans/{id}/issues/{key}/clone-and-retry`, and `POST /api/plans/{id}/execution-host`, keep the operation ID (`op_id`), query `GET /api/grid/ops/{opId}`, and reconcile committed attempts and worktrees before retrying (`idempotent_replay: true` on committed replay, `409 idempotency_conflict` on payload mismatch, `409 attempt_already_running` if a live worker exists). Reuse the exact `op_id` when retrying an ambiguous response. Never blindly replay terminal input. The server validates ownership and incarnation before delivery.

Grid Pages changes public workspace operations to use `tab_id` across CLI, MCP, links and agent sends (see the complete route, payload, CAS `expected_rev`, idempotent `op_id`, and error-code contract in [API v2](grid-pages/api-v2.md) and `configs/fixtures/grid-v2/`). The server resolves the private engine target. Only the exact path matching `^/tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$` is a Tab navigation route. A browser GET serves the [launch page](grid-pages/index.md#opening-a-link) without mutating workspace state. Leave stream and resource routes unchanged. See [SHL-170](https://linear.app/shllai/issue/SHL-170), [SHL-171](https://linear.app/shllai/issue/SHL-171), [SHL-174](https://linear.app/shllai/issue/SHL-174), [SHL-185](https://linear.app/shllai/issue/SHL-185), [SHL-187](https://linear.app/shllai/issue/SHL-187) and [SHL-202](https://linear.app/shllai/issue/SHL-202).

## Resources on a headless host

Keep `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*` and `/ws/tunnel` routed to the bound host. Previews and arbitrary guest content must remain isolated from privileged desktop IPC. [SHL-175](https://linear.app/shllai/issue/SHL-175) covers recovery and routing.

## MCP

[Tool policy and transports](mcp.md) apply to stdio and streamable HTTP. Only `/mcp` binds POST, GET and DELETE on the same path. The stateless handler accepts JSON-RPC via POST and returns 405 for the other two. CORS remains GET, POST, OPTIONS. Validate browser origins against the configured host and trusted origins independently of the request's Host header. The optional [OpenAI connector](openai-mcp.md) dials out to avoid an inbound public listener.

## Linear accounts and plans

[SHL-184](https://linear.app/shllai/issue/SHL-184) adds public OAuth with PKCE or a validated personal key per organization. Use `grid plan auth login`, `grid plan auth set -` or Settings → Hosts → Connections. Read `$XDG_STATE_HOME/grid/linear-accounts.json` (0600) at use time. Avoid `LINEAR_API_KEY`, config-file secrets and token disclosure in logs or responses. Partition the shared in-memory cache by account.

| Under `/api/linear/auth/` | Contract |
|---|---|
| `GET status` | Return configuration, account summaries, default-app status and redirect URI without tokens. |
| `POST key` | Validate Viewer and store the key by organization slug. |
| `POST oauth/start` | Start S256 PKCE and return authorization URL, state, callback and expiry. The public app uses `https://shll.ai/oauth/linear/callback/` for copy and paste. |
| `POST oauth/complete` | Accept state and code or callback URL, verify state and complete the exchange. |
| `GET oauth/callback` | Support custom loopback or HTTPS callbacks. |
| `POST remove` | Remove the account and evict its cache partition. |

- `GET /api/plans` includes local bindings even without the `plan` project label. `?include_unbound=1` adds active labeled projects. Filter by `account`. `GET /api/plans/discover` supports the picker without loading every graph.
- `POST /api/plans/{id}/link` and `/unlink` change only that project label, preserve other labels, invalidate the cache and broadcast a plans event. Visibility and execution ownership are separate. `/bind` binds a plan to the host's singleton Workspace (`host_<12>` multi-plan `plan_bindings`) and `/execution-host` (optional `op_id`) performs deliberate whole-plan handoff while no workers are active for that plan, best-effort unbinding the prior host without automatic failover.
- `GET /api/plans/{id}` joins the project graph, milestones, blockers, `repo_recovery` diagnostics, and related links with local attempts and PR state. `POST /api/plans/{id}/issues/{key}/clone-and-retry` fences on `owner_host`, runs a scoped `hop clone` (by registered name or validated URL), reconciles existing attempts, and retries cleanly on success (or returns structured missing-config/credentials diagnostics without mutating Linear on failure). Keep `related` separate from scheduling. Validate the account, project and issue before mutations. State and answer writes must respect the [completion rules](plan-to-plan/spec-plan-machine.md).
