# Grid skill: mux

Depth for one job: **driving panes from the substrate** — creating scratch tmux servers, delivering a message into another agent's pane, waiting for its response, inspecting what a pane is showing, checking what runs in it, and removing it — from inside a workspace Grid manages (each Grid host runs one Workspace and one lazy `gmuxd` engine that survives `gridd` restarts; `grid mux` accepts Grid Pages `tab_<12>` targets and drives the optional tmux substrate). This is a static topic page (`grid skill mux`); the [core bundle](../skill.md) covers when to reach for Grid at all. Everything here is byte-identical on every invocation.

For own-pane workflows, gate with `command -v grid >/dev/null 2>&1 && [ -n "$TMUX_PANE" ] || exit 0`. Fleet inventory works outside a pane and needs only `grid`.

## `grid mux new` — create a scratch tmux server

```sh
grid mux new scratch1                    # detached server on socket scratch1
grid mux new scratch2 --ephemeral        # … and mark it @rk_srv_ephemeral 1
```

Creates a detached tmux server listening on socket `<name>` with one session named `<name>`, through Grid's server-birth path (sanitized environment, home-anchored CWD). This is the sanctioned way to create a scratch server — never improvise with raw `tmux -L <name> new-session`. `--ephemeral` marks the new server `@rk_srv_ephemeral 1` before the command returns: the server opts out of layout-snapshot coverage and into the `grid mux reap --ephemeral` bulk-cleanup sweep. If the mark fails, the just-created server is killed.

**Collision**: a live server already answering on `<name>` refuses (exit 1, nothing touched); a dead or stale socket proceeds. stdout carries one report line: `created <name>` (`--json` prints `{"report":"created","server","ephemeral"}`). Inspect layout snapshots with `grid mux snapshot list [<server>] [--json]`.

## `grid mux send` — deliver a message to an agent

```sh
grid mux send %5 "summarize the diff and report back"   # pane target, literal message
grid mux send %5 - < prompt.md                          # multi-line payload via stdin
grid mux send @3 "hi"                                   # window target → its agent pane
grid mux send https://grid-loom2.tail1234.ts.net/tab_7kf3m9x2qp4d "hi"  # Grid Pages canonical Tab URL or bare tab_<12>
grid mux send =work:editor "hi"                         # exact session:window
grid mux send %5 "yes, go ahead" --answer               # answer a WAITING agent's question
grid mux send %5 --key Enter                            # raw tmux key names (no paste/probe)
```

**Targets**: Grid Pages `tab_<12>` and `https://<fqdn>[:port]/tab_<12>`, optional tmux URLs (`https://…/{server}/{N}[#%P]`, plus `#tty`), slash shorthand (`[host/]{server}/@N[/tty]`, `[host/]{server}/%N`), `%N` (pane), `@N` (window — resolves to the pane carrying `@rk_pane_agent_state`, else active pane), and `=session:window` (exact; bare `session:window` rejected). Non-`tty` surface targets (`#web`, `#code`, `#gui`) exit `2`. `-L <server>` targets another tmux server (default: `$TMUX`). Self-targeting URLs (`IsSelf`) run locally with zero HTTP hop; remote URLs/hosts dispatch over `/mcp` (`#tty` rewrites to `@N`); conflicting `--host`/`-L` exits `2`. Depth: [`grid skill address`](address.md).

