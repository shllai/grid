# Grid skill: address

Depth for one job: **addressing hosts, workspaces, tabs, panes, surfaces, and web tabs** across packaged `Grid.app`, browsers, CLI, and MCP. This is a static topic page (`grid skill address`); the [core bundle](../skill.md) covers when to reach for Grid at all. Everything here is byte-identical on every invocation.

## Grid Pages v2 canonical addressing (primary)

Grid Pages v2 uses a single public Tab identity across Grid.app, CLI, MCP, plans, and shared links:

- **Host ID**: `host_<12>` (durable singleton per-host Workspace identity; lowercase Crockford Base32)
- **Page ID**: `pg_<12>` (a split layout Page inside one host Workspace; creating a standalone Tab creates a solo Page)
- **Tab ID**: `tab_<12>` (the sole public unit for `terminal`, `webview`, `plan`, and `settings` Tabs, plan bindings, CLI, and MCP)
- **Canonical HTTPS Tab URL**: `https://<fqdn>[:port]/tab_<12>` (single path segment, lowercase FQDN, default `:443` omitted; omitted when a host has no registered HTTPS origin — use bare `tab_<12>` locally). Origin precedence: explicit `canonical_origin` in `config.yaml` / `POST /api/settings` > ready embedded `tsnet` > active host `tailscale serve` > none (clearing `canonical_origin` returns to discovery; invalid values fail visibly).
- **Browser-to-desktop handoff**: headless `gridd` serves minimal HTML on `GET /tab_<12>` with **Open in Grid** (`grid://open?url=<percent-encoded-canonical-HTTPS-URL>`) and **Download Grid**. `grid://open` is strictly an internal OS launcher handoff — never expose `grid://` as a second shareable address.
- **Strict origin matching**: canonical HTTPS Tab URLs resolve strictly against registered remote HTTPS origins in `~/.config/grid/hosts.yaml` (`url`, verifying `host_id`) without falling back to `default_host` or the active host; bare `tab_<12>` stays usable when host context is unambiguous. Old `/<server>/<window>` app navigation is retired.
- **Retired prefixes rejected**: `ws_`, `stk_`, `sfc_`, `res_`, and internal `pane_<ULID>` (plus `/_grid/` prefixes) are never accepted as public addresses.

```sh
grid grid workspace show --json                                        # host_id, pages, tabs, plan_bindings
grid grid page create --title "Release" --kind terminal --json         # creates a solo Page + Tab
grid grid tab create --page pg_<12> --kind terminal --json             # lands in the Page's top-left Pane by default
grid grid tab create --page pg_<12> --kind plan --project <org:slug> --json   # opens a read-many Plan Tab
grid grid tab create --page pg_<12> --kind settings --section hosts --json    # opens a Settings Tab (Hosts section)
grid grid tab move tab_<12> --mode page_top_left --page pg_<12> --json # returns source_page_id, source_page_removed, target_page_id, tab
grid grid tab close tab_<12> --json                                    # terminates terminal + cleans up plan bindings atomically
grid grid resolve https://host.example.ts.net/tab_<12> --json          # resolves bare tab_<12> or canonical URL
grid tab url tab_<12>                                                  # prints https://<fqdn>[:port]/tab_<12> or bare tab_<12>
```

## Optional tmux substrate addressing

When operating optional tmux targets from the CLI or MCP, `grid mux` and `grid tab` also accept tmux URL and slash shorthand forms (note: `/<server>/<window>` browser navigation is retired in `Grid.app` — share `https://<fqdn>[:port]/tab_<12>` for Grid Pages Tabs):

| Level | Canonical URL | Slash shorthand | Bare local |
|-------|---------------|-----------------|------------|
| **Host** | `https://<host>` | `<host>/…` | — |
| **Workspace** | `https://<host>/{server}` | `{server}/…` | `-L {server}` |
| **Tab** | `https://<host>/{server}/{N}` | `[host/]{server}/@N` | `@N` / `=session:window` |
| **Pane** | `https://<host>/{server}/{N}#%P` | `[host/]{server}/%P` | `%P` |
| **Surface** | `https://<host>/{server}/{N}#<surface>` | `[host/]{server}/@N/<surface>` | `@N/<surface>` / `<surface>` |
| **Web tab** | `https://<host>/{server}/{N}#web/<n>` | `[host/]{server}/@N/web/<n>` | `@N/web/<n>` / `web/<n>` / `<n>` |

- `<surface>` ∈ `{tty, web, code, gui}`; `1 ≤ n ≤ 16`.
- Canonical URLs emit `/{server}/{N}` without `@`; parsers accept `/{server}/{N}`, `/{server}/@N`, and `/{server}/%40N` with exactly two path segments and no query string or userinfo.
- Invalid fragments: empty `#`, bare integer `#2` (require `#web/2`), non-`web` indices (`#code/1`, `#tty/1`, `#gui/1`), and pane+surface combos (`#%7/web`, `#tty/%7`).

