# Grid skill: mux (terminal Tabs — `grid term`)

Depth for one job: **driving terminal Tabs (`kind: terminal`) over Grid Pages API v2** — delivering a message into another agent's terminal Tab, waiting for its response, capturing what a terminal is showing, listing terminal Tabs, terminating a PTY, and respawning lost or exited terminals. Each Grid host runs one Workspace and one lazy `gmuxd` engine that survives `gridd` restarts. This is a static topic page (`grid skill mux`); the [core bundle](../skill.md) covers when to reach for Grid at all. Everything here is byte-identical on every invocation.

## `grid term send` — deliver a message or keystroke to a terminal Tab

```sh
grid term send tab_7kf3m9x2qp4d "summarize the diff and report back"   # bare tab_<12>, literal message
grid term send tab_7kf3m9x2qp4d - < prompt.md                          # multi-line payload via stdin
grid term send https://grid-loom2.tail1234.ts.net/tab_7kf3m9x2qp4d "hi"  # canonical HTTPS Tab URL
grid term send tab_7kf3m9x2qp4d "yes, go ahead" --answer               # answer a WAITING agent's question
grid term send tab_7kf3m9x2qp4d --key Enter                            # send key names (no paste/probe)
```

**Targets**: bare `tab_<12>` (uses resolved host: `--host` > `default_host` > local) or canonical `https://<fqdn>[:port]/tab_<12>` (strictly matched against `~/.config/grid/hosts.yaml`; conflicting `--host` exits `2`). Do not pass raw local `$GMUX_TERMINAL_ID` values — those are local `gmuxd` PTY IDs used only for host-aware caller inference. An explicit target is always required — `grid term send` never infers a target. Depth: [`grid skill address`](address.md).

**The gate** (reads the target terminal's reconciled agent state):

| state | plain | `--answer` |
|-------|-------|------------|
| unknown | warn + send | warn + send |
| `idle` | send | send |
| `waiting` | refuse | send — this send IS the answer |
| `active` | refuse | refuse — never interrupt a working agent |

`--force` skips the gate (target existence is still validated). Refusals name the state on stderr and exit `1`.

**Delivery**: checks the composer for an unsent draft before pasting. An occupied composer refuses with `draft_present`. `--no-enter` stages text without submitting. `--raw` pastes directly without composer checks or Enter. On ambiguous timeout or connection drop, `grid term send` NEVER auto-replays — inspect with `grid term capture <tab_id>` before resending.

**stdout is one report line** (`delivered`, `staged`, `pasted`, or `sent`, plus the Tab ID; with `--await`, prints the await report word). `--json` emits `{"ok":true,"result":{"report","target","server","enter","await"?}}`. Exit codes: `0` success, `1` operational failure, `2` usage.

## `grid term await` — wait for a terminal Tab's agent state

```sh
grid term await tab_7kf3m9x2qp4d                          # block until idle
grid term await tab_7kf3m9x2qp4d --until idle,waiting     # wake on finish OR a question back
grid term await tab_7kf3m9x2qp4d --file /tmp/result.json  # OR-compose a file-appearance signal
grid term await tab_7kf3m9x2qp4d --after-active           # require observing active first
grid term await tab_7kf3m9x2qp4d --timeout 120            # give up waiting after 120s
```

**stdout is one report word**: the reached `--until` state (default `idle`), `file`, or `running` (timeout expired — exit `0`; observer-only timeout). `--json` emits `{"ok":true,"result":{"report","target"?,"elapsed_ms","hint"?}}`.

## Ask-and-wait in one call

```sh
grid term send tab_7kf3m9x2qp4d "review this plan" --await                  # deliver, then block for idle|waiting
grid term send tab_7kf3m9x2qp4d "review this plan" --await=idle --timeout 600
```

## `grid term capture` — read a terminal Tab's scrollback

```sh
grid term capture tab_7kf3m9x2qp4d                 # last 50 lines, header + content
grid term capture tab_7kf3m9x2qp4d --lines 200     # explicit line count
grid term capture --raw                            # own verified caller Tab, raw text only
grid term capture tab_7kf3m9x2qp4d --json          # JSON with metadata
grid term capture tab_7kf3m9x2qp4d --lines 20 --classify --json
```

With no target argument, `grid term capture` infers the caller's own terminal Tab ONLY when unambiguously verified against the resolved host and Workspace; otherwise it exits `2` requiring `<tab_id|canonical_url>`. `--json` and `--raw` are mutually exclusive; `--classify` scans the captured text for a pending prompt (`select_menu` and text prompt classes).

## `grid term kill` — terminate a terminal Tab's live PTY

```sh
grid term kill tab_7kf3m9x2qp4d
grid term kill tab_7kf3m9x2qp4d --force        # confirm terminating active/waiting agent work
```

Terminates the live PTY while preserving the Tab in its Page layout. Terminals with active or waiting agents are refused unless `--force` is passed. An explicit target is always required.

## `grid term respawn` — recreate a lost or exited terminal in place

```sh
grid term respawn tab_7kf3m9x2qp4d
grid term respawn tab_7kf3m9x2qp4d --json
```

Respawns a lost or exited terminal Tab while preserving its `tab_<12>` ID, canonical URL, and Page layout placement. For bulk restoration across lost terminals after an engine loss or reboot, use `grid tab restore --all [--resume]`.

## `grid term list` (alias `panes`) — enumerate terminal Tabs

```sh
grid term list                           # aligned table of terminal Tabs on the resolved host
grid term list --page pg_3mx8k4qp9w2d    # filter to one Page
grid term panes --json                   # JSON envelope with page_id, tab_id, canonical_url, state, command, cwd, agent_state
```

### Run on another machine with `--host` or canonical URLs

List terminal Tabs on another host with `grid term list --json --host build-1`, or pass a canonical Tab URL (`https://<fqdn>[:port]/tab_<12>`) directly to `send`/`await`/`capture`/`kill`/`respawn` without `--host`. All `grid term` commands talk directly over the Grid Host HTTP API and work on headless hosts with MCP disabled.

## Gotchas

- Destructive or mutating terminal operations (`send`, `kill`, `respawn`) NEVER infer a target from caller context or Page fallback.
- `--answer` and `--force` are mutually exclusive; `--await` cannot combine with `--no-enter` or `--raw`.
- Local waits default to 300s (`--timeout 0` indefinite); over MCP, `await` is bounded to 1–40s (default 40s).
