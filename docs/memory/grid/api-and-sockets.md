---
type: memory
description: "Route ownership, API negotiation and authentication, server modes, host mutations, operation receipts, state and terminal streams."
---
# HTTP and WebSocket boundaries

**Domain**: grid

The registration list is in `app/backend/api/router.go`. `RouterOptions` selects the server mode before the router is built. `gridd` uses `headless` and answers missing UI routes with a JSON 404 (`headless_server`). The development `grid serve` entrypoint uses `transition` with optional filesystem assets. Both expose the same host services. See [server boot](/grid/daemon-lifecycle.md).

## Request checks

- `GET /api/health` returns `serverMode`, the supported `api` range and header name, the host descriptor and capabilities. Inspect `host.id` and `capabilities.soleWriter` when diagnosing which service owns a connection. Capability flags distinguish gmux, optional tmux, UI, tunnel and code bridge availability.
- `api/auth.go` checks the optional `GRID_API_TOKEN` on `/api/*` with a constant-time comparison. Health and OPTIONS preflights are exempt. This check covers only the API path. WebSocket upgrades have separate origin checks in `ws_origin.go`. Keep guest web content and the MCP transport outside any assumption that this token secures every listener.
- `api/version_guard.go` checks `X-Grid-Api-Version` on API mutations. A missing header is accepted. A malformed, nonpositive, overflowing or repeated value gives 400. An unsupported version gives 426 with `incompatible_api_version`. Health remains readable. The client currently negotiates version 1. The independent store version check maps `IncompatibleSchemaError` to 426 with `incompatible_schema_version`.
- The browser CORS method list is GET, POST and OPTIONS. The separate stateless `/mcp` transport binds GET, POST and DELETE. Only POST handles JSON-RPC.

## Host operations

| Path under `/api/grid` | Implementation |
|---|---|
| `/host`, `/resolve`, `/import-tmux` | Read host state, resolve a target or import a captured tmux snapshot. |
| `/workspaces` and per-workspace `/tabs`, `/surfaces`, `/layout`, `/resources/{resId}/respawn`, `/closed` | `grid_store.go` delegates to the shared [store](/grid/grid-store.md). Mutations carry revision and operation data. `POST .../resources/{resId}/attach` and `CloseDetach` are removed; public responses omit `mux_id`, `terminal_id`, `last_incarnation`, and `incarnation` and report single host `engine`. |
| `/terminals` and `/terminals/{capture,send,await,kill}` | `grid_terminals.go` addresses terminals strictly by public Grid entity `target` (`sfc_<ULID>`, `res_<ULID>`, `tab_<ULID>`, or canonical ref), verifies stored incarnation internally against the host `gmuxd` (`409 stale_target` on mismatch), and omits `mux_id`/`terminal_id`/`incarnation` from all requests, responses, and errors. |
| `/riff` and `/ops/{opId}` | Coalesce concurrent launches and check the durable operation receipt after a lost response. `riff.GridResult` exposes public IDs (`workspace_id`, `workspace_slug`, `tab_id`, `surface_ids`, `resource_ids`) without `mux_id` or numeric `terminals`. A retry reuses the same ID. An ambiguous send must never automatically retype input. |

