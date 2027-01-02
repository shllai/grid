# Grid skill: messaging

Depth for one job: **choosing the right channel when agents talk to agents** — which verb answers which need, and how to spawn-then-deliver safely past boot screens and trust walls. This is the concept page; verb-reference depth (flags, gate matrices, report words, gotchas) lives in [`grid skill mux`](mux.md). Everything here is static and byte-identical on every invocation.

Gate first, as always — Grid is optional and may be absent:

```sh
command -v grid >/dev/null 2>&1 && [ -n "${GMUX_TERMINAL_ID-}" ] || exit 0
```

## The channel matrix

One standard, not two: whether the target pane runs a shell or an agent TUI is a property read from the pane (agent-state presence, foreground command), never something you declare. Pick the channel by the need:

| Need | Channel | Why this channel |
|------|---------|------------------|
| **Write** (message, answer, keystroke) | `grid term send` (plain / `--answer` / `--force` / `--no-enter` / `--key` / stdin `-`) | Gated on the peer's agent state, paste-probed before Enter, non-submission detected after |
| **Read: screen** | `grid term capture` | The painted frame + reconciled state — the *only* screen truth for alt-screen TUIs |
| **Read: state** | `grid term await`, `grid term list` (`panes`) | Lifecycle without scraping |
| **Read: results** | **Artifact files** you tell the worker to write (a result file at an agreed path, awaited with `await --file`) | Agent TUIs run alt-screen with zero scrollback, so reading a transcript off the screen is structurally impossible — artifact-first is a consequence, not a preference |
| **Wait** | `grid term await` (`--until` / `--file` / `--after-active`), composed `grid term send --await` | Event-shaped: first sweep runs before any sleep, one wake per invocation |
| **Conversation** (multi-turn, cross-provider) | An MCP bridge (e.g. `codex mcp-server`) | Tool-mediated dialogue is not pane-driving |

Two habits fall out of the matrix: tell a worker **where to write its result** and wait on the file (never scrape the screen for output), and use `capture` to *judge* a screen, not to *parse* one.

## Spawn and trust walls — the readiness standard

A freshly spawned agent TUI is not necessarily safe to type into: it may still be booting, or parked behind a first-run wall — a trust dialog, survey, theme picker, or login screen — that eats or misroutes anything delivered. The composite is **open bare → classify → answer → verified deliver**, with a strict split of labor.

**Classification is mechanical and Grid-owned.** Inspect a booting terminal Tab with `grid term capture --classify --json` and wait with `grid term await`:

```sh
grid term capture tab_7kf3m9x2qp4d --lines 20 --classify --json
grid term send tab_7kf3m9x2qp4d --key Enter       # accept a trust prompt
grid term send tab_7kf3m9x2qp4d --key Down        # move a picker selection
```

**Login and credential walls escalate to a human — never answer them.**

**The hook-less pairing.** An agent without hooks never carries agent state, so plain `send` (which gates on it) is not the follow-up — `--force` is:

```sh
grid term capture tab_7kf3m9x2qp4d
grid term send --force tab_7kf3m9x2qp4d '<prompt>'
```

## Ask-and-wait, fleets, and answers

- **One round trip**: `grid term send tab_7kf3m9x2qp4d "review this plan" --await` delivers, then blocks until the peer goes `idle` or `waiting` (asks back). Prefer it over separate `send` + `await`.
- **Structured receipts**: both verbs take `--json` — `send` returns `{"report","target","server","enter"}` (a nested `await` receipt under `--await`), `await` returns `{"report","target"?,"elapsed_ms","hint"?}` — the same report words as machine fields, so scripts branch without parsing a line (`running` is a success carrying `hint:"call again"`).
- **Answering a question**: a `waiting` agent refuses plain sends; `grid term send tab_7kf3m9x2qp4d "yes, go ahead" --answer` is the reply channel (the send IS the answer).
- **Never interrupt `active`**: the gate refuses plain and `--answer` sends to a working agent; that refusal is the convention, not an obstacle.

## Paste-a-URL handoff pattern

Grid Pages canonical Tab URLs (`https://<fqdn>[:port]/tab_<12>`, or bare `tab_<12>`) work verbatim in target position on `grid term capture`, `grid term send`, `grid term await`, `grid term kill`, and `grid term respawn` — no manual `--host` translation:

```sh
grid tab url                                                                       # quote your own URL when handing off
grid term capture https://grid-loom2.tail1234.ts.net/tab_7kf3m9x2qp4d --lines 40   # read a Grid Pages Tab directly
grid term send    https://grid-loom2.tail1234.ts.net/tab_7kf3m9x2qp4d "rebase onto main"
grid term await   https://grid-loom2.tail1234.ts.net/tab_7kf3m9x2qp4d --until idle,waiting
```

- **Quote your own `grid tab url`** when messaging a peer or handing work off so the recipient can reply or inspect your Tab directly.
- **Origin matching & fail-closed conflicts**: Grid Pages `https://<fqdn>[:port]/tab_<12>` URLs match strictly against origins registered in `~/.config/grid/hosts.yaml` (or the local daemon when no `default_host` redirects away). Combining a canonical URL with a conflicting `--host` exits `2` before any network call. Inside an MCP tool call (`GRID_MCP_TOOL_CHILD=1`), `--host` exits `2`. Depth: [`grid skill address`](address.md).

## Handing the operator a request

To hand the server's operator agent a work item — not to chat with a pane — use `grid operator request <template>`, the CLI door onto the operator-request lane (the same closed registry the dashboard's operator actions use):

```sh
grid operator request --list                       # the registry: ids, scope, declared flags
grid operator request brief-me -L payments         # server-scoped: a standup digest of every tab
grid operator request fix-tab-name --window @7     # window-scoped: work about a subject tab
grid operator request spawn-task --text "add retry to the flaky poll"
```

Window-scoped templates (`fix-tab-name`, `annotate-tab`, `user-message`) require `--window @N`; the rest are server-scoped and reject it. `--text` is accepted only by `spawn-task`, `find-discussion`, and `user-message`. Only `update-annotations` accepts `--session`. A **busy** operator is not a failure: the request queues and the verb reports `queued <template>` (exit 0) — with `--json` the receipt is `{"ok":true,"result":{"template":"…","queued":true}}` — and it drains when the operator goes idle. `user-message` (the chat template) skips the busy gate and is never queued.

Prefer this over `grid term send` to the operator terminal whenever a template fits: `gridd` renders the prompt from facts it derives itself (Constitution X), the closed registry bounds what can be asked, and the busy gate protects a working operator. Raw `send` to the operator terminal remains for free-text steering the registry does not cover.

## Where the depth lives

- [`grid skill mux`](mux.md) — every `grid term` verb's flags, the send/kill gate matrices, delivery verification and recovery, report words, exit codes, gotchas.
- `grid term -h` — the terminal Tab command family (`send`, `await`, `capture`, `kill`, `list`, `respawn`).
- Results discipline and the readiness standard are cross-tool convention: any agent on this machine can follow this page against your panes, and you against theirs.
