# Grid Pages API v2 contract

[Workspace, Page and Tab](index.md) · [Host API](../api.md) · [SHL-202](https://linear.app/shllai/issue/SHL-202) · [SHL-198](https://linear.app/shllai/issue/SHL-198)

API v2 is a clean-break contract for the one-Workspace-per-host model (`Host/Workspace -> Page -> Pane -> Tab`) and multiple independent host plan bindings. There is no v1 fallback, dual API, or alias routing once activated.

## Shared modules and fixtures

| Artifact | Path | Purpose |
|---|---|---|
| Go contract | `app/backend/internal/gridv2/` | Pure stdlib leaf package: IDs, reservation & cleanup interfaces, canonical formatter, domain types, paths, payloads, version negotiation, errors |
| Frontend TS contract | `app/frontend/src/types/grid-v2.ts` | Wire types, route builders, ID/URL validators, layout/selection helpers, compatibility check |
| Desktop TS contract | `app/desktop/src/grid-v2-contract.ts` | Electron-free TS contract types, validators, and compatibility check |
| Fixture manifest | `configs/fixtures/grid-v2/manifest.json` | Version constants, file index, and complete route catalog |
| ID fixtures | `configs/fixtures/grid-v2/ids.json` | Valid/invalid `host_`, `pg_`, `tab_`, `pane_`, `op_`, and qualified `plan_key` cases |
| Address fixtures | `configs/fixtures/grid-v2/addresses.json` | Canonical HTTPS FQDN formatting, no-origin fallback, and strict URL parsing cases |
| Version fixtures | `configs/fixtures/grid-v2/api-version.json` | `X-Grid-Api-Version: 2` guard and client–server compatibility matrix |
| Workspace fixtures | `configs/fixtures/grid-v2/workspace.json` | Canonical `ReconciledWorkspace` snapshots (with and without registered origin) and forbidden private-key audit list |
| Operation fixtures | `configs/fixtures/grid-v2/operations.json` | Request/response payloads for every layout, Tab, Page, and plan-binding operation |
| Error fixtures | `configs/fixtures/grid-v2/errors.json` | Complete closed `ErrorCode` -> HTTP status code and `APIError` wire envelopes |

## Identifiers

| Kind | Grammar | Visibility |
|---|---|---|
| Host (`host_`) | `^host_[0123456789abcdefghjkmnpqrstvwxyz]{12}$` | Public, durable host Workspace identity |
| Page (`pg_`) | `^pg_[0123456789abcdefghjkmnpqrstvwxyz]{12}$` | Public, durable Page identity |
| Tab (`tab_`) | `^tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$` | Public, single addressable unit for views, sends, CLI, MCP, links, and Operator bindings |
| Pane (`pane_`) | `^pane_[0-7][0123456789ABCDEFGHJKMNPQRSTVWXYZ]{25}$` | Strictly internal to `Page.layout` trees; never a public request parameter or user/agent address |
| Operation (`op_`) | `^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$` | Public idempotency key (default `op_<ULID>`) |
| Plan key | `<org_slug>:<project_slug>` (`^[a-z0-9][a-z0-9-]{0,62}:[A-Za-z0-9-]{1,64}$`) | Qualified Linear plan identity preventing cross-org collisions |

Public IDs (`host_`, `pg_`, `tab_`) are generated from `crypto/rand` using exact uniform 5-bit indexing into the 32-character lowercase Crockford Base32 alphabet (60 random bits, zero modulo bias; excludes `i`, `l`, `o`, `u` and rejects uppercase). Old `ws_`, `stk_`, `sfc_`, `res_` prefixes and 26-char public ULIDs are rejected. Private engine/terminal IDs (`mux_id`, `terminal_id`, `incarnation`, `last_incarnation`) never appear on the wire.

## Canonical Tab address

The server runs the single shared formatter `gridv2.FormatTabAddress(registeredHTTPSOrigin, tabID)` and returns `canonical_url` on Tab and resolve responses:

- **Registered HTTPS FQDN origin present**: `https://<fqdn>[:port]/tab_<12>`. Scheme is strictly `https`. Hostname must be a valid lowercase DNS FQDN (at least two RFC 1123 labels, non-numeric TLD). IPv4/IPv6 literals, single-label short names, local aliases, userinfo, path prefixes, relays, queries, and fragments are rejected. Default port `:443` is omitted.
- **Single trusted origin lifecycle & precedence**: The host resolves one validated HTTPS FQDN origin in strict order: (1) explicit `canonical_origin` in `~/.config/grid/config.yaml` (or `POST /api/settings`, live without restart; removing it returns to discovery; invalid explicit values fail visibly with `400` on `POST /api/settings`, non-zero startup exit on `gridd`/`grid serve`, and fail-closed reload logging), (2) ready embedded `tsnet` URL (`state == "ready"`), (3) none. Grid has [no system Tailscale dependency](../hosts.md#local-access-and-tailscale). Every origin transition (startup stale-value clear, delayed readiness, enable, rename, disable, override, or removal) atomically reconciles `workspace.canonical_origin` (bumping `workspace.rev` on change) before broadcasting `event: tailscale` on `/ws/state` so `/api/health`, `grid whoami`, `state.db`, Tab URLs, `GET /tab_<12>`, `GET /api/grid/resolve`, and connected clients stay synchronized without restart and never infer trust from request headers.
- **No registered origin**: `canonical_url` is omitted and clients expose only the bare `tab_<12>` ID (`TabAddress.Display()` / `getTabDisplayAddress`).
- **Browser-to-desktop handoff & routing**: Headless `gridd` serves minimal HTML on `GET /tab_<12>` with **Open in Grid** (`grid://open?url=<percent-encoded-canonical-HTTPS-URL>` built solely from the server's trusted `CanonicalOrigin` and validated `tab_<12>`) and **Download Grid**, rejecting arbitrary query parameters (`400`). Grid.app (`app/desktop`) and the web SPA (`^/tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$`) revalidate canonical URLs strictly against registered host origins without active-host fallback (`SHL-187`).

## API version negotiation (`X-Grid-Api-Version: 2`)

- `GET /api/health` advertises `{ "current": 2, "min": 2, "max": 2, "header": "X-Grid-Api-Version" }` and is never blocked so clients can always diagnose mismatches. `HEAD` and `OPTIONS` are likewise exempt.
- Every mutating `/api/*` request (`POST`) MUST send `X-Grid-Api-Version: 2`.
- Repeated, empty, non-decimal, zero, negative, or overflowing header values return `400 Bad Request` (`code: "invalid_api_version"`).
- Missing header on a mutating `/api/*` request, or any explicit version outside `2..2` (such as `1` or `3`) on any non-health `/api/*` request, returns `426 Upgrade Required` (`code: "incompatible_api_version"`).
- Incompatible `state.db` schema versions (anything other than schema v3) fail closed with `426 Upgrade Required` (`code: "incompatible_schema_version"`) without modifying the database.

## CAS revision and idempotent `op_id`

- Every mutation request carries `expected_rev` (CAS against the host Workspace `rev`, starting at 1) and an optional `op_id`.
- On CAS mismatch, the server rejects with `409 Conflict` (`code: "rev_conflict"`, `current_rev`).
- When `op_id` matches a previously committed operation with the identical payload digest, the server returns `200 OK` with `idempotent_replay: true` and the original result without re-executing side effects.
- Reusing an `op_id` with a different payload digest returns `409 Conflict` (`code: "idempotency_conflict"`).
- Uncertain outcomes can be reconciled via `GET /api/grid/ops/{opId}` (`status: "committed" | "in_flight" | "unknown"`).

## Closed Tab kinds and operations

The closed `TabKind` set is `"terminal" | "webview" | "plan" | "settings"`. Each Tab carries at most one matching kind spec (`terminal`, `webview`, `plan`, `settings`). `kind` is immutable after creation.

- **Selection**: Host-scoped `WorkspaceSelection` (`selected_page_id`, `focused_tab_id`, `visible_tab_ids`) derived from `WorkspaceDoc` without exposing `pane_<ULID>`.
- **Placement (`TabPlacement.mode`)**: `"solo"` (new solo Page), `"top_left"` (deterministic `children[0]` leaf Pane on `page_id` — used by Page-row `+`, CLI, agents, and plan spawns), `"focused"` (Page's focused Pane with top-left fallback — used by `⌘T`), or `"tab_pane"` (Pane containing `anchor_tab_id`).
- **Split (`POST /api/grid/tabs/{tabId}/split`)**: Splits the Pane containing `{tabId}` along `dir` (`"h" | "v"`), `side` (`"before" | "after"`), optional `ratio` in `(0, 1)`, placing a new Tab in the sibling Pane.
- **Terminal working directory**: New terminal Tabs resolve their starting directory on the target host's filesystem by choosing the first existing absolute directory (with `~` expanded against the host's home directory): (1) explicit `tab.terminal.spawn.cwd` (preserving intentional `/`), (2) the live current working directory of the source terminal Tab at launch time via host `gmuxd` details (`split` anchor, `tab_pane` anchor, `focused` pane active Tab, or `top_left` pane active Tab; workspace-level `POST /api/grid/pages`, `solo` placement, non-terminal sources, and unavailable terminals fall through), (3) `workspace.default_cwd`, and (4) the host user's home directory. Deleted paths and regular files fall through; if no candidate is a valid directory, the server fails closed with `400 invalid_request` instead of inheriting the daemon's working directory.
- **Automatic vs explicit Tab and Page titles**: Durable stored `pages.title` and `tabs.title` distinguish automatic titles (`""`) from explicit/manual titles (any non-empty string) without schema changes or layout `rev` updates on process changes. Creating a terminal Tab or Page (including `MoveTab` `new_page`) without an explicit title stores `""`; explicit API/client titles and non-terminal kind defaults (`"Webview"`, `"Plan"`, `"Settings"`) are preserved verbatim. The shared display-name resolver (`gridv2.ResolveTabDisplayTitle` / `gridv2.ResolvePageDisplayTitle` in Go and `lib/grid-v2-display-name.ts` in TypeScript) resolves automatic terminal Tabs from reconciled terminal data in order: (1) known running agent name (`agent`, labels, or known CLI executable), (2) non-shell foreground executable basename (`foreground_comm`, never arguments or secrets), (3) current folder basename (`cwd`, falling back to `spawn.cwd`), (4) neutral `"Terminal"`. Automatic Pages follow their own selected Tab (the active Tab of their focused Pane, remembered independently for inactive Pages), recomputing on focus switch, move, or close; manually renamed Pages stay fixed, manually renamed Tabs supply their name to automatic Pages, and manual names survive `gridd` restarts even when matching a former default.
- **Move (`POST /api/grid/tabs/{tabId}/move`)**: Same-host layout transaction only (`mode: "new_page" | "page_top_left" | "tab_pane" | "split_tab"`). Preserves `tab_<12>`, live terminal/session, and plan/operator bindings. Supplying `target_host_id` != current `host_id` fails with `422 Unprocessable Entity` (`code: "cross_host_move_forbidden"`).
- **Close (`POST /api/grid/tabs/{tabId}/close`, `POST /api/grid/pages/{pageId}/close`)**: Explicit close only (no detach). Terminates only the closed terminal Tab(s), preserves sibling terminals and host `gmuxd`, atomically clears `workspace.host_operator_tab_id` (`cleared_host_operator: true`), affected `plan_bindings.operator_tab_id` (`cleared_operator_plan_keys`), and `plan_issue_links` (`deleted_issue_links`) in `TabBindingCleanupResult` inside the same SQLite transaction, and durably retires closed Page/Tab IDs. Post-commit reconciliation (`operator.ReconcileTabClose`) separately reconciles interrupted worker attempts and released Operator claims in `operator/state.yaml` without ever marking work succeeded. Closing a `plan` Tab removes only that view while keeping the plan binding and Plan Operator intact. Active terminal work may require `confirm_active_work: true` (`409 active_work_confirmation_required`).
- **Plan & Host Operator bindings (`POST /api/grid/workspace/operator`, `POST /api/grid/plan-bindings/operator`)**: Enforce `kind == "terminal"` (`400 invalid_request` for non-terminal Tabs), same-host ownership (`422 foreign_tab`, `404 not_found` with `retired`), CAS `expected_rev` + optional `expected_operator_tab_id` (`409 rev_conflict`), demote any prior Operator Tab without killing it, and return `previous_operator_tab_id` plus a compact `OperatorHandoffSummary` (best-effort delivered only when target Tab is idle/ready if `deliver_handoff: true`). `workspace.host_operator_tab_id` is stored as an additive column on `workspace` in schema v3 (`schema_version = 3` preserved).

## HTTP routes

Reads use `GET`; all mutations use `POST` and return `200 OK` on success (including idempotent replay).

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/health` | Host identity (`host_<12>`), server mode, `api` v2 range, capabilities |
| `GET` | `/api/grid/workspace` | Reconciled singleton host Workspace, Pages, Tabs, selection, plan bindings, host `engine` |
| `POST` | `/api/grid/workspace/update` | Update host Workspace metadata (`name`, `default_cwd`, `agent_preset`, `operator_root`) |
| `POST` | `/api/grid/workspace/select` | Update host-scoped Page/Tab selection (`page_id` and/or `tab_id`) |
| `POST` | `/api/grid/workspace/operator` | Assign, atomically take over, or clear (`""`) `workspace.host_operator_tab_id` (terminal Tab only) |
| `GET` | `/api/grid/resolve` | Resolve `tab_<12>` or canonical URL for this host to `ResolvedTab` |
| `GET` | `/api/grid/ops/{opId}` | Query durable operation receipt |
| `POST` | `/api/grid/pages` | Create a new solo Page with one initial Tab |
| `POST` | `/api/grid/pages/order` | Reorder `workspace.page_order` |
| `POST` | `/api/grid/pages/{pageId}/update` | Rename/update Page metadata |
| `POST` | `/api/grid/pages/{pageId}/layout/weights` | Update split weights by tree child-index `path` |
| `POST` | `/api/grid/pages/{pageId}/close` | Explicitly close a Page and all its Tabs with atomic binding cleanup |
| `POST` | `/api/grid/tabs` | Create a Tab using `placement` (`solo`, `top_left`, `focused`, `tab_pane`) |
| `GET` | `/api/grid/tabs/{tabId}` | Read one reconciled Tab |
| `POST` | `/api/grid/tabs/{tabId}/update` | Partial-merge update of Tab metadata / kind-mutable fields (`webview_url`, `viewport`, `section`) |
| `POST` | `/api/grid/tabs/{tabId}/split` | Split the Pane containing `{tabId}` with a new Tab |
| `POST` | `/api/grid/tabs/{tabId}/move` | Same-host atomic Tab move (`new_page`, `page_top_left`, `tab_pane`, `split_tab`) |
| `POST` | `/api/grid/tabs/{tabId}/close` | Explicitly close a Tab with atomic binding cleanup and ID retirement |
| `POST` | `/api/grid/tabs/{tabId}/respawn` | Explicitly respawn a lost/exited terminal Tab keeping its ID and placement |
| `POST` | `/api/grid/tabs/respawn-batch` | Bulk-respawn selected lost/exited terminal Tabs (`tab_ids`, optional `resume_agents`) preserving `tab_<12>` IDs, layouts, cwds, and Operator bindings with per-tab partial-failure results |
| `GET` | `/api/grid/terminals` | List reconciled terminal Tabs addressed by `tab_<12>` |
| `POST` | `/api/grid/terminals/{capture,send,await,kill}` | Terminal operations addressed strictly by `tab_<12>` |
| `GET` | `/api/grid/plan-bindings` | Enumerate host `plan_bindings` and plan-scoped `plan_issue_links` |
| `POST` | `/api/grid/plan-bindings/bind` | Bind a qualified `plan_key` with optional `operator_tab_id` and `operator_root` |
| `POST` | `/api/grid/plan-bindings/unbind` | Scoped unbind for one `plan_key` |
| `POST` | `/api/grid/plan-bindings/operator` | Assign, atomically take over (`expected_operator_tab_id`, `handoff_note`, `deliver_handoff`), or clear (`""`) `operator_tab_id` |

## Error codes and HTTP status mapping

Every non-2xx API v2 response uses the `APIError` JSON envelope (`code`, `error`, plus optional structured context fields such as `current_rev`, `api`, `client_api_version`, `stored_schema_version`, `supported_schema_version`, `host_id`, `target_host_id`, `op_id`, `tab_id`, `plan_key`, `retired`).

| `code` | HTTP status | Meaning |
|---|---|---|
| `invalid_request` | `400` | Malformed JSON, invalid ID, enum, placement, layout, or plan key |
| `invalid_api_version` | `400` | Malformed, empty, non-positive, overflowing, or repeated `X-Grid-Api-Version` |
| `unauthorized` | `401` | Missing or invalid `GRID_API_TOKEN` |
| `not_found` | `404` | Unknown Page, Tab, Plan binding, or durably retired Tab ID |
| `rev_conflict` | `409` | CAS `expected_rev` mismatch (returns `current_rev`) |
| `idempotency_conflict` | `409` | Same `op_id` reused with a different request digest |
| `active_work_confirmation_required` | `409` | Explicit terminal close with active work requires `confirm_active_work: true` |
| `plan_already_bound` | `409` | Conflicting bind state for `plan_key` |
| `stale_target` | `409` | Live terminal target incarnation changed internally |
| `cross_host_move_forbidden` | `422` | Move targeted a different host (`target_host_id != host_id`) |
| `foreign_tab` | `422` | Plan operator or operation referenced a Tab not owned by this host |
| `incompatible_api_version` | `426` | Missing (on write) or unsupported `X-Grid-Api-Version` (requires `2`) |
| `incompatible_schema_version` | `426` | Store schema version is not `3` (refused without modifying DB) |
| `store_corrupt` | `500` | Corrupt durable store state |
| `id_reservation_exhausted` | `500` | Public ID collision retries exceeded budget |
| `engine_unavailable` | `503` | Host `gmuxd` engine or store temporarily unavailable |

## Published Go transaction interfaces (`grid/internal/gridv2`)

To enable parallel implementation of schema v3 layout (`SHL-204`) and multi-plan bindings (`SHL-203`) before cutover (`SHL-206`), `internal/gridv2` publishes four narrow transaction boundaries:

- `SQLTx`: minimal `ExecContext` / `QueryContext` / `QueryRowContext` interface satisfied directly by `*sql.Tx`.
- `IDReserver` / `IDRetirer` / `IDRegistry` + `AllocateID(ctx, tx, kind, reserver, opts...)`: generates uniform random public IDs, validates them, retries `ErrIDCollision` (covering both active and durably retired IDs) up to `DefaultMaxIDReservationAttempts` (16), and aborts immediately on non-collision errors or cancellation.
- `TabBindingCleaner`: `CleanupTabBindingsTx(ctx, tx, tabID) (TabBindingCleanupResult, error)` — implemented by `SHL-203`, invoked atomically inside `SHL-204`'s Tab/Page close transaction, and wired at startup by `SHL-206` (`NopTabBindingCleaner` available for isolated tests).
- `SchemaInitializer`: `InitSchemaTx(ctx, tx) error` — allows plan tables to initialize inside the same fresh schema v3 transaction.