`/api/plans` and `/api/linear/auth` back the Linear client, `/api/operator` coordinates the Operator and `/api/cron` exposes the server-owned clock. `/ws/state` carries viewer updates. A headless server still routes `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, plan artifacts, `/ws/gui/*` and `/ws/tunnel`. Use `/ws/terminals` for remaining tmux consumers and `/ws/grid/terminals` for the [gmux relay](/grid/gmux-relay.md).

### Grid Terminals Relay (`/ws/grid/terminals`)

`GET /ws/grid/terminals` (`api/gmux_ws.go`, `api/gmux_ws_sched.go`, `api/gmux_viewers.go`) is an authenticated, multiplexed WebSocket relay connecting browser tabs to `shllai/gmux` (`gmuxd`) Unix domain sockets via `internal/gmux`, while keeping the existing tmux `/ws/terminals` endpoint untouched (261227-v7e7-gmux-go-relay-hmxp). Full wire/client architecture lives in [gmux-relay](/grid/gmux-relay.md).

- **Auth, Origin & bounds**: Uses the shared `upgrader` (`checkSharedWSOrigin`), resolves `peer` (`s.resolvePeerName(r)`) and `device` (`clientkind.TerminalDevice`) once at upgrade, caps inbound messages at `gmuxReadLimit` (`4 MiB`), and enforces `gmuxLivenessTimeout` (`90s`, re-armed on any inbound frame).
- **Single host socket per WebSocket connection**: Lazily opens at most one `gmux.Client` to the host `gmuxd` socket (resolved through `Server.getGmuxResolver()`), closing the Unix socket when the last stream unsubscribes or the WebSocket closes, without terminating `gmuxd` terminals.
- **Public entity addressing & dual JSON + scrubbed HMXP v1 binary framing**:
  - **JSON text frames**: Client → Server `subscribe` (`{ op: "subscribe", id, target, priority?, maxFps?, readOnly?, takeOwnership?, includeEvents? }` where `target` is a public `sfc_<ULID>`, `res_<ULID>`, or `tab_<ULID>`), `unsubscribe`, `resync`, `setPriority`, `focus`, `inputText`, `inputKey`, `inputPaste`, `inputRaw`, `inputMouse`, `inputFocus`, `resize`, `scrollbackGet`, `ping`; Server → Client `subscribed` (`{ op: "subscribed", id, target, priority, effectiveMaxFps, isOwner }`), `unsubscribed`, `error` (carrying `reqId` when applicable; stream-level errors never close the socket), `stateChanged`, `terminalEvent` (all 7 `TerminalEvent` variants with monotonic `eventSeq`), `pong`. Zero JSON frames carry `muxId`, `terminalId`, or `incarnation`.
  - **Binary frames**: `[u32 BE streamId][u8 1][scrubbed HMXP v1 GRID_SNAPSHOT]`, `[u32 BE streamId][u8 2][scrubbed HMXP v1 GRID_UPDATE]`, `[u32 BE streamId][u8 3][u32 BE reqId][scrubbed HMXP v1 SCROLLBACK_PAGE]`. Outbound binary frames scrub the leading 16-byte HMXP v1 `TerminalRef` (`terminal_id = 0`, `incarnation = per-stream monotonic generation starting at 1`).
- **Server-side incarnation & ownership enforcement**: `gridWSConn` resolves `target` via `gridstore` to private `(terminalID, incarnation)` and holds it on `gridStream`. Explicit `readOnly: true` subscriptions fail closed immediately (`ReadOnly`); otherwise `gmux.TerminalRef{TerminalID, Incarnation}` is forwarded internally to `gmuxd` so external respawns reject stale streams with `IncarnationMismatch` (without leaking numeric IDs) while `gmuxd` enforces single interactive ownership, owner-only resize, and `takeOwnership: true` handoffs.
- **Single-writer priority scheduler & slow-client bounds**: One writer goroutine (`writeWait = 10s`) drains: (1) bounded control & ordered-event queue (`256` frames — never drops one-shot events; closes the stalled socket on saturation), (2) focused stream's visual queue (`focus` op), and (3) fair round-robin across remaining streams' visual queues (`8` frames/stream, `8 MiB`/connection byte cap). On visual overflow or `base_seq` gap, superseded `GRID_UPDATE`s are dropped, `needsResync` is set, and a coalesced `RESYNC` (`GRID_SNAPSHOT`) runs once headroom returns (re-arming on transient RPC failure).
- **Viewer accounting (`GmuxViewerRegistry`)**: Ephemeral in-memory registry on `Server` (`Server.GmuxViewers()`) indexing active `/ws/grid/terminals` viewers per `(clientID, targetID)` (public `sfc_<ULID>`) with `IsOwner` and `Priority` kept in sync across `subscribe`, `unsubscribe`, `OwnershipChanged`, `setPriority`, and disconnect cleanup — zero `muxId`/`terminalId`/`incarnation` fields.
