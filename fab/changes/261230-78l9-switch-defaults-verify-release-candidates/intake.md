# Intake: Switch Defaults and Verify Release Candidates

**Change**: 261230-78l9-switch-defaults-verify-release-candidates
**Created**: 2026-12-30

## Origin

Initiated from Linear Plan Machine issue **SHL-179 — I · Switch defaults and verify release candidates** (`https://linear.app/shllai/issue/SHL-179/i-switch-defaults-and-verify-release-candidates`), part of **Plan: Grid Client–Server Architecture (`70174c527c42`)** (`https://linear.app/shllai/project/grid-client-server-architecture-70174c527c42`). One-shot invocation via `/fab-new` after direct upstream issues SHL-174 (server sole workspace writer & scheduler, `shllai/grid#15`), SHL-175 (desktop navigation, resources & recovery, `shllai/grid#14`), and SHL-176 (matched pair install/update profiles in `shllai/shll-cli#164`) merged.

> ## Plan Goal
> Run one locally packaged Grid.app against multiple headless hosts. The CLI must see the same workspaces. Verify that restarting gridd preserves live agents, terminal identity and plan state on Linux and macOS.
>
> ## Issue Brief: SHL-179 — I · Switch defaults and verify release candidates
> - Kind: `build`, Repo: `grid`, Base branch: `main`, Policy: `deliver` / `merge-auto`
> - Make supervised `gridd` and packaged Grid.app the defaults. Remove the mandatory SPA embed. Align the constitution, CLI skills and clean installation and service restart guidance. Test the documented commands and repeat release smoke tests with final defaults. Public release requires separate authorization.
> - Verify the standalone desktop and CLI against a clean headless server and confirm that a gridd restart preserves terminal sessions. Only current builds are supported. Skip legacy migration, mixed versions, rollback and browser transition work. Preserve existing resource endpoints, including code-server and previews. Leave release and rollout to a separate authorization.
> - **Required before opening any PR**: Before Fab's apply-exit draft creation, check `xk plan issue show SHL-178 --account shllai --json`. Keep changes local until that issue is Done with a PASS result. Inspect the linked Linux and macOS evidence for the merged revisions, clean installation, restart continuity, host routing and guest isolation. Verify it still applies and run smoke tests on your final defaults. Poll automatically every 60 seconds while queued/running; on HOLD/Needs Input/cancellation/invalid evidence retain the local branch, comment on SHL-179, and set SHL-179 to Needs Input (never open even a draft PR, push, ship, or post a result without a verified PASS). On verified PASS, resume the usual Fab PR workflow targeting `main` and cite the SHL-178 verdict and evidence in the PR and `xk plan result SHL-179`.

## Why

1. **Stale transition defaults remain wired across CLI, desktop, builds, and docs.** Upstream issues SHL-170 through SHL-176 delivered the full client–server architecture (`gridd` headless server, Schema v2 sole-writer SQLite store, OS supervision via `grid daemon supervise`, packaged React UI in `Grid.app`, and independent `shll` install profiles), but several defaults still reflect the earlier transition stage:
   - `scripts/build.sh` and `.github/workflows/release.yml` still mandate building `app/frontend` and embedding the ~37 MB SPA bundle into `app/backend/build/frontendembed/` for every Go build/release archive (`grid`), coupling Go CLI/server builds to the frontend toolchain and bloating `grid`.
   - `grid daemon` (`start`/`stop`/`restart`/`status`), `grid update --post-swap`, `grid doctor`, and `app/desktop/src/main.ts`'s unregistered local-daemon start still treat OS-supervised `gridd` as opt-in and default to the legacy tmux-managed `grid serve` session (`grid-daemon`).
   - `fab/project/constitution.md`, `fab/project/context.md`, `docs/site/install.md`, `README.md`, and the embedded CLI skill bundle (`docs/site/skill.md`, `docs/site/skill/*.md`, `app/backend/cmd/grid/skill/`) still describe tmux-managed `grid serve --restart`, opt-in transition releases, embedded browser SPA defaults, and legacy `xk` / HexoKit `:6123` paths.
   - `.github/workflows/release.yml` does not yet emit SHA256 checksums for desktop packages (`*.dmg`, `*.AppImage`, `*.exe`), leaving the SHL-176 fail-closed `shll install grid-desktop` checksum requirement unmet for release candidates.