**The gate** (reads the target's `@rk_pane_agent_state`):

| state | plain | `--answer` |
|-------|-------|------------|
| unknown (no/unparseable state) | warn + send — the warning names a non-shell foreground (… foreground process `htop` running; sending ungated) | warn + send (same naming) |
| `idle` | send | send |
| `waiting` | refuse | send — this send IS the answer |
| `active` | refuse | refuse — never interrupt a working agent |

`--force` skips the gate (existence still checked). Refusals name the state on stderr, exit 1. Every delivery — text paste and `--key` sends alike, including `--force` — first clears an active pane mode (probes `#{pane_in_mode}`, one `send-keys -X cancel`; a scrolled pane's copy-mode would otherwise eat the bytes — no manual `copy-mode -q` needed); a guard failure aborts before anything is delivered (exit 1).

**Delivery** checks the composer for an unsent draft before pasting, including with `--force`. An occupied composer refuses with `draft_present`. Submit or clear the draft in the pane before resending. Text mode uses bracketed paste and sends Enter only after the paste echoes and the recognized input still matches it. After Enter, a cleared composer or a transition to active confirms delivery. A stable frame that still holds the paste permits one bounded recovery. If confirmation is unavailable, inspect the pane before resending to avoid a duplicate. `--no-enter` stages a verified paste. `--raw` pastes into a shell or other pane without a composer check, probe or appended Enter. The state gate still applies. In a Claude select menu, use `--key Enter` to pick the highlighted option or `--key Down`/`--key Up` to move.

**stdout is one report line**. `delivered %N` confirms submission, `unverified %N` means confirmation was unavailable (exit 1), `staged %N` is `--no-enter`, `pasted %N` is `--raw`, and `sent %N` is `--key`. With `--await`, stdout carries the await report word. With `--json`, success is `{"ok":true,"result":{"report","target","server","enter","await"?}}` and failure is `{"ok":false,"error":{"code","message","hint"?,"reason"?}}`. Only `delivered` sets `enter:true`. Injection reasons include `draft_present`, `composer_unrecognized`, `composer_changed`, `probe_failure`, `staged_send_failure` and `submit_unverified`. Exit codes are 0 for success, 1 for operational failure, and 2 for usage.

## `grid mux await` — wait for an agent's state

```sh
grid mux await %5                          # block until the pane's agent is idle
grid mux await %5 --until idle,waiting     # wake on finish OR a question back
grid mux await %5 --file /tmp/result.json  # OR-compose a file-appearance signal
grid mux await %5 --ready                  # wait for BOOT: `ready %5 (state)`, `ready %5 (echo)`, `settled %5`, `parked %5`, or `narrow %5 (54x14)`
grid mux await %5 --timeout 120            # give up waiting after 120s
grid mux await %5 --notify                 # Web Push yourself/the human on wake
```

**stdout is one report word**: the reached `--until` state (default `idle`), `file`, `running` (timeout expired — exit 0; the timeout bounds YOU, never the pane), or `gone` (the pane died — exit 1). With `--json`, stdout instead carries exactly one envelope document: `{"ok":true,"result":{"report","target"?,"elapsed_ms","detail"?,"hint"?}}` — the same word inside `result`, `target` omitted for the bare words `file`/`running`, `detail` only for `ready` (`state`/`echo`) and `narrow` (`WxH`), `hint:"call again"` on `running`; `gone` is `{"ok":false,"error":{"code":"operational","reason":"gone",…}}`, still exit 1. The first check runs before any sleep, so an already-fired signal returns immediately. An uninstrumented pane (no `@rk_pane_agent_state`) with no `--file` errors immediately — there is nothing to wait on.

`--after-active` requires observing `active` before the requested state counts. `--ready` classifies boot readiness. Hook state reports `ready %N (state)`. A settled, recognized empty composer can receive a sentinel. Its exact echo and verified cleanup with one Ctrl-U report `ready %N (echo)`. If a capture fails or cleanup is uncertain, inspect the pane for staged input. A stable screen without an identified composer reports `settled %N` without typing. Claude Code's `Not logged in · Run /login` notice reports `parked %N` with the notice on stderr. Below the 80×20 probe floor, the report is `narrow %N (WxH)` with the resize remedy on stderr. Check the report before delivering. After `ready %N (echo)` on a hookless agent, use `grid mux send --force %N '<prompt>'`. Inspect a `settled` pane with `grid mux capture` before acting. The timeout reports `running`. `--ready` is mutually exclusive with `--until`, `--file`, `--after-active`, and `--any`.

### Any-of fleet wait (`--any`)

```sh
grid mux await --any %1 %5 %9 --until waiting,idle --timeout 600
grid mux await --any %1 @3 =work:editor --until idle   # full target grammar per pane
grid mux await --any %1 %5 --file /tmp/result.json     # OR-composed, unchanged
```

With `--any` the observer watches one-or-more panes on the one resolved server and wakes on the FIRST to fire — block until any of several agents needs attention instead of polling each in turn. All flags compose unchanged. stdout stays ONE line with the report word first: `waiting %5`/`idle %2`/`active %9` (exit 0), bare `file` or `running` (exit 0), `gone %5` (exit 1). Two targets resolving to the same pane are a usage error (exit 2). Without `--any` exactly one target is required and the report stays the bare single word.

**Fleet-wake protocol** — what `--any` guarantees and what the caller (e.g. a monitoring agent) must do:
1. **Arm only against not-currently-waiting panes** (caller). Grid does NOT filter already-waiting targets — an already-fired `--until` state returns immediately by design, so excluding them is the caller's job; a level-triggered re-arm against a still-waiting pane would busy-loop.
2. **The arm-gap is closed** (Grid guarantee). The first sweep runs before any sleep, so a state that changed between your last read and the arm fires immediately.
3. **Re-arm after resume/`/clear`** (caller). Awaits are foreground children of the caller; a resumed session loses them and must re-arm.
4. **Kill + re-arm on target-set changes** (caller). The `gone %N` wake plus duplicate-target rejection make stale sets self-announcing.
5. **Debounce re-arms against waiting↔active flap** (caller). One invocation wakes once; wait a minimum interval before re-arming.

## Ask-and-wait in one call

```sh
grid mux send %5 "review this plan" --await                  # deliver, then block for idle|waiting
grid mux send %5 "review this plan" --await=idle --timeout 600
```

After the probe-gated Enter, the verb first watches for the peer to flip to `active` (bounded ~10s grace — closing the stale-state race), then awaits the state set (default `idle,waiting`). The final stdout line is the await report word. Each CLI call is a tool-use round trip — prefer this composed form over a separate `send` + `await`.

## `grid mux capture` — read a pane's screen

```sh
grid mux capture %5                 # last 50 lines, header + content
grid mux capture @3 --lines 200     # window target → its agent pane
grid mux capture %5 --raw           # captured text only, byte-identical
grid mux capture %5 --json          # JSON with metadata
```

The default output is a header block (`--- pane %5 ---`, `cwd: … | agent: …`, `---`, `<content>`). The context line carries only substrate facts — cwd and reconciled `@rk_pane_agent_state` with duration for every known state (an aged `active` flags a lost idle write); empty parts omit and the line disappears when nothing resolved. `--json` emits `{"ok":true,"result":{"pane", "lines", "content", "cwd", "agent_state", "agent_state_duration"}}` (`agent_*` are `null` when uninstrumented). `--json` and `--raw` are mutually exclusive. Missing pane/tmux failure exits 1; bad targets/flags exit 2. **`--classify`** (`grid mux capture %5 --lines 20 --classify --json`) answers "is this pane sitting on a prompt?" from screen text alone — the fallback for a **hook-less pane** whose `@rk_pane_agent_state` never flips to `waiting`. It scans bottom-most line first for `select_menu` and seven text classes; `--json` adds `"questions"` and `"composer"` (`grid mux send` refuses non-empty `ghost: false` drafts). Grid never answers what it finds; re-capture first, then use `grid mux send %5 'y' --answer` or `--key Enter`/`Down`.

## `grid mux kill` — remove a pane, gated

```sh
grid mux kill %12
grid mux kill %12 --force        # skip both gates (agent-state + protected server)
grid mux kill @3                 # window target → its agent pane
```

**Two gates**, both skipped by `--force` (target existence still validated). **Agent-state**: `active` and `waiting` refuse; `idle` and uninstrumented panes are killed. **Protected server**: servers marked `@rk_srv_protected 1` (and reserved daemon sockets) refuse without `--force`. Success prints `killed %N` (`--json` emits `{"report":"killed","target":"%N"}`).

## `grid mux process` — what runs in a pane

```sh
grid mux process %5
grid mux process %5 --json
```

Discovers the pane's process tree (`#{pane_pid}` and descendants), classifying `agent` (via gig CLI process names or live `@rk_pane_agent_state` pid), `node`, `git`, or `other`.

## `grid mux inventory` / `panes` / `sessions` — live enumeration

```sh
grid mux inventory --json      # all live servers; -L scopes one, --agents-only filters, --limit caps returned panes
grid mux panes                 # one row per pane (aligned table; --json wraps the array: {"ok":true,"result":[…]})
grid mux sessions --all        # one row per session; default lists user-facing only, --all adds labeled infrastructure
```

`inventory` returns `{observed_at, partial, servers:[{server, sessions, panes, pane_count, truncated, error}]}` with additive `"url"` fields (`<origin>/{server}/{N}`). `panes` excludes internal `_rk-*` sessions and reports substrate facts plus tri-state lazy `has_agent` on `--json`. `sessions` labels legacy tmux roles `user`, `iso` (`_rk-iso-*`), `control` (`_rk-ctl`), `operator` (legacy `_rk-operator` when present; Grid Operators use role-based `tab_<12>` terminal Tabs), or `reserved`.

### Run on another machine with `--host` or canonical URLs

Discover servers with `grid mux inventory --json --host build-1`, then list panes with `grid mux panes -L work --json --host build-1` — or pass a Grid Pages Tab URL (`https://<fqdn>[:port]/tab_<12>`) or optional tmux shorthand (`build-1/work/@12`) directly to `send`/`await`/`capture`/`kill`/`process` without `--host` or `-L`.

## Gotchas

- All five pane-scoped verbs share the same target grammar — Grid Pages `tab_<12>` / `https://<fqdn>[:port]/tab_<12>`, optional tmux URLs (`https://…/{server}/{N}[#%P]` or `#tty`), slash shorthand (`[host/]{server}/@N[/tty]`, `[host/]{server}/%N`), `%N`, `@N`, `=session:window` — and `-L <server>`. See [`grid skill address`](address.md).
- Scratch-server convention: `grid mux new <name> --ephemeral` + `grid mux reap --ephemeral`; never bare `tmux kill-server` (blocked by `grid mux guard`). Protected servers (`@rk_srv_protected 1` and reserved daemon sockets) are skipped by `reap` and refuse `kill` without `--force`.
- `--answer` and `--force` are mutually exclusive; `--await` cannot combine with `--no-enter` or `--raw`.
- Local mux verbs talk directly to tmux and work while `gridd` is down; remote calls via `--host` need the remote `gridd`.
- Local waits default to 300s (`--timeout 0` indefinite); over `--host`, `await` defaults to 40s (1–40s).
