# Grid skill: display

Depth for one job: **putting visual content in front of the user** — a generated HTML report, a diagram, a dev server — in a Grid Pages v2 webview Tab. This is a static topic page (`grid skill display`); the [core bundle](../skill.md) covers when to reach for Grid at all. Everything here is byte-identical on every invocation; live values are symbolic — resolve the server URL at use-time with `grid url`.

Gate first, as always — Grid is optional and may be absent:

```sh
command -v grid >/dev/null 2>&1 && [ -n "${GMUX_TERMINAL_ID-}" ] || exit 0
```

## `grid present` — the primary recipe

One verb resolves the target, serves it if needed, and opens it as a Grid v2 webview Tab on your calling Page (or the explicitly targeted Page):

```sh
grid present ./mock.html              # a file — served live via /present/<host_id>/<hash>/mock.html
grid present ./dist/                  # a directory (index.html default)
grid present :5173                    # a port already serving → /proxy/5173/
grid present http://localhost:8080/x  # same, rewritten to /proxy/8080/x
grid present "$(grid url)/path"       # same local Grid origin → /path
grid present "$(grid whoami -q)/path" # same canonical Tailscale origin → /path
grid present https://example.com/app  # external URL — attached verbatim
```

The resolved URL prints to stdout (relative for `/present`, `/proxy`, and same-origin `/path` targets, absolute for external URLs); pass `--json` for `{url, tab_id, page_id, host_id, canonical_url, reused}`. Diagnostics go to stderr. Exit codes: `0` success, `1` operational failure (file missing, port not listening, daemon unreachable), `2` usage.

When the user may be away, nudge them additionally:

```sh
grid present ./mock.html --notify            # message: "presenting mock.html"
grid present ./mock.html --notify="report ready"
```

The notify send is fail-silent (like `grid notify`) — never branch on it. On tailnet hosts where `canonicalUrl` is ready (explicit `canonical_origin` or embedded `tsnet`), `grid present --notify` carries the canonical HTTPS Tab URL (`https://<fqdn>[:port]/tab_<12>`) so it opens cleanly on phones and tailnet devices.

## Host-aware placement

- Explicit placement flags are always respected:
  - `--page <pg_id>` places the webview Tab on that Page on the resolved host Workspace.
  - `--solo` opens the webview Tab on a brand-new solo Page (`--title <name>` sets the Page/Tab title).
  - `--anchor <tab_id>` places the webview Tab in the Pane containing `<tab_id>`.
- When no placement flag is given, Grid uses the verified caller Page on the local host (from `$GMUX_SOCKET` and `$GMUX_TERMINAL_ID`), else the target Workspace's selected or first Page (or a new solo Page when empty). A Page is **never** reused across hosts (including when `--host <remote>` is set).
- Re-running `grid present` on the same target within the same Page refreshes and focuses the existing webview Tab idempotently (bumping `?v=` for `/present/` targets) without duplicating Tabs.

```sh
grid present --solo https://staging.example.com             # new solo Page (name from host)
grid present --solo --title report ./dist/                  # new solo Page with explicit title
grid present --page pg_3mx8k4qp9w2d https://example.com/app # explicit Page placement
```

## Browser opens from agent terminals (shim-internal)

`grid agent setup` installs `grid-browser` and sets `BROWSER=grid-browser` for new
shells. It also installs an `xdg-open` shim on Linux. Tools that honor `BROWSER`
or call the Linux shim route through the hidden shim-internal `grid present open`
entry point — agents and users never invoke it directly (always use `grid present <target>`).
HTTP, HTTPS, local `file://` URLs, and `:PORT` targets open as a webview Tab in
the calling Grid Page.

Bare paths, opener flags, multi-argument invocations, and other schemes fall
through to the platform opener, as do opens outside a verified Grid terminal or
when `gridd` is unreachable. `javascript:` and `data:` URLs are always refused.
On macOS, tools that call `/usr/bin/open` directly still open on the host.

## Iteration

- **Re-present is the refresh verb** — re-running `grid present` on the same file/dir target bumps the `?v=` cache-buster in the webview Tab's URL, so the tile re-navigates.
- File/dir targets serve from the LIVE filesystem — a plain reload already sees your edits; re-present only when the tile must re-navigate.

## Follow-up moves — `grid tab`

Create, inspect, and share webview and terminal Tabs directly on Grid Pages v2:

```sh
grid tab url                                                    # print this Tab's canonical URL (--short for bare tab_<12>)
grid tab list --json                                            # list Tabs on the host Workspace
grid tab create --kind webview --url https://example.org --json # open a standalone webview Tab on the caller/selected Page
grid tab show tab_<12> --json                                   # inspect one reconciled Tab
```

For Grid Pages, create a standalone `webview` Tab directly with `grid tab create --kind webview --url <url> --json` and share its canonical `https://<fqdn>[:port]/tab_<12>` link. Depth: `grid tab --help`, [`grid skill address`](address.md).

## Proxy & preserved resource endpoints

Reach a local service through `gridd` using the proxy path (and `/code/*`, `/present/*`, `/files/*` remain preserved on `gridd` and routed cleanly by `Grid.app`):

```
/proxy/{port}/...
```

A service on port 8080 is available at `/proxy/8080/`. The **relative** form works from the frontend against whatever origin the user is on — packaged `Grid.app` (`grid-app://ui/` bound to the host origin) or a dev browser — so never compose an absolute `{server_url}/proxy/...`; hand the frontend the relative path and let it resolve. `grid present :8080` and `grid present http://localhost:8080/...` derive this form for you.