2. **Consequence of not switching defaults now.** Clean installs would still spin up the legacy tmux-hosted `grid serve` instead of supervised headless `gridd`, Go CLI/server builds would keep paying the mandatory frontend embed cost, operators and agents reading `grid skill` or `docs/site/install.md` would follow superseded instructions, and release candidates would not be verified under the final default posture before public release authorization.
3. **Why this approach.** Cutting over directly to current-build defaults (supervised `gridd`, packaged `Grid.app`, zero mandatory SPA embed) while preserving resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`, `/mcp`) and local dev/E2E workflows (`just dev`, `just test-e2e`) finishes the architecture cleanly without carrying dead legacy-migration or browser-transition scaffolding.

## What Changes

### 1. Make Supervised `gridd` the Default Server Lifecycle

- **Default `grid daemon` lifecycle to OS-supervised `gridd`** (`app/backend/cmd/grid/daemon.go`, `daemon_start.go`, `daemon_stop.go`, `daemon_restart.go`, `daemon_status.go`, `daemon_supervise.go`, `daemon_autostart.go`):
  - Promote `grid daemon supervise` from "opt-in" to the standard OS-supervised `gridd` service management surface (`on`, `off`, `start`, `stop`, `restart`, `status`, `logs`, `diagnose`). Update help text across `daemon.go` and `daemon_supervise.go` to remove "Opt-in" / "Off by default" / legacy `xk serve` framing and present supervised `gridd` (`gridd.service` on Linux, `ai.shll.grid.gridd` on macOS) as the primary server lifecycle.
  - Route `grid daemon start`, `stop`, `restart`, and `status` so that on supported OS supervisor hosts (Linux systemd, macOS launchd), supervised `gridd` is the default target:
    - When supervised `gridd` is already registered — or when starting fresh on a host where OS supervision is supported and no legacy tmux daemon is running — `grid daemon start` installs (if not yet registered, via `b.Install(ctx, SuperviseInstallOptions{Now: true})`) or starts (`b.Start(ctx)`) supervised `gridd`, `stop` stops supervised `gridd` without terminating live `gmuxd` engines, `restart` restarts supervised `gridd` without terminating live `gmuxd` engines, and `status` reports supervised `gridd` + port/engine status cleanly (with `--json` envelope compatibility preserved).
    - Retain clean fallback/error handling when OS supervision is unavailable (e.g., containers without systemd) or when an explicit legacy tmux daemon is already running or targeted in unit tests, preserving existing test seams (`daemonStartFn`, `daemonRestartFn`, `superviseBackendFn`, `superviseGOOS`).
- **Update `grid update --post-swap`** (`app/backend/cmd/grid/upgrade.go`, `upgrade_test.go`):
  - In `runUpdatePostSwap`, inspect `superviseBackendFn()` (bounded timeout): if supervised `gridd` is registered and stale, refresh the registration non-interactively (`Install` with `Now: false, NonInteractive: true`), and if supervised `gridd` is currently running, restart it via `b.Restart(ctx)` (preserving live `gmuxd` engines and terminals) instead of only checking `daemon.IsRunning()` (legacy tmux). Keep legacy tmux restart only when the legacy tmux daemon itself is running.
- **Update `grid doctor`** (`app/backend/cmd/grid/doctor.go`, `doctor_test.go`):
  - Update the `gridd supervision` doctor row so it no longer labels supervision `"off (opt-in — enable with 'grid daemon supervise on')"` — instead report supervised `gridd` as the standard server supervision status (e.g., noting `grid daemon supervise on --now` when unregistered and surfacing stale/down-with-live-engines remediation clearly).
- **Update Desktop local server controls** (`app/desktop/src/main.ts`, `app/desktop/src/local-daemon.ts`, `app/desktop/src/local-daemon.test.ts`, `app/desktop/src/welcome/welcome.ts`):
  - Keep packaged React UI (`grid-app://ui/`, `DEFAULT_BUNDLED_UI = true`) as the default client mode and fix stale comments (e.g., `app/desktop/src/bundled-ui.ts` header comment still referencing `default false`).
  - When local `grid`/`gridd` is installed (`hasLocalCli() === true`) and OS supervision is available (Linux systemd / macOS launchd), prefer supervised `gridd` by default even before initial registration: clicking **Start & connect** / **Start** on a clean host with local `grid`/`gridd` installed runs `grid daemon supervise on --now --json` (when unregistered) or `grid daemon supervise start --json` (when registered) instead of falling back to legacy tmux `grid daemon start`. Keep clean-Mac zero-CLI absence (`installed: false`, zero spawns) unchanged and keep live `gmuxd` sessions untouched on stop/restart/quit.
