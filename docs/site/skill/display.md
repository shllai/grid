# Grid skill: display

Depth for one job: **putting visual content in front of the user** — a generated HTML report, a diagram, a dev server — from inside a workspace Grid manages. This is a static topic page (`grid skill display`); the [core bundle](../skill.md) covers when to reach for Grid at all. Everything here is byte-identical on every invocation; live values are symbolic — resolve the server URL at use-time with `grid url`.

Gate first, as always — Grid is optional and may be absent:

```sh
command -v grid >/dev/null 2>&1 && [ -n "$TMUX_PANE" ] || exit 0
```

## `grid present` — the primary recipe

One verb resolves the target, serves it if needed, and attaches it to the web tile of YOUR OWN window:

```sh
grid present ./mock.html              # a file — served live, attached
grid present ./dist/                  # a directory (index.html default)
grid present :5173                    # a port already serving → /proxy/5173/
grid present http://localhost:8080/x  # same, rewritten to /proxy/8080/x
grid present "$(grid url)/path"       # same local Grid origin → /path
grid present "$(grid whoami -q)/path" # same canonical Tailscale origin → /path
grid present https://example.com/app  # external URL — attached verbatim
```

The resolved URL prints to stdout (relative for `/present` and `/proxy` targets, absolute for external URLs); diagnostics go to stderr. Exit codes: `0` success, `1` operational failure (not in tmux, file missing, port not listening), `2` usage.

**`grid present` now opens the tile for the user** — it is an alias of `grid tab web add <target> --show`: the web surface is added to the tab's `@rk_win_layout` when absent (a full 3-tile layout yields its last slot) and the added tab is selected. When the user may be away, nudge them additionally:

```sh
grid present ./mock.html --notify            # message: "presenting mock.html"
grid present ./mock.html --notify "report ready"
```

The notify send is fail-silent (like `grid notify`) — never branch on it. On tailnet hosts where `canonicalUrl` is ready (explicit `canonical_origin` or embedded `tsnet`), `grid present --notify` and agent-link push notifications carry the canonical HTTPS Tab URL (`https://<fqdn>[:port]/tab_<12>` for Grid Pages, or `<canonicalUrl>/{server}/{N}` for optional tmux tabs) so they open cleanly on phones and tailnet devices.

## Browser opens from agent panes

Use `grid browse https://example.com/report` to open a link in your own tab's web
strip. The tile shows the selected URL immediately. The viewer can select
**Show** in the toast or **Link: Show last agent link** in the command palette
to jump to your tab. With no viewer subscribed to the tmux server, the daemon
sends a push that links back to the tab.

`grid agent setup` installs `grid-browser` and sets `BROWSER=grid-browser` for new
shells. It also installs an `xdg-open` shim on Linux. Tools that honor `BROWSER`
or call the Linux shim route HTTP, HTTPS and local `file://` URLs through
`grid browse`. Plaintext loopback URLs and `:PORT` use the existing port proxy.
Bare paths, opener flags and other schemes go to the platform opener, as do
opens outside covered panes or when the daemon cannot be reached. JavaScript
and data URLs are refused. On macOS, tools that call `/usr/bin/open` directly
still open on the host.

The browser tile offers **Open in browser** when a site refuses iframe
embedding. The desktop app's default Chromium engine renders the page in the
tile. A full strip keeps its existing tabs and sends a notification with the
link. The full target also prints to the agent's stderr so it remains available
when a push preview is shortened.

## Iteration

- **Re-present is the refresh verb** — re-running `grid present` on the same file/dir target bumps a cache-buster in the attached URL, so an open web tile re-navigates.
- File/dir targets serve from the LIVE filesystem — a plain browser reload already sees your edits; re-present only when the tile must re-navigate.

## Attach vs. standalone window

Default attaches to your own window — a window's web content is an indexed family (`@rk_win_web_1` first), so `grid present` appends a new tab when the window already has one. Use `--window` for the residual cases:

- an **external URL with no owning pane** (you are presenting something unrelated to your work),
- content that deserves its own **standalone tab identity**.

```sh
grid present --window https://staging.example.com   # name from the host
grid present --window=report ./dist/                # explicit name
```

