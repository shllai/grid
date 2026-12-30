# Grid Constitution

> **Provenance**: Grid (`shllai/grid`) originated from HexoKit (`shllai/hexokit`) and was cut over to a standalone app backed by `shllai/gmux` (`gmux`/`gmuxd`). Historical changes, plans, and design studies preserve their original HexoKit/`run-kit` names.

## Core Principles

### I. Security First
All process execution MUST use `exec.CommandContext` with explicit argument slices — never shell strings or `exec.Command` without a context/timeout. Shell injection is a show-stopper. User-provided input (workspace/session names, tab/window names, `mux_id`s, paths) SHALL be validated before passing to any subprocess or socket path. This mirrors AO's security posture and is non-negotiable.

### II. Disposable Daemon
The daemon MUST be killable at any instant — crash, restart, deploy — without losing anything a user or agent depends on, and a fresh daemon MUST rebuild its full working state from durable sources alone: the Grid workspace store (`$XDG_STATE_HOME/grid/grid/state.db`), live `gmuxd` (`shllai/gmux`) workspace daemons and their sockets/manifests under `$XDG_STATE_HOME/grid/mux/`, tmux (daemon/sibling sessions and imported hosts, `@rk_*` options), the filesystem (`.status.yaml`, `fab/current`, the state home under `$XDG_STATE_HOME/grid/`), git, and `gh`. Recoverability is the invariant; where state is *held* while the daemon runs is not.

The daemon MAY hold any state in memory for speed — indexes, caches, a working copy of the durable sources — under two rules:

1. **Durable before acknowledged.** State the daemon originates (a user action, a setting, a layout change) MUST reach a durable source before the request that produced it succeeds. Memory is never the only copy: no write-behind, no periodic flush.
2. **External writes win.** The durable sources are shared with other writers — the `grid` CLI, fab-kit, agent hooks, `wt`, `gmux`, or tmux commands. The in-memory copy MUST reconcile against them and yield on conflict; it SHALL NOT overwrite an external change with a stale value.

Ephemeral process state — open connections, subscriptions, in-flight requests — is exempt; it dies with the process by nature. Grid SHALL NOT introduce a database server, ORM, or migration framework. Durable state the daemon owns lives as plain files, with one narrow carve-out: a single local embedded SQLite file (`$XDG_STATE_HOME/grid/grid/state.db`, pure Go / zero CGo via `modernc.org/sqlite`, WAL + `synchronous=FULL`) as the sole durable authority for transactional Grid workspace metadata (`host`, `workspaces`, `plan_issue_links`, `idempotency`, `closed`).

Two bounded disk carve-outs exist under `$XDG_STATE_HOME/grid/`: **recovery backups** (layout snapshots — artifacts about the past; a user-facing recovery reader MAY serve them read-only — listing restorable snapshots and their stored layouts, and driving user-initiated restore — but live state never derives from a backup: no live-state query is ever answered from one) and **startup seed caches**, which MAY pre-fill in-memory state at process start but are NEVER authoritative — a fresh read of the durable sources always overwrites a seeded value, and deleting any of these files changes nothing but cold-start latency. A corrupt or absent carve-out file MUST degrade to the same behavior as a cold start.