- **Update `justfile` prod/daemon recipes** (`justfile`):
  - Update `up`, `down`, `restart`, and `prod` recipes (which currently still invoke broken/removed `./dist/grid serve -d`, `--stop`, `--restart`) to invoke the actual current commands (`./dist/gridd` for foreground `prod`, `./dist/grid daemon supervise on --now` / `stop` / `restart` or `daemon start/stop/restart`).

### 2. Remove Mandatory SPA Embed & Decouple Go Builds from Frontend

- **Remove mandatory `frontendembed` from Go binaries** (`app/backend/build/frontendembed/`, `app/backend/cmd/grid/serve.go`, `app/backend/cmd/gridd/main_test.go`, `app/backend/api/spa.go`, `app/backend/api/spa_test.go`, `app/backend/api/present.go`):
  - Delete `app/backend/build/frontendembed/` (or remove `grid/build/frontendembed` import and `SPAFS: frontendembed.Frontend` wiring from `app/backend/cmd/grid/serve.go`) so neither `grid` nor `gridd` embeds the built frontend SPA.
  - Update `app/backend/cmd/grid/serve.go` help text to accurately describe `grid serve` as a local/dev foreground entrypoint (serving filesystem SPA from `app/frontend/dist` when present on disk or proxied behind Vite in `just dev`, with zero embedded SPA) while pointing production users to foreground/supervised `gridd` + `Grid.app`.
  - Add/update a `go list -deps` test covering BOTH `./cmd/gridd` and `./cmd/grid` proving neither binary depends on any embedded SPA package.
  - **Preserve all resource endpoints** across both `gridd` and `grid serve`: `/code/*`, `/present/*` (serving files directly and using filesystem `viewer.html` or raw/dev fallback without requiring embedded SPA), `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`, `/ws/grid/terminals`, `/ws/state`, and `/mcp`.
  - Preserve `mountFilesystemSPA` and Vite dev-server compatibility so `just dev`, `just test-e2e`, and `just test-frontend` keep working without disruption.