`--window` spawns a new tmux window in your session carrying `@rk_win_layout=web` (the web tile leads) with the target as `@rk_win_web_1`.

## Follow-up moves — `grid tab`

`grid present` is sugar over the `grid tab` family; the same verbs drive the follow-up:

```sh
grid tab url                     # print this tab's canonical URL (--short for [host/]server/@N, --pane for #%P)
grid tab url web/2               # canonical URL of web tab 2 (<origin>/{server}/{N}#web/2)
grid tab web ls                  # the strip: index, '*' on active, url (--json for machines: {"ok":true,"result":{…}})
grid tab web select 2            # switch the tile to tab 2 (also @N/web/2 or https://…/{server}/{N}#web/2)
grid tab web rm 2                # drop tab 2; slots above shift down
grid tab layout                  # print the effective layout (unset ⇒ tty)
grid tab layout 'h(tty,web)'     # set it (tree form; a legacy split-h:tty,web string still parses); --add/--rm/--promote/--cycle mutate through the verbs
```

Address another tmux tab or web tab with a leading `@N`, a tmux tab/surface URL (`https://…/{server}/{N}[#web/<n>]`), or slash shorthand (`[host/]{server}/@N[/web/<n>]`) — e.g. `grid tab web ls grid/@5`; `-L <server>` names a foreign server when using bare `@N`. For Grid Pages, create a standalone `webview` Tab directly with `grid grid tab create --kind webview --url <url> --json` and share its canonical `https://<fqdn>[:port]/tab_<12>` link. Depth: `grid tab --help`, [`grid skill address`](address.md).

## Proxy & preserved resource endpoints

Reach a local service through `gridd` using the proxy path (and `/code/*`, `/present/*`, `/files/*` remain preserved on `gridd` and routed cleanly by `Grid.app`):

```
/proxy/{port}/...
```

A service on port 8080 is available at `/proxy/8080/`. The **relative** form works from the frontend against whatever origin the user is on — packaged `Grid.app` (`grid-app://ui/` bound to the host origin) or a dev browser — so never compose an absolute `{server_url}/proxy/...`; hand the frontend the relative path and let it resolve. `grid present :8080` and `grid present http://localhost:8080/...` derive this form for you.

## Conventions

### Tmux user options

- `@rk_win_web_<n>` — the window's web-tab family (n = 1..16, dense): the attached web content the web tile shows; `@rk_win_web_active` is the 1-based tab the tile renders.
- `@rk_win_web_<n>_root` — the absolute serve root for a file/dir target held in slot n, resolved by the content-keyed `/present/<server>/<roothash>/...` route (the legacy `/present/<windowId>/<n>/...` form keeps serving for compat); set by `grid present` for file/dir targets. The URL survives slot renumbering and window kill while any window on the server still declares the root.
- `@rk_win_layout` — the surface layout tree (e.g. `web`, `h(tty,web)`; legacy `<shape>:<surface,...>` strings still parse); empty renders the default terminal. `grid present --window` sets `web` on the new window; `grid present` on your own window adds `web` to the layout when absent (`--show` semantics).

The retired `@rk_win_url` / `@rk_win_lens` / `@rk_win_present_root` are accepted only via compat (translated onto the family). Legacy option names (`@rk_type`, `@rk_url`, `@rk_note`) are still read for now.

### SSE reactivity

Changes to tmux window options are picked up automatically by `gridd` via state socket polling — no manual refresh, no API call.

### Window lifecycle

Killing a tmux window kills the backing process. No separate cleanup step is needed.

## Appendix: the manual recipe (older installs)

On an install too old to have `present`, spawn an iframe window by hand. Serve the content yourself (e.g. `python3 -m http.server --bind 127.0.0.1 <port> -d <dir> &`), then:

```sh
tmux new-window -n <name>
tmux set-option -w @rk_win_layout web
tmux set-option -w @rk_win_web_1 /proxy/<port>/<filename>
tmux set-option -w @rk_win_web_active 1
```

Change the page later by re-setting `@rk_win_web_1`. Every step SHALL fail silently if its prerequisite is unavailable (Grid missing, port in use, server fails to start) — skip the remaining steps without surfacing an error.