The line is drawn by *whose* state it is. Grid workspace topology lives in `state.db`, Grid terminal sessions live in detached per-workspace `gmuxd` instances (`$XDG_STATE_HOME/grid/mux/<mux_id>/`), and sibling/imported tmux session state lives in tmux and the filesystem. Integrations such as code-server keep their own state by their own means (code-server's extensions dir stays at its own default location). Grid-managed assets — the VAPID keypair and push subscriptions, downloaded binaries (the managed code-server install, the Linux desktop install), and job logs — live in the state home under `$XDG_STATE_HOME/grid/` alongside the two carve-outs above (`vapid.json`, `push-subscriptions.json`, `code-server/{bin,profile}/`, `logs/`, `desktop/`). None of these is a source of truth for session state. The VAPID keypair sits in the state home, not the config home, because the config home is often dotfiles-managed and a private key there could leak into a repo. Agent context notes also live in the state home (`contexts/`, written by `grid context save`): each is a note one agent wrote for the next, the CLI creates it and the daemon neither reads nor writes it, and it is never a source of truth for session state — deleting one loses that note and changes nothing else.

### III. Wrap, Don't Reinvent
Existing fab-kit utilities (`wt-create`, `wt-list`, `wt-delete`, `idea`, `changeman.sh`, `statusman.sh`) MUST be used via wrapper functions in `internal/` (Go). Grid SHALL NOT reimplement worktree management, change management, or backlog management. When a fab-kit script does what you need, call it. Terminal multiplexing for Grid workspaces MUST delegate to `shllai/gmux` (`gmux`/`gmuxd`) over frozen HMXP v1 (`internal/gmux`) rather than reimplementing a PTY multiplexer in Go.

gig is the toolkit's owner of agent CLI facts — roles, launchers, chats, lifecycle events, skills directories, screen facts. Agent CLI facts and hook installation MUST go through gig's commands via `internal/gigfacts` and `internal/gigsettings`; Grid SHALL NOT keep its own table of agent CLIs, their config formats, or their native lifecycle events. A CLI that gig defines is supported without a Grid release. Facts needed on a hot path (a hook fire, the derive tick) are read from the seed cache gig's install wrote, never by running gig there.

### IV. Minimal Surface Area
The UI MUST stay minimal — a small fixed pure-Grid route set (Host Overview `/`, Grid workspace `/workspace[/$workspace[/$tab]]` — with `/grid*` redirecting via replace — Plan `/plan/$id`, plus the Not Found fallback), no settings pages, no admin panels — with exactly ONE carve-out: a single registry-driven settings surface (singular by design) backed by the `internal/settings` registry; no second settings surface may be added. The single settings surface MAY be URL-addressable through a search param (`?settings=`) on any route, but it is an overlay, not a route, so the fixed route set is unchanged. That surface MAY also host a curated tab for fab-kit's machine-wide config (`~/.fab-kit/config.yaml`), read and written exclusively through the `fab config` CLI (Principle III) — Grid never parses or rewrites that file itself. Configuration is layered, and the override order is code default < config.yaml < env < CLI flag: deployment binding lives in environment variables (`GRID_PORT`, `GRID_HOST`, `GRID_CODE_SERVER_PORT` — `.env` committed, `.env.local` for overrides — the bootstrap vehicle, and the ONLY keys with env forms); the daemon port is also a `config.yaml` key (`port`), so an install can pin it durably while `GRID_PORT` still wins (default `6133`); per-instance preferences live in `~/.config/grid/config.yaml` behind the settings registry; per-workspace/tab state lives in Grid's SQLite store (`state.db`, with `@rk_*` tmux options for tmux-hosted services); per-viewer state lives in localStorage. Inside the desktop app (`app/desktop`, `Grid.app`), app-wide viewer preferences live in `<userData>/prefs.json` and follow the viewer across hosts, while the browser uses localStorage. New pages SHOULD only be added when an existing page genuinely cannot accommodate the functionality. Resist feature creep.

### V. Keyboard-First
Every user-facing action MUST be reachable via keyboard. Mouse interaction is supported but secondary. The command palette (`Cmd+K`) SHALL be the primary discovery mechanism for actions and the complete action registry: every user-facing action reachable via a keyboard shortcut or a UI control MUST also be registered in the command palette. This guarantees the fallback for chords a surface reserves (e.g. browser-reserved desktop chords) is always palette → action.

### VI. Terminal Sessions Survive Server Restarts
Both the `gmuxd` terminal layer (for Grid workspaces) and the tmux layer (for sibling services and imported sessions) MUST be fully independent of the Go server. Agent sessions running in detached `gmuxd` instances or tmux windows SHALL NOT be affected by server restarts, crashes, or deployments. The supervisor manages only the web server process — never `gmuxd` terminals or tmux sessions.

### VII. Convention Over Configuration
Grid SHOULD derive values from conventions rather than requiring explicit configuration. Project IDs from directory names, workspace slugs from project names, worktree paths from fab-kit defaults. The `config.yaml` settings file SHOULD require nothing; every key has a working default.

### VIII. Thin Justfile
Justfile recipes MUST be one-liners that delegate to `scripts/`. Logic, loops, and conditionals belong in shell scripts — the justfile is an index, not an implementation.

### IX. Uniform HTTP Verb
All mutating API endpoints MUST use `POST`. `PUT`, `PATCH`, and `DELETE` SHALL NOT be used — read operations are `GET`, everything else is `POST`. Fewer verb shapes means fewer ways for a client call to be wrong, and the operation's intent belongs in the URL path and request body, not the HTTP method. The CORS `AllowedMethods` allowlist MUST be `[GET, POST, OPTIONS]`. Endpoint semantics that would conventionally map to other verbs (e.g. partial updates) are expressed via the path and a documented body contract (e.g. partial-merge: present keys set, `null` unsets).

One documented exception:

**The MCP streamable-HTTP transport** binds `/mcp` — and only `/mcp` — to `POST` + `GET` + `DELETE` on a single path because the protocol mandates all three (`docs/specs/mcp.md` § Transports, `docs/specs/api.md` § MCP). The exception is transport-scoped, grants nothing to `/api/*`, and leaves the CORS allowlist at `[GET, POST, OPTIONS]`.

### X. Hooks Carry Only the Underivable
Agent-harness hooks (lifecycle telemetry pushed by hook commands into tmux or the filesystem) SHALL carry only state that cannot be derived from tmux, the filesystem, or git at request time — ephemeral in-flight facts such as busy/waiting lifecycle and the pending question text, which exist nowhere on disk. Anything derivable from a pane's cwd, git, `gh`, or fab artifacts (PR links, branches, worktrees, change identity, diff stats) MUST be derived server-side per Principle II — never pushed by an agent. When a fact is available both ways, derivation wins.

## Additional Constraints

### Test Integrity
Tests MUST conform to the implementation spec — never the other way around. When tests fail, the fix SHALL either (a) update the tests to match the spec, or (b) update the implementation to match the spec. Modifying implementation code solely to accommodate test fixtures or test infrastructure is prohibited. Specs are the source of truth; tests verify conformance to specs.

### Fast Feedback
Every ordinary test, suite shard and benchmark workload MUST target completion within five minutes and enforce a six-minute wall-clock limit including rig acquisition, setup, execution and cleanup. Larger suites and matrices MUST be split into independently runnable, independently reported units. A coordinator MAY outlive a unit only when it publishes progress and results as each finishes. A timeout MUST fail the unit, preserve diagnostics and release its resources.

Agents MUST start with the smallest experiment that can answer the current question. After a timeout they MUST diagnose the bottleneck before retrying. Extending the deadline or dropping coverage to pass is prohibited. Full qualification MUST cover every required unit before merge.

Only explicit endurance tests where elapsed duration is the subject of the test MAY exceed this limit. They MUST run unattended with a declared end time, progress checkpoints, a stall watchdog and automatic cleanup.

### Test Intent Comments
Every Playwright `test()` in `app/frontend/tests/e2e/*.spec.ts` and `app/desktop/tests/e2e/*.spec.ts` MUST carry a JSDoc block immediately above it stating (a) **Proves:** the user-visible behavior under test, in one or two sentences, and (b) **Steps:** a numbered list mirroring the test body, so a reviewer can reason about intent without reading Playwright APIs. Each spec file MUST open with a file-header comment covering shared setup — `beforeAll`/`beforeEach`, fixtures, viewport, `page.route` stubs, and any host-global state the file saves/restores. Intent comments state what the test proves and why the setup is shaped as it is; they SHALL NOT narrate history or cite change IDs / PR numbers (git history and `docs/memory/` own provenance). There are no companion `.spec.md` files: PRs that add or modify a `test()` SHALL update its intent comment in the same commit. Unit tests (`*.test.ts`/`*.test.tsx`, `*_test.go`) are exempt — their scope is narrow enough that the test name plus code is self-documenting.

### Process Execution
All `exec.CommandContext` calls MUST use a context with timeout (default 5-10 seconds for tmux operations, 30 seconds for build operations). Zombie processes from hung tmux commands MUST NOT block the server.

### PR Evidence
These rules tighten the shared contract governed by the toolkit's pr-evidence standard (§ Toolkit Standards, `shll standards pr-evidence`), which covers when evidence is required, Before/After from the merge base and PR build in the same scenario, bug reproduction or feature absence, the medium for each kind of behavior, the isolated rig, GitHub attachments outside Git history, the `No evidence: <reason>` escape label, incomplete-evidence disclosure, and the `just demo <name> [--before [<ref>]]` interface.

Every change to observable behavior in the web UI or desktop shell MUST be verified with Playwright against the affected user workflow, including backend or CLI changes whose effects are visible in the UI, such as delivery into an agent's terminal. The PR body SHALL briefly describe the Playwright checks and their results alongside the evidence and MUST list the scenarios and agents exercised, their results, and any unavailable or blocked coverage. Where correctness depends on an external integration, verification MUST exercise it. Mocked browser tests alone do not establish compatibility. A pasted prompt or a successful API response alone does not prove an agent received and acted on a submission. Changes to shared agent delivery MUST cover all supported agents.

Evidence MUST be produced with `just demo` on the repository's throwaway rig, reached only through the repository's `just` recipes. Verification MUST never use a live `grid serve` instance or the user's `gmuxd`/tmux servers. Web-UI evidence MUST cover both desktop and mobile viewports unless the changed surface does not render on mobile. A diff touching `app/desktop/src/` or a shell-only SPA code path (the `gridShell` bridge, the native web-tile engine, or popout) MUST carry a shell recording made with `just demo` and a spec under `app/desktop/tests/demo/`, which records the Electron shell on a private Xvfb display. A change that behaves differently across engines, such as a web tile rendered as an `<iframe>` in the browser and as a native guest in the shell, MUST carry both the web and shell recordings. Shell recordings have no mobile variant.

Changes to what a `grid` command prints or how it exits MUST carry Before/After text transcripts produced by `just demo` with a command list at `app/backend/tests/demo/<name>.demo`.

Screenshots SHALL be embedded inline. Each video reference MUST stand alone in its own paragraph so it renders as a player. For macOS-only shell behavior (⌘ chords, traffic lights, the macOS menu bar), the PR body SHALL state `No evidence: macOS-only shell behavior not recordable by just demo` and document the verification performed.

### Self-Improvement Safety
The restart mechanism uses tmux-based kill-and-restart on the dedicated `grid-daemon` socket: `grid serve --restart` sends `C-c` to the daemon tmux pane, waits for graceful shutdown, then sends a fresh `grid serve` command. There is no supervisor loop, no `.restart-requested` signal file, and no automatic file-change watching. Rollback MUST be atomic (`git revert HEAD`).

### Toolkit Standards
This tool is part of the shll toolkit and MUST conform to the toolkit's published standards. The standards are enumerated by running `shll standards` — each entry names what it governs; read one with `shll standards <name>`. Before changing the CLI surface, help output, README.md, or docs/site/, the change MUST be checked against the standards governing that surface. If shll is unavailable, the canonical sources are the shllai/shll-cli repository's docs/site/standards/ tree (rendered on https://shll.ai). Standards added or revised there bind this repo without further amendment to this constitution.

### Client–Server Transition & Opt-In Migration
`gridd` (`app/backend/cmd/gridd`) is the foreground headless server entrypoint (no embedded or served browser SPA); `grid serve` (`app/backend/cmd/grid`) is retained as the transition browser-serving entrypoint for one proposed transition release as an opt-in migration path. Both entrypoints MUST share `$XDG_STATE_HOME/grid/` (`state.db`, `mux/`, `agent-state/`) and keep all stable identifiers (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) intact across entrypoint switches, upgrades, and rollbacks. Clients and servers negotiate compatibility via `GET /api/health` (`serverMode`, `api`, `host`, `capabilities`), and servers MUST refuse incompatible mutating writes fail-closed (`X-Grid-Api-Version` out of range or `state.db` `schema_version` newer than supported → HTTP `426 Upgrade Required`) without mutating durable state. Live `gmuxd` terminals, running agents, and plan state MUST survive `gridd` upgrades and rollbacks per Principles II and VI.

## Governance

**Version**: 3.7.0 | **Ratified**: 2026-03-02 | **Last Amended**: 2026-12-30