- **Decouple `scripts/build.sh` and `scripts/build-candidate-archive.sh` from `app/frontend`** (`scripts/build.sh`, `scripts/bench-desktop-latency.sh`):
  - Remove the `cd app/frontend && pnpm build` and `cp -r app/frontend/dist app/backend/build/frontendembed/frontend` steps from `scripts/build.sh` (and clean up `scripts/bench-desktop-latency.sh`'s `frontendembed` copy if obsolete). `scripts/build.sh` now builds `tmux.conf` embed, `app/code-bridge` VSIX, `dist/grid`, and `dist/gridd` (and optionally packages `grid-{version}-{os}-{arch}.tar.gz` + `checksums.txt`) with zero dependency on `app/frontend`.
  - `scripts/build-desktop.sh` and `scripts/stage-desktop-ui.sh` remain the authoritative staging path for `app/frontend/dist` → `app/desktop/dist/ui/` inside `Grid.app`.
- **Update `.github/workflows/release.yml`** (without triggering any public release):
  - In `prepare`, stop installing/building `app/frontend` and stop staging `embed-assets/frontendembed/frontend` (keep `code-bridge` VSIX and `tmux.conf` staging for Go binaries).
  - Add SHA256 checksum generation and upload for desktop release artifacts (`grid-desktop-checksums.txt` or per-platform desktop checksums uploaded alongside `*.dmg`, `*.AppImage`, `*.exe`, or consolidated into a final checksum step) so `shll install grid-desktop` / `grid desktop install` fail-closed SHA256 verification works cleanly on release candidates (closing the SHL-176 caveat). Note: verify the exact asset filename expected by `shll-cli` (`checksums.txt` vs `grid-desktop-checksums.txt`) during implementation so both server tarballs and desktop artifacts are covered without breaking `publish` independence.

### 3. Align Constitution & Project Context

- **Amend `fab/project/constitution.md`** (bump governance version / last-amended date):
  - **§ II (Disposable Daemon)**: Clarify that `gridd` holds exclusive write ownership of `state.db` (Schema v2 `sole_writer=server`, `server.lock`) while external writers continue to win on shared non-store sources (git, fab, agent hooks, `gmuxd`, tmux).
  - **§ VI (Terminal Sessions Survive Server Restarts)**: Align wording so OS-supervised `gridd` is the server layer, detached per-workspace `gmuxd` instances own Grid terminals independently (in separate OS units/jobs), and restarting or stopping `gridd` never touches live `gmuxd` terminals or sibling tmux services.
  - **§ Self-Improvement Safety**: Replace the obsolete tmux-pane `grid serve --restart` / `grid-daemon` description with OS-supervised `gridd` (`grid daemon supervise restart` / `grid daemon restart`), independent `gmuxd` engines, and atomic rollback (`git revert HEAD`).
  - **§ Client–Server Architecture (replacing § Client–Server Transition & Opt-In Migration)**: Establish headless OS-supervised `gridd` as the default server, packaged `Grid.app` (`grid-app://ui/`) as the default desktop client, standalone `grid` CLI talking exclusively to the host HTTP API for workspace/terminal/plan/operator/cron mutations, no mandatory SPA embed in Go binaries, preserved resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/ws/gui/*`), and current-build compatibility negotiation (`GET /api/health`, `X-Grid-Api-Version`, HTTP `426` fail-closed). Drop obsolete one-release browser-transition/rollback-drill framing.
- **Update `fab/project/context.md`**:
  - Update Repository Layout, Backend (`cmd/grid` + `cmd/gridd`, headless default, no mandatory SPA embed in `just build`), and Conventions so downstream agents load accurate present truth.

### 4. Align CLI Skills, Clean Installation, and Service Restart Guidance

- **Update CLI skills** (`docs/site/skill.md`, relevant `docs/site/skill/*.md` pages, and sync to `app/backend/cmd/grid/skill/` via `scripts/sync-skill.sh`):
  - Audit and update `docs/site/skill.md` and affected topic pages (`address.md`, `display.md`, `mux.md`, `operator.md`, `restore.md`, `tutorial.md`, etc. as needed) so commands use `grid` (not stale `xk` / `HexoKit` / `:6123` / `xk serve` where Grid behavior applies), document supervised `gridd` (`grid daemon supervise status|restart|logs|diagnose`), packaged `Grid.app`, `gmuxd` terminal continuity across `gridd` restarts, and `grid hosts` / `--host` API routing.
  - Respect the hard line-count contracts enforced by `app/backend/cmd/grid/skill_test.go` (`skillCoreLineBudget = 200` lines for `skill.md`, `skillTopicLineBudget = 250` lines for topic pages except `operator`) and run `scripts/sync-skill.sh` so `TestSkillEmbedMatchesCanonical` passes byte-identically.
- **Update `docs/site/install.md` and `README.md`**:
  - Replace legacy `grid daemon start` + `open http://localhost:6133` primary quickstart and stale `xk` / `HexoKit` / `:6123` / `hexokit-daemon.service` sections with clean, accurate instructions for the final defaults:
    - Clean install via `shll` profiles (`curl -fsSL https://shll.ai/install | sh`, `shll install grid`, `shll install gridd`, `shll install grid-desktop`, `shll install grid --all`).
    - Headless host setup & OS supervision: `grid daemon supervise on --now` (Linux `gridd.service` + lingering; macOS `ai.shll.grid.gridd` login LaunchAgent), `grid daemon supervise status`, `grid daemon supervise restart`, `grid daemon supervise stop`, `grid daemon supervise logs`, `grid daemon supervise diagnose` — clearly explaining that restarting `gridd` preserves live `gmuxd` terminals and agent sessions, and how to distinguish server loss from engine loss offline.
    - Standalone `Grid.app` / `grid-desktop` client setup (packaged UI default, multi-host direct HTTPS/Tailscale and SSH tunnel connections, zero local CLI/daemon required).
    - Preserved resource endpoints (`/code/*` code-server, `/present/*` previews, `/files/*`, `/proxy/*`, `/ws/gui/*`), `grid update`, and `grid doctor`.

### 5. Test Documented Commands & Repeat Release Candidate Smoke Tests (Final Defaults)

- **Automated test suites** (all via `just` recipes per `fab/project/context.md` & Constitution § Fast Feedback):
  - `just lint`
  - `just test-backend` and `just test-backend-race`
  - `just check` and `just test-frontend` (both shards)
  - `just test-desktop-unit` and `just test-desktop-e2e` (all 3 shards, verifying packaged `Grid.app` default against headless `gridd`, multi-host routing, guest isolation, resource endpoints, and local supervised `gridd` controls)
  - `just test-release` and `just test-demo`
- **Candidate build & smoke verification in isolated fixtures (keeping live workspaces untouched)**:
  - Run `just build-candidate-archive` and verify `dist/candidate/grid-{version}-{os}-{arch}.tar.gz` + `checksums.txt` + `MANIFEST.json`: confirm both `grid` and `gridd` binaries build without `app/frontend`, have zero embedded SPA bytes, and pass SHA256 verification.
  - Run `just build-desktop` (or unpacked `electron-builder --linux --dir` / platform package) and verify `app.asar` contains staged `dist/ui/index.html` (`grid-app://ui/` default).
  - Execute an isolated end-to-end smoke test against a clean headless `gridd` server + `grid` CLI + packaged `Grid.app` (via isolated temp `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, private `gmuxd`, and ephemeral port):
    1. Clean headless `gridd` start (verifying `GET /api/health` returns `serverMode: "headless"`, `capabilities.headless: true`, `capabilities.ui: false`, `capabilities.soleWriter: true`, and `GET /` returns 404 JSON `headless_server`).
    2. Create a workspace and live `gmuxd` terminal session; confirm `grid` CLI (`grid hosts`, workspace/terminal listing) and packaged `Grid.app` see the exact same workspace and terminal.
    3. Verify preserved resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`).
    4. Restart `gridd` cleanly and verify the `gmuxd` engine PID, terminal child process, `terminal_id`/incarnation, workspace state, and plan state survive untouched, and both CLI and `Grid.app` reconnect cleanly.
    5. Test the documented CLI commands (`grid daemon supervise --help`, `status`, `diagnose`, `grid doctor`, `grid skill`, `grid --version`, `gridd --version`) via a Before/After CLI demo (`app/backend/tests/demo/<name>.demo` via `just demo <name> --before`) and shell demo if `app/desktop/src/` changes (`app/desktop/tests/demo/<name>.demo.ts`), per Constitution § PR Evidence.
- **SHL-178 Mandatory Review Gate (before opening any PR)**:
  - Before Fab's apply-exit draft PR creation (and before any `git push`, `gh pr create`, ship, or `xk plan result`), check `xk plan issue show SHL-178 --account shllai --json`.
  - If SHL-178 is queued or running, continue local verification and then poll automatically every 60 seconds until resolved.
  - Inspect linked Linux and macOS evidence from SHL-178 for merged revisions, clean installation, restart continuity, host routing, and guest isolation; verify it still applies to the final defaults.
  - On HOLD, Needs Input, cancellation, or invalid evidence: retain the local branch, post a normal comment explaining the gap on SHL-179, and set SHL-179 to `Needs Input` — NEVER push, open a draft PR, ship, or post a result.
  - On verified Done + PASS: resume Fab PR creation against `main` (`(SHL-179)` in title, `Closes SHL-179` in body), cite SHL-178's verdict and evidence in the PR body and in `xk plan result SHL-179`, and do NOT tag or publish a public release.

## Affected Memory

- `hexokit/build-and-release`: (modify) Document removal of mandatory SPA embed from `scripts/build.sh` and `.github/workflows/release.yml` (`prepare`/`build-binary`), zero-SPA `grid`+`gridd` builds, and desktop artifact checksums in `release.yml`.
- `hexokit/daemon-autostart`: (modify) Document promotion of OS-supervised `gridd` (`grid daemon supervise`) from opt-in to the default server lifecycle, `grid update --post-swap` supervised refresh/restart, and `grid doctor` supervision reporting.
- `hexokit/daemon-lifecycle`: (modify) Document `grid daemon` defaulting to supervised `gridd` on supported hosts and updated `grid serve` dev/filesystem role without mandatory SPA embed.
- `hexokit/desktop-shell`: (modify) Document packaged `Grid.app` as the default client and supervised `gridd` as the default local-server action when local CLI/gridd is installed.
- `hexokit/toolkit-standards`: (modify) Document updated `grid skill` core/topic bundle alignment with supervised `gridd`, packaged `Grid.app`, and `docs/site/install.md`.
- `hexokit/architecture/overview`: (modify) Update system overview and SPA serving section to reflect headless `gridd` + packaged `Grid.app` defaults and removal of mandatory Go SPA embed.

## Impact

- **Backend Go CLI & Server**: `app/backend/cmd/grid/{daemon*.go,serve.go,upgrade.go,doctor.go,skill/*}`, `app/backend/cmd/gridd/main_test.go`, `app/backend/build/frontendembed/` (removed), `app/backend/api/{spa.go,spa_test.go,present.go}`
- **Desktop Electron Shell**: `app/desktop/src/{main.ts,local-daemon.ts,local-daemon.test.ts,bundled-ui.ts,welcome/welcome.ts}`, `app/desktop/tests/e2e/` (and shell demo under `app/desktop/tests/demo/` if `app/desktop/src/` changes)
- **Build, Scripts & CI**: `scripts/build.sh`, `scripts/bench-desktop-latency.sh`, `justfile`, `.github/workflows/release.yml`
- **Docs, Skills & Governance**: `fab/project/constitution.md`, `fab/project/context.md`, `docs/site/install.md`, `docs/site/skill.md`, `docs/site/skill/*.md`, `README.md`
- **PR Evidence**: CLI demo (`app/backend/tests/demo/`) and desktop shell demo (`app/desktop/tests/demo/`) as required by Constitution § PR Evidence

## Open Questions

None — all architectural decisions, scope boundaries, and gating rules are specified by the SHL-179 issue brief, the merged upstream SHL-174/SHL-175/SHL-176 contracts, and the existing codebase.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Target a single scoped PR against `main` referencing `SHL-179` (`Closes SHL-179`) with no public release or tag push. | Explicitly specified in Plan Policy, Completion & Handoff Rule, and SHL-179 Outcome ("Public release requires separate authorization"). | S:100 R:95 A:100 D:100 |
| 2 | Certain | Gate all PR creation, pushing, shipping, and `xk plan result` on `SHL-178` reaching Done with a verified PASS result (polling every 60s if queued/running; retaining local branch and moving SHL-179 to Needs Input on HOLD/invalid evidence). | Explicitly mandated by SHL-179 § Required before opening any PR. | S:100 R:95 A:100 D:100 |
| 3 | Certain | Skip legacy migration, mixed-version compatibility, rollback drills, and browser transition work; support only current builds. | Explicitly stated in SHL-179 § Implementation notes. | S:100 R:95 A:100 D:100 |
| 4 | Certain | Remove mandatory SPA embedding (`app/backend/build/frontendembed` and `scripts/build.sh` / `release.yml` frontend build for Go binaries) while preserving filesystem/Vite dev serving (`just dev`, `just test-e2e`) and all resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`, `/mcp`). | Directly required by SHL-179 ("Remove the mandatory SPA embed... Preserve existing resource endpoints, including code-server and previews") and `just dev`/`just test-e2e` test contracts. | S:90 R:80 A:90 D:85 |
| 5 | Confident | Make OS-supervised `gridd` the default path across `grid daemon` (`start`/`stop`/`restart`/`status` on systemd/launchd hosts), `grid update --post-swap`, `grid doctor`, and Desktop local-server actions (auto-registering via `grid daemon supervise on --now` on first local start when unregistered), while preserving clean non-systemd fallback/error handling and existing test seams. | Aligns both CLI and Desktop clean-install workflows with "Make supervised `gridd` and packaged Grid.app the defaults" without breaking container/unit-test environments where systemd/launchd is absent. | S:75 R:75 A:80 D:70 |
| 6 | Confident | Add SHA256 checksum publishing for desktop release artifacts in `.github/workflows/release.yml` matching `shll-cli`'s fail-closed verification contract without triggering any release. | Closes the direct upstream SHL-176 handoff caveat ("upstream shllai/grid release.yml must include desktop digests in checksums.txt or grid-desktop-checksums.txt before public release") as part of verifying release candidates. | S:70 R:85 A:80 D:75 |
| 7 | Certain | Keep `docs/site/skill.md` ≤ 200 lines and topic pages ≤ 250 lines (except `operator`), synced byte-identically to `app/backend/cmd/grid/skill/` via `scripts/sync-skill.sh`. | Hard contract enforced by `app/backend/cmd/grid/skill_test.go` (`skillCoreLineBudget`, `skillTopicLineBudget`, `TestSkillEmbedMatchesCanonical`) and shll `skill` standard. | S:90 R:95 A:100 D:95 |

7 assumptions (5 certain, 2 confident, 0 tentative, 0 unresolved).
