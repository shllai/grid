# Grid skill: address

Depth for one job: **addressing hosts, Workspaces, Pages, and Tabs** across packaged `Grid.app`, browsers, CLI, and MCP. This is a static topic page (`grid skill address`); the [core bundle](../skill.md) covers when to reach for Grid at all. Everything here is byte-identical on every invocation.

## Grid Pages v2 canonical addressing

Grid Pages v2 uses a single public Tab identity across `Grid.app`, CLI, MCP, plans, and shared links:

- **Host ID**: `host_<12>` (durable singleton per-host Workspace identity; lowercase Crockford Base32)
- **Page ID**: `pg_<12>` (a split layout Page inside one host Workspace; creating a standalone Tab creates a solo Page)
- **Tab ID**: `tab_<12>` (the sole public unit for `terminal`, `webview`, `plan`, and `settings` Tabs, plan bindings, CLI, and MCP)
- **Canonical HTTPS Tab URL**: `https://<fqdn>[:port]/tab_<12>` (single path segment, lowercase FQDN, default `:443` omitted; omitted when a host has no registered HTTPS origin — use bare `tab_<12>` locally). Origin precedence: explicit `canonical_origin` in `config.yaml` / `POST /api/settings` > ready embedded `tsnet` > none (clearing `canonical_origin` returns to embedded Tailscale discovery; invalid values fail visibly).
- **Browser-to-desktop handoff**: headless `gridd` serves minimal HTML on `GET /tab_<12>` with **Open in Grid** (`grid://open?url=<percent-encoded-canonical-HTTPS-URL>`) and **Download Grid**. `grid://open` is strictly an internal OS launcher handoff — never expose `grid://` as a second shareable address.
- **Strict origin matching**: canonical HTTPS Tab URLs resolve strictly against registered remote HTTPS origins in `~/.config/grid/hosts.yaml` (`url`, verifying `host_id`) without falling back to `default_host` or the active host; bare `tab_<12>` stays usable when host context is unambiguous. Old `/<server>/<window>` app navigation is retired.
- **Retired prefixes rejected**: `ws_`, `stk_`, `sfc_`, `res_`, and internal `pane_<ULID>` (plus `/_grid/` prefixes) are never accepted as public addresses.
- **Local `gmux` terminal IDs are not Tab IDs**: `$GMUX_TERMINAL_ID` + `$GMUX_SOCKET` identify a local PTY inside `gmuxd` and are used solely by Grid's host-aware caller resolver on the local host. Always address Grid commands and peers by `tab_<12>` or `https://<fqdn>[:port]/tab_<12>`.

```sh
grid workspace show --json                                        # host_id, pages, tabs, plan_bindings
grid page create --title "Release" --kind terminal --json         # creates a solo Page + Tab
grid tab create --page pg_<12> --kind terminal --json             # lands in the Page's top-left Pane by default
grid tab create --page pg_<12> --kind plan --project <org:slug> --json   # opens a read-many Plan Tab
grid tab create --page pg_<12> --kind settings --section hosts --json    # opens a Settings Tab (Hosts section)
grid tab move tab_<12> --mode page_top_left --page pg_<12> --json # returns source_page_id, source_page_removed, target_page_id, tab
grid tab close tab_<12> --json                                    # terminates terminal + cleans up plan bindings atomically
grid tab resolve https://host.example.ts.net/tab_<12> --json      # resolves bare tab_<12> or canonical URL
grid tab url tab_<12>                                             # prints https://<fqdn>[:port]/tab_<12> or bare tab_<12>
grid op <op_id> --json                                            # hidden receipt lookup after an interrupted mutation
```

## Discovery verbs

```sh
grid whoami -q                 # this host's canonical HTTPS origin (empty if local-only)
grid url                       # local config-derived bind origin (http://127.0.0.1:<port>)
grid tab url                   # canonical URL of your own verified caller Tab
grid tab url --short           # bare tab_<12> ID of your own verified caller Tab
grid tab url --json            # {url, short, host, host_id, page_id, tab_id, canonical}
```

- `grid whoami` reports this machine's routable HTTPS identity (`configured`, `tsnet`, or `local-only`); `grid url` reads the local bind address (never a liveness probe).
- `grid tab url` and `grid term capture` resolve an omitted target to the caller's own terminal Tab ONLY when `$GMUX_SOCKET` and `$GMUX_TERMINAL_ID` are unambiguously verified against the resolved target host and Workspace (never leaking local context into remote `default_host` or `--host` commands).
- `grid tab create` with implicit Page placement prefers the verified caller Page, then the target Workspace's selected Page, then the first Page, then a new solo Page if empty (`--page`, `--solo`, `--anchor`, `--focused` honor explicit overrides).

## Mutation recovery (`grid op`)

When an API v2 mutation times out or disconnects mid-flight, inspect its durable receipt with the hidden `grid op <op_id>` command before deciding whether to retry with the same `--op-id`:

```sh
grid op <op_id> --json    # status: committed | in_flight | unknown
```

## Routing and security contract

- **Target host first**: `--host` > verified `default_host` in `~/.config/grid/hosts.yaml` > local daemon. Promoted commands (`workspace`, `page`, `tab`, `term`, `op`) talk directly to the Grid Host HTTP API and work on headless hosts with `/mcp` disabled (`capabilities.mcp: false`).
- **Fail-closed conflict checks**: combining a canonical HTTPS Tab URL with a conflicting `--host` exits `2` before any network call.
- **No transitive hops**: inside an MCP tool child (`GRID_MCP_TOOL_CHILD=1`), `--host` exits `2` and `default_host` is ignored so tool calls stay strictly on the local host.

## Verb compatibility matrix

| Verb family | Accepted targets | Host API / headless |
|---|---|---|
| `grid workspace show\|update\|select` | Host-scoped (no Tab target) | Direct Grid API v2 |
| `grid page list\|create\|update\|order\|weights\|close` | `pg_<12>` | Direct Grid API v2 |
| `grid tab list\|show\|create\|update\|split\|move\|close\|restore\|url\|resolve` | `tab_<12>` or `https://<fqdn>[:port]/tab_<12>` | Direct Grid API v2 |
| `grid term send\|await\|capture\|kill\|list\|respawn` | `tab_<12>` or `https://<fqdn>[:port]/tab_<12>` (`kind: terminal`) | Direct Grid API v2 |
| `grid op <op_id>` (hidden) | `op_id` receipt lookup | Direct Grid API v2 |

### Explicit non-URL surfaces

- **`grid cron add`**: uses `--role` / `--session` / `--pane` with `--target-server <server>`.
- **Raw MCP tools** (`grid_workspace`, `grid_resolve`, `grid_page_create`, `grid_tab_create`, `grid_tab_move`, `grid_tab_close`, `panes`, `capture`, `send`, `answer`, `await`, `kill`): scoped to the connected host (`tab_<12>` / `pg_<12>`).