## Discovery verbs

```sh
grid whoami -q                 # this host's canonical HTTPS origin (empty if local-only)
grid url                       # local config-derived bind origin (http://127.0.0.1:<port>)
grid tab url                   # canonical URL of your own tab
grid tab url --pane            # include #%P of your own pane (or agent pane)
grid tab url web/2             # own tab's web tab 2 -> <origin>/{server}/{N}#web/2
grid tab url @12/code --short  # slash shorthand -> [host/]{server}/@12/code
grid tab url --json            # {url, short, host, canonical, server, window, pane?, surface?, index?}
```

- `grid whoami` reports this machine's routable HTTPS identity (`configured`, `tsnet`, or `tailscale-serve`); `grid url` reads the local bind address (never a liveness probe).
- `grid tab url` resolves omitted `@N` (`tab url`, `tab url code`, `tab url web/2`, `tab url 2`) to the caller's own tab from `$TMUX_PANE` / `$TMUX`. `--pane` cannot combine with a surface ref (exit `2`).
- When neither `tsnet` nor `tailscale serve` is active (or `gridd` is stopped), `grid tab url` falls back to `http://127.0.0.1:<port>/…` with `"canonical": false` in `--json` — local-only, never routable across machines.

## Routing and security contract

- **Local fast-path (`IsSelf`)**: when a URL's origin or `[host/]` token matches this host, `grid` executes directly against local state/tmux (`-L <server>`) with **zero HTTP/MCP hop** — even when `gridd` is stopped.
- **Ad-hoc remote tmux HTTPS URLs**: `https://<peer>/{server}/{N}[#<frag>]` works directly for optional tmux CLI/MCP calls without prior `hosts.yaml` registration; Tailscale / HTTPS auth at the remote endpoint is the trust boundary (Grid Pages `https://<fqdn>[:port]/tab_<12>` URLs strictly require a registered host origin).
- **Host aliases (`[host/]{server}/…`)**: `host` resolves via `~/.config/grid/hosts.yaml` (`grid hosts list`) or local self-names; unknown aliases exit `2` before any network call.
- **Fail-closed conflict checks**: combining a target that carries a host or workspace with a conflicting `--host` or `-L`/`--server` flag exits `2` before any tmux or network call.
- **No transitive hops**: inside an MCP tool child (`GRID_MCP_TOOL_CHILD=1`), non-self targets exit `2` (`cross-host tab targets are not available inside an MCP tool call`).

## Verb compatibility matrix

| Verb family | Accepted targets | Surface / pane rules | Remote `/mcp` |
|---|---|---|---|
| `grid mux send\|await\|capture\|kill\|process` | Canonical URL, `[host/]{server}/(@N\|%P)`, `%P`, `@N`, `=sess:win` | `#tty` and `@N/tty` accepted (targets the tab's agent pane; rewritten to `@N` over `/mcp`). `#web`, `#code`, `#gui` rejected (exit `2`). | Yes |
| `grid tab show\|layout\|code\|web ls\|web add` | Canonical URL, `[host/]{server}/@N[/<surface>[/<n>]]`, `@N`, `=sess:win` | Bare `%P` without `@N` rejected (exit `2`). | Yes (except `tab color\|mark\|note\|flair\|owner`, local-only) |
| `grid tab web rm\|select\|mv` | Same + `#web/<n>`, `@N/web/<n>`, `web/<n>`, `<n>` | Requires a `web/<n>` slot `1..16` (exit `2` if missing). | Yes |

### Explicit non-URL surfaces

These commands do **not** take canonical URLs or `[host/]` prefixes:

- **`grid code exec --tab [@N]`**: local tmux tab target only (`@N` or omitted for own tab); remote targets exit `2`.
- **`grid cron add`**: uses `--role` / `--session` / `--pane` with `--target-server <server>` (separate flags, not a URL).
- **Raw MCP tools** (`send`, `capture`, `await`, `tab_layout`, `tab_web`, …): take separate `server` and `target` fields (`%N` or `@N[/<surface>[/<n>]]`) scoped to the connected host.

## `@N` live-handle lifetime

`@N` (and `/{server}/{N}`) is a **live tmux window handle**: it survives tab renames, reorders, group moves, and `gridd` restarts, and is unique per tmux server. It **resets** if the tmux server is killed or restored from a layout snapshot. Keep durable work identity in fab change IDs, git branches, and PR URLs, and resolve fresh URLs from `grid tab url` / `grid mux inventory --json`.
