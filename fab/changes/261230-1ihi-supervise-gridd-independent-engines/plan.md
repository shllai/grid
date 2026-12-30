# Plan: Supervise `gridd` Independently of Live Terminals

**Change**: 261230-1ihi-supervise-gridd-independent-engines
**Intake**: `intake.md`

## Requirements

### Grid Store & Terminal Engine Isolation (`internal/gridstore`)

#### R1: Independent `gmuxd` Engine Lifetimes
`internal/gridstore.MuxManager` SHALL support OS-level engine lifetime isolation via a closed-set `MuxSpawnMode` enum (`auto`, `systemd`, `launchd`, `direct`, with `ParseMuxSpawnMode` and `String()`, overridable by `GRID_MUX_SPAWN_MODE`), persist atomic `<stateDir>/gmuxd.meta.json` metadata alongside `gmuxd.pid`, and isolate per-workspace `gmuxd` daemons from `gridd`'s supervision lifecycle:
- On Linux (`systemd` / `auto` when systemd user manager is reachable and caller is not an isolated test rig): spawn `gmuxd` via `exec.CommandContext` running `systemd-run --user --no-block --unit=grid-mux-<mux_id>.service` with `KillMode=process`, `CollectMode=inactive-or-failed`, `StandardOutput`/`StandardError` appending to `<stateDir>/gmuxd.log`, and explicit `--setenv` passthrough (stripping systemd-injected env vars); read `MainPID` after HMXP `Ping` readiness; and stop the unit via `systemctl --user stop <unit>` in `MuxManager.Stop`.
- On macOS (`launchd` / `auto` when `gui/<uid>` domain is reachable and caller is not an isolated test rig): render an independent plist at `<state>/launchd/mux/ai.shll.grid.mux.<mux_id>.plist` (never under `~/Library/LaunchAgents`) with `ManagedMarker`, `RunAtLoad: true`, `KeepAlive: false`, `AbandonProcessGroup: true`, log paths to `<stateDir>/gmuxd.log`, and clean `EnvironmentVariables`; bootstrap via `launchctl bootstrap gui/<uid> <plist>`; read `pid` from `launchctl print`; and stop via `launchctl bootout` + plist removal in `MuxManager.Stop`.
- In `direct` mode or when OS service-manager isolation is unavailable (containers, non-systemd Linux, SSH-only macOS without `gui/<uid>`, isolated test rigs): fall back cleanly to detached `SysProcAttr{Setsid: true}` while still writing `gmuxd.pid` and `gmuxd.meta.json`.

- **GIVEN** a Linux host with a live systemd user manager and `MuxManager` in `systemd` (or non-isolated `auto`) mode
- **WHEN** `EnsureRunning` starts `gmuxd` for `ws_01J...`
- **THEN** `systemd-run --user` spawns `grid-mux-ws_01J....service` in its own cgroup outside `gridd.service`, `gmuxd.pid` and `gmuxd.meta.json` record the real `MainPID` and unit name, and `Stop` tears down the unit and cleans up `gmuxd.pid`, `gmuxd.meta.json`, and `gmux.sock`.
- **GIVEN** a macOS host with `gui/<uid>` reachable and `MuxManager` in `launchd` mode
- **WHEN** `EnsureRunning` starts `gmuxd` for `ws_01J...`
- **THEN** the plist is written under `<state>/launchd/mux/` (never `~/Library/LaunchAgents`) with `AbandonProcessGroup: true` and `KeepAlive: false`, bootstrapped into `gui/<uid>`, and `Stop` runs `bootout` and removes the transient plist.
- **GIVEN** an isolated test rig or host without systemd/launchd user manager
- **WHEN** `EnsureRunning` runs in `auto` or `direct` mode
- **THEN** `gmuxd` spawns cleanly via detached `Setsid: true` and writes `gmuxd.meta.json` with `spawn_mode: "direct"`.

#### R2: Runtime Identity & Stable `gridd` Binary Resolution
`internal/buildid.Profile` SHALL define distinct supervision identifiers (`SystemdServerUnitName: "gridd.service"`, `LaunchdServerLabel: "ai.shll.grid.gridd"`, `SystemdMuxUnitPrefix: "grid-mux-"`, `LaunchdMuxLabelPrefix: "ai.shll.grid.mux."`) separate from legacy oneshot `grid-daemon.service` / `ai.shll.grid.daemon`. `internal/daemon/autostart.GriddPath()` SHALL resolve the version-stable `gridd` executable sibling to `selfpath.Stable()` (verified regular + executable), falling back to `exec.LookPath("gridd")`.

- **GIVEN** a managed install (`shll` or Homebrew) where `grid` and `gridd` sit in `<prefix>/bin/`
- **WHEN** `autostart.GriddPath()` is called
- **THEN** it returns the stable `<prefix>/bin/gridd` symlink path rather than an ephemeral versioned Cellar/libexec path.

### OS Supervision for `gridd` (`internal/daemon/autostart`)

#### R3: Linux `systemd` User Supervision Backend for `gridd`
`internal/daemon/autostart` SHALL define a platform-neutral `SupervisorBackend` interface (`Install`, `Uninstall`, `Start`, `Stop`, `Restart`, `Status`, `Logs`) with a GOOS self-registration map (`RegisterSupervisor` / `SupervisorFor`, no build tags) and a Linux `systemd` backend managing `~/.config/systemd/user/gridd.service`:
- Unit file MUST carry `SuperviseManagedMarker`, `Type=simple`, `KillMode=process`, `Restart=on-failure`, `RestartSec=2s`, `TimeoutStopSec=15s`, `StartLimitIntervalSec=60s`, `StartLimitBurst=5`, `Environment=GRID_DAEMON_LOG=<escaped-log-path>`, and `ExecStart=<login-shell> -lc "<StartServerScript>"` stripping `systemdInjectedEnv`.
- `Install` MUST preflight `systemctl` + `/run/systemd/system`, resolve and validate the passwd login shell, prove in a clean service-like environment that `gmuxd` is reachable (accepting shll-managed `gmuxd` directly) before writing any file, refuse foreign files lacking `SuperviseManagedMarker`, enable the unit, and enable lingering via unprivileged `loginctl enable-linger` → `sudo` (TTY) / `sudo -n` (non-interactive) with full rollback (disable + remove + `daemon-reload`) on failure.
- `Install --now` and `Start` MUST refuse cleanly with an actionable hint (`grid daemon stop`) when the legacy tmux `grid-daemon` session is already running on the configured port.
- `Stop` MUST stop `gridd.service` intentionally without triggering crash restart and without touching `gmuxd` units or sibling tmux sessions; `Uninstall` MUST refuse foreign files, leave lingering enabled, and leave running `gridd` running unless `Stop: true`.
- `Status` MUST report active state, PID, restart count (`NRestarts`), linger state, last exit/result, staleness, log path, and summary; `Logs` MUST read `journalctl --user -u gridd.service -n N --no-pager` with fallback to `<state>/logs/gridd.log`.

- **GIVEN** a Linux host with systemd user manager, `gmuxd` on login-shell PATH, and lingering enabled (or enableable)
- **WHEN** `Install(ctx, SuperviseInstallOptions{Now: true})` runs
- **THEN** `gridd.service` is written atomically with `Restart=on-failure`, `RestartSec=2s`, `StartLimitBurst=5`, `KillMode=process`, enabled, lingering verified `yes`, and started.
- **GIVEN** lingering cannot be enabled or `gmuxd` is missing from the login-shell PATH
- **WHEN** `Install` runs
- **THEN** it exits non-zero with exact remediation (`sudo loginctl enable-linger <user>` or login-profile hint) and leaves no unit installed or enabled.

#### R4: macOS `launchd` LaunchAgent Supervision Backend for `gridd`
`internal/daemon/autostart` SHALL register a `darwin` `SupervisorBackend` (compiling and unit-testing on all hosts with no build tags) managing `~/Library/LaunchAgents/ai.shll.grid.gridd.plist`:
- Plist MUST carry `SuperviseManagedMarker`, `Label: ai.shll.grid.gridd`, `ProgramArguments` running `<dscl-login-shell> -lc "<script>"` stripping `launchdInjectedEnv`, `RunAtLoad: true`, `KeepAlive: {SuccessfulExit: false}`, `ThrottleInterval: 5`, `AbandonProcessGroup: true`, `StandardOutPath`/`StandardErrorPath` → `<state>/logs/gridd.log`, and `EnvironmentVariables` setting `GRID_DAEMON_LOG`.
- `Status` MUST report `starts_at: "login"` honestly (`login only (not boot)`), parse `launchctl print` (`state`, `pid`, `runs`, `last exit code`) and `launchctl print-disabled`, detect staleness via byte comparison, and refuse foreign plists.
- `Stop` MUST `bootout` `ai.shll.grid.gridd` cleanly (leaving the plist on disk and leaving `ai.shll.grid.mux.*` and sibling tmux sessions running); `Start` and `Restart` MUST use `bootstrap`/`kickstart`/`kickstart -k` (reloading stale plists); `Logs` MUST return the bounded tail of `<state>/logs/gridd.log`.

- **GIVEN** a macOS host where `ai.shll.grid.gridd` is installed
- **WHEN** `gridd` exits non-zero (crash), launchd restarts it after at least `ThrottleInterval` (5s); **WHEN** `Stop` runs (`launchctl bootout`) or `gridd` exits 0, launchd does not respawn it, and independent `ai.shll.grid.mux.*` jobs remain running.

### Sibling Services & Zero-Workspace Startup (`internal/daemon`, `internal/serverboot`)

#### R5: Sibling Service Preservation & Zero-Workspace Headless Startup
`internal/daemon` and `internal/serverboot` SHALL preserve sibling services (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`, embedded `tsnet`) under OS-supervised `gridd` while supporting clean startup with zero workspaces and without tmux:
- `jobDaemonRunning` (`internal/daemon/jobs.go`) and sibling liveness checks (`codeserver.go`, `gui.go`, `openaimcp.go`, `ghhooks.go`) SHALL accept either a live legacy tmux `grid-daemon` session OR a live local Grid HTTP server responding on the configured loopback `host:port` `/api/health`.
- When headless `gridd` starts via `serverboot.Run`, it SHALL initialize `state.db` + durable `host_id` and serve `GET /api/health` cleanly with 0 workspaces, 0 `gmuxd` processes, and even when `tmux` is not installed.
- When optional `tmux` IS present on PATH, headless `gridd` SHALL invoke a best-effort non-blocking `daemon.EnsureSiblings()` honoring each service's existing enablement gates (`gui.enabled`, `openai_mcp.enabled`, `operator.pr_hooks`), and when birthing a fresh `grid-daemon` tmux server on Linux from inside a systemd unit, SHALL isolate that birthing command via `systemd-run --user --scope --unit=grid-siblings.scope` (falling back cleanly to direct exec if unavailable) so sibling sessions survive `gridd.service` stop/crash/restart.

- **GIVEN** an empty `$XDG_STATE_HOME/grid` with zero workspaces and no `tmux` binary on PATH
- **WHEN** `gridd` starts via `serverboot.Run`
- **THEN** `gridd` binds its listener, creates `state.db` with a stable `host_<ULID>`, spawns zero `gmuxd` processes, and answers `GET /api/health` with HTTP 200.
- **GIVEN** supervised `gridd` running outside tmux with sibling `grid-jobs` / `grid-code-server` on `grid-daemon` socket
- **WHEN** `grid daemon run --window test -- ...` executes and `gridd` is subsequently stopped and restarted
- **THEN** the job window spawns cleanly under supervised `gridd` and all sibling tmux sessions remain alive across the `gridd` restart.

### Engine Loss vs Server Loss & Offline Diagnostics

#### R6: Structured Engine Health & Real Engine Loss Reconciliation
`internal/gridstore` SHALL add a closed-set `DaemonEngineStatus` enum (`running`, `not_started`, `engine_lost`, `unreachable`, with `ParseDaemonEngineStatus` and `String()`) and extend `DaemonHealth` additively with `Status`, `PID`, `PIDAlive`, `SocketPresent`, `SpawnMode`, and `Unit`. `probeMux` in `reconcile.go` SHALL populate these fields from `gmuxd.pid`, `gmuxd.meta.json`, `gmux.sock`, OS process liveness (`syscall.Kill(pid, 0)`), and HMXP `Ping`/`ListTerminals` without spawning `gmuxd`:
- `running`: HMXP `Ping`/`ListTerminals` succeeded.
- `not_started`: neither `gmux.sock` nor `gmuxd.pid` exists and no terminal resources expect an active engine (or cleanly stopped).
- `engine_lost`: `gmuxd.pid` records a dead PID, OR `gmux.sock` exists on disk as a stale/refused socket while PID is dead/absent, OR a workspace has persisted terminal resources whose `gmuxd` process/socket disappeared.
- `unreachable`: socket exists and PID is alive (or unknown), but dial/RPC timed out or failed transiently.

- **GIVEN** a workspace with a running terminal whose `gmuxd` process is killed (`SIGKILL`)
- **WHEN** `ReconcileWorkspace` runs
- **THEN** `Daemons[muxID]` reports `Reachable: false`, `Status: "engine_lost"`, `PID: <dead-pid>`, `PIDAlive: false`, distinguishing real engine loss from a never-started workspace (`Status: "not_started"`).

#### R7: Offline Host Diagnostics Engine
`internal/daemon/autostart` SHALL provide `DiagnoseHost(ctx, DiagnoseOptions)` with a closed-set `DiagnosticClassification` enum (`healthy`, `server_down_engines_alive`, `server_up_engine_lost`, `both_down`, `idle`, with `ParseDiagnosticClassification` and `String()`) that executes **completely offline** (never requiring `gridd` to be running):
- Probes OS supervisor status (when supported), legacy tmux daemon status, port owner, and bounded loopback `GET /api/health`.
- Reads `$XDG_STATE_HOME/grid/grid/state.db` read-only (tolerating an absent store for zero-workspace hosts) and scans `$XDG_STATE_HOME/grid/mux/*/` directly, probing each `mux_id` over HMXP (`Ping`, `ListTerminals`, `DescribeTerminal`) to report engine PID, `spawn_mode`, `unit`, `status`, and every live terminal's `terminal_id`, `incarnation`, `state`, `shell_pid`, `foreground_pid`, `foreground_comm`, and `cwd`.
- Probes optional tmux sibling sessions (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`) read-only and includes a bounded `gridd` log tail when the server is stopped/failed.
- Classifies the host cleanly into `healthy`, `server_down_engines_alive` (server loss only — live terminals unaffected), `server_up_engine_lost` (real engine loss while server is up), `both_down`, or `idle`.

- **GIVEN** `gridd` is intentionally stopped or crashed while a workspace's `gmuxd` engine and terminal child process remain alive
- **WHEN** `DiagnoseHost` runs offline
- **THEN** it classifies the host as `server_down_engines_alive` and reports the live `gmuxd` PID, `terminal_id`, `incarnation`, `shell_pid`, and `foreground_pid` along with recovery guidance.
- **GIVEN** `gmuxd` is killed while `gridd` is running
- **WHEN** `DiagnoseHost` runs
- **THEN** it classifies the host as `server_up_engine_lost` and reports the lost `mux_id` with `status: "engine_lost"` and dead PID.

### Opt-In CLI Surface & Verification

#### R8: Opt-In `grid daemon supervise` CLI & `grid doctor` Rows
`app/backend/cmd/grid` SHALL add the opt-in `grid daemon supervise` command tree (`on [--now]`, `off [--stop]`, `start`, `stop`, `restart`, `status`, `logs [--lines N]`, `diagnose`, every subcommand supporting `--json` via `outputSink.Envelope`) while leaving existing `grid daemon start|stop|restart|status|autostart` completely unchanged. `grid doctor` SHALL add an advisory `gridd supervision` row (`OK: true` when off; `Warn: true` on stale registration, lingering off, crash restarts, or server/engine divergence) and enrich the `gmuxd` row with any `engine_lost` stale/dead engines.

- **GIVEN** a host using default transition `grid daemon`
- **WHEN** `grid doctor` and `grid daemon status` run
- **THEN** legacy behavior is unchanged and `gridd supervision` reports `off (opt-in)` with `OK: true`.
- **GIVEN** `grid daemon supervise diagnose --json` runs with `gridd` stopped and live `gmuxd` engines
- **THEN** it exits 0 with a valid `{"ok":true,"result":...}` envelope carrying `classification: "server_down_engines_alive"` and live engine/terminal PIDs.

#### R9: Isolated Engine Survival & Cgroup Proof Tests
The backend test suite SHALL include isolated, hermetic tests (using temporary `HOME`, `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, private loopback ports, private tmux sockets, and cleaned-up transient systemd units — never touching live workspaces or live user units) proving:
1. Headless `gridd` startup without any workspace and without tmux (`GET /api/health` 200 OK, zero `gmuxd` spawned).
2. Real pinned `gmuxd` + live terminal + child process survival across intentional `gridd` stop (`SIGTERM`), `gridd` crash (`SIGKILL`), and fresh `gridd` restart + HMXP reconnect, asserting strictly unchanged `gmuxd` PID, `shell_pid`, child `foreground_pid`, `mux_id`, `terminal_id`, `incarnation`, and output continuity.
3. On Linux hosts with a live systemd user manager (`systemd-run --user`), a real cgroup proof showing `Setsid: true` alone dies when a `KillMode=control-group` transient unit stops, whereas `MuxSpawnSystemd` spawns `gmuxd` in an independent transient unit that survives `gridd`'s unit stop and `SIGKILL` crash with unchanged engine PID, child PID, terminal identity, and output (with guaranteed `t.Cleanup` teardown).
4. Offline diagnostics proving the distinction between server loss (`server_down_engines_alive`) and real engine loss (`server_up_engine_lost` / `both_down`).
5. Sibling tmux session preservation across `gridd` stop and restart on an isolated tmux socket.

- **GIVEN** an isolated test fixture with a live `gridd` server and a workspace terminal running a child process producing output
- **WHEN** `gridd` is intentionally stopped, restarted, crashed with `SIGKILL`, and restarted again
- **THEN** the test records and asserts identical `gmuxd` PID, `shell_pid`, child `foreground_pid`, `(mux_id, terminal_id, incarnation)`, and intact pre/during/post-outage terminal output.

#### R10: Architecture Documentation & CLI Demo Evidence
`docs/specs/architecture.md` SHALL document the opt-in OS supervision contract for `gridd`, independent `gmuxd` engine lifetimes (Linux systemd transient units + lingering; macOS LaunchAgent + independent state-home launchd jobs), sibling preservation, and offline server-vs-engine diagnostics. `app/backend/tests/demo/gridd-supervision.demo` SHALL provide an isolated Before/After CLI transcript runnable via `just demo gridd-supervision --before main`.

- **GIVEN** `just demo gridd-supervision --before main` runs on the throwaway CLI rig
- **THEN** it produces Before/After transcripts showing absence of `grid daemon supervise` before and live `gridd` zero-workspace startup + offline diagnostics distinguishing server loss vs real engine loss after, with zero mutations to live workspaces.

### Design Decisions

#### Separate Supervised Unit Identity (`gridd.service` / `ai.shll.grid.gridd`)
**Decision**: Register opt-in OS-supervised `gridd` under dedicated unit/label names (`gridd.service` on Linux, `ai.shll.grid.gridd` on macOS) separate from legacy oneshot `grid-daemon.service` / `ai.shll.grid.daemon`, with an explicit port/daemon conflict check on start.
**Why**: Keeps the new launch path strictly opt-in during the client–server transition without overwriting or breaking existing `grid daemon autostart` registrations, and makes coexistence and migration explicit.
**Rejected**: Overwriting `grid-daemon.service` / `ai.shll.grid.daemon` in place (breaks rollback and existing transition users) or sharing one unit file with dual templates (ambiguous staleness and conflict state).
*Introduced by*: 261230-1ihi-supervise-gridd-independent-engines

#### Independent OS Jobs for `gmuxd` Engines (`systemd-run --user` / State-Home `launchd` Plist)
**Decision**: Spawn per-workspace `gmuxd` engines into independent transient systemd user units (`grid-mux-<mux_id>.service`) on Linux and independent state-home launchd jobs (`<state>/launchd/mux/ai.shll.grid.mux.<mux_id>.plist`, never under `~/Library/LaunchAgents`) on macOS, falling back to `Setsid: true` only when no OS user manager is reachable or in isolated test rigs.
**Why**: A separate process group (`Setsid`) stays inside the parent unit's cgroup on Linux and is killed by systemd cleanup; an independent transient unit/job gives each workspace engine a lifetime completely decoupled from `gridd` stop, crash, restart, or upgrade while keeping non-systemd hosts and tests hermetic via the `Setsid` fallback.
**Rejected**: Relying solely on `KillMode=process` + `Setsid: true` (fails under default cgroup teardown / `systemctl kill --kill-who=all` and provides no OS-level unit visibility) or placing engine plists in `~/Library/LaunchAgents` (would eagerly auto-launch empty/stopped workspaces at login).
*Introduced by*: 261230-1ihi-supervise-gridd-independent-engines

#### Direct Offline Diagnostics Over `state.db` + `mux/` Sockets
**Decision**: Implement `DiagnoseHost` and `grid daemon supervise status|diagnose` by reading `state.db` read-only and probing `<state>/mux/<mux_id>/gmux.sock` directly over HMXP alongside OS service-manager queries and port-owner probes, classifying outcomes with a closed-set `DiagnosticClassification` enum.
**Why**: When `gridd` is down or crash-looping, HTTP APIs are unreachable; direct local inspection proves whether live agent terminals are still running untouched (`server_down_engines_alive`) vs actually lost (`engine_lost`).
**Rejected**: Requiring `gridd` HTTP endpoints for diagnostics (fails precisely during server outages) or reporting only socket-file existence without HMXP `Ping`/PID liveness checks (cannot distinguish stale sockets from live engines).
*Introduced by*: 261230-1ihi-supervise-gridd-independent-engines

## Tasks

### Phase 1: Setup & Identity

- [x] T001 Add supervision runtime identity fields (`SystemdServerUnitName`, `LaunchdServerLabel`, `SystemdMuxUnitPrefix`, `LaunchdMuxLabelPrefix`) to `app/backend/internal/buildid/buildid.go` and update `app/backend/internal/buildid/buildid_test.go` <!-- R2 -->
- [x] T002 [P] Add `GriddPath()` stable sibling binary resolver in `app/backend/internal/daemon/autostart/gridd_path.go` with unit tests in `app/backend/internal/daemon/autostart/gridd_path_test.go` <!-- R2 -->

### Phase 2: Core Implementation

- [x] T003 Add closed-set `MuxSpawnMode` enum, `gmuxd.meta.json` sidecar, Linux `systemd-run --user` independent transient unit spawning, macOS `<state>/launchd/mux/` independent launchd job spawning, `Setsid` fallback, and mode-aware `Stop()` in `app/backend/internal/gridstore/daemon.go` with cross-platform unit tests in `app/backend/internal/gridstore/daemon_isolation_test.go` <!-- R1 -->
- [x] T004 [P] Add closed-set `DaemonEngineStatus` enum in `app/backend/internal/gridstore/types.go` and enrich `DaemonHealth` + `probeMux` in `app/backend/internal/gridstore/reconcile.go` to distinguish `running`, `not_started`, `engine_lost`, and `unreachable` (with unit tests in `app/backend/internal/gridstore/reconcile_engine_test.go`) <!-- R6 -->
- [x] T005 Add shared `SupervisorBackend` interface, GOOS registry, `SuperviseStatus.Summary()`, `StartServerScript()`, and `SuperviseManagedMarker` in `app/backend/internal/daemon/autostart/supervise.go` with unit tests in `app/backend/internal/daemon/autostart/supervise_test.go` <!-- R3 -->
- [x] T006 Implement Linux `systemd` `gridd.service` supervision backend (`Install`, `Uninstall`, `Start`, `Stop`, `Restart`, `Status`, `Logs`, login-shell `gmuxd` preflight, lingering + rollback, legacy daemon port conflict guard) in `app/backend/internal/daemon/autostart/supervise_systemd.go` with unit tests in `app/backend/internal/daemon/autostart/supervise_systemd_test.go` <!-- R3 -->
- [x] T007 [P] Implement macOS `launchd` `ai.shll.grid.gridd` supervision backend (`Install`, `Uninstall`, `Start`, `Stop`, `Restart`, `Status`, `Logs`, `KeepAlive: {SuccessfulExit: false}`, `ThrottleInterval: 5`, `AbandonProcessGroup: true`, login-only summary) in `app/backend/internal/daemon/autostart/supervise_launchd.go` with cross-platform unit tests in `app/backend/internal/daemon/autostart/supervise_launchd_test.go` <!-- R4 -->

### Phase 3: Integration, Offline Diagnostics & CLI

- [x] T008 Update `app/backend/internal/daemon/` (`jobs.go`, `daemon.go`, `codeserver.go`, `gui.go`, `openaimcp.go`, `ghhooks.go`) and `app/backend/internal/serverboot/boot.go` for supervised-server liveness recognition, optional best-effort sibling ensure on headless `gridd` startup, Linux systemd sibling tmux birth scope isolation, and clean zero-workspace / tmux-absent startup (with tests in `app/backend/internal/daemon/siblings_supervised_test.go` and `app/backend/internal/serverboot/boot_test.go`) <!-- R5 -->
- [x] T009 Implement offline diagnostics (`DiagnoseHost`, `DiagnosticClassification` enum, read-only `state.db` + direct HMXP `mux/*/` probing for engine/terminal/shell/child PIDs, sibling summary, bounded log tail) in `app/backend/internal/daemon/autostart/diagnose.go` with unit tests in `app/backend/internal/daemon/autostart/diagnose_test.go` <!-- R7 -->
- [x] T010 Wire opt-in `grid daemon supervise` subcommand tree (`on`, `off`, `start`, `stop`, `restart`, `status`, `logs`, `diagnose`, all with `--json`) in `app/backend/cmd/grid/daemon_supervise.go` and `app/backend/cmd/grid/daemon.go`, and add `gridd supervision` + `engine_lost` doctor reporting in `app/backend/cmd/grid/doctor.go` (with tests in `app/backend/cmd/grid/daemon_supervise_test.go` and `app/backend/cmd/grid/doctor_test.go`) <!-- R8 --> <!-- rework: align countLostMuxEngines in doctor.go with stale gmux.sock detection -->

### Phase 4: Survival Proofs, Docs & Evidence

- [x] T011 Implement isolated engine-survival & Linux systemd cgroup proof integration tests in `app/backend/internal/gridstore/survival_proof_test.go` (zero-workspace `gridd` startup, stop/SIGKILL-crash/restart/reconnect asserting unchanged `gmuxd` PID + `shell_pid` + child `foreground_pid` + terminal identity + output continuity, real Linux systemd cgroup comparison `Setsid` vs `MuxSpawnSystemd`, offline server-loss vs engine-loss proof, and sibling tmux preservation) <!-- R9 -->
- [x] T012 [P] Document opt-in OS supervision and independent engine lifetimes in `docs/specs/architecture.md`, add isolated CLI demo `app/backend/tests/demo/gridd-supervision.demo`, and verify `just lint`, `just test-backend`, `just test-backend-race`, `just test-demo`, and `just demo gridd-supervision --before main` <!-- R10 -->

## Execution Order

- T001 and T002 unblock T003, T005, T006, T007.
- T005 blocks T006 and T007.
- T003, T004, T006, T007, T008 block T009 and T010.
- T003, T004, T006, T008, T009 block T011.
- T010 blocks T012 (`gridd-supervision.demo` exercises `grid daemon supervise`).

## Acceptance

### Functional Completeness

- [x] A-001 R1: `MuxManager` supports `MuxSpawnMode` (`auto`, `systemd`, `launchd`, `direct`), writes `gmuxd.meta.json`, launches independent transient systemd units on Linux and state-home launchd jobs on macOS (never `~/Library/LaunchAgents`), falls back cleanly to `Setsid`, and tears down mode-appropriately in `Stop()`.
- [x] A-002 R2: `buildid.Current()` exposes distinct supervised server/mux unit & label names (`gridd.service`, `ai.shll.grid.gridd`, `grid-mux-`, `ai.shll.grid.mux.`), and `autostart.GriddPath()` resolves stable sibling `gridd` before `PATH` lookup.
- [x] A-003 R3: Linux `SupervisorBackend` manages `gridd.service` with `Type=simple`, `KillMode=process`, `Restart=on-failure`, `RestartSec=2s`, `StartLimitIntervalSec=60s`, `StartLimitBurst=5`, `GRID_DAEMON_LOG`, login-shell `gmuxd` preflight, lingering + rollback, legacy daemon conflict check, intentional stop without respawn, and `Logs` reading journalctl with file fallback.
- [x] A-004 R4: macOS `SupervisorBackend` manages `ai.shll.grid.gridd` with `KeepAlive: {SuccessfulExit: false}`, `ThrottleInterval: 5`, `AbandonProcessGroup: true`, `StandardOutPath/StandardErrorPath`, login-only summary (`login only (not boot)`), `bootout` intentional stop without respawn, and `Logs` reading `<state>/logs/gridd.log`.
- [x] A-005 R5: Headless `gridd` starts cleanly with zero workspaces and without tmux, recognizes supervised `gridd` in `internal/daemon` sibling/job liveness gates, ensures enabled siblings best-effort when tmux is present, and isolates sibling tmux server birth on Linux inside systemd.
- [x] A-006 R6: `gridstore.DaemonHealth` exposes `DaemonEngineStatus` (`running`, `not_started`, `engine_lost`, `unreachable`), `PID`, `PIDAlive`, `SocketPresent`, `SpawnMode`, and `Unit`, populated read-only by `probeMux` without spawning `gmuxd`.
- [x] A-007 R7: `autostart.DiagnoseHost` runs offline without `gridd`, inspects supervisor + port + `state.db` + `mux/*/` HMXP terminals (recording engine PID, `terminal_id`, `incarnation`, `shell_pid`, `foreground_pid`) + siblings + log tail, and classifies into `DiagnosticClassification`.
- [x] A-008 R8: `grid daemon supervise` (`on`, `off`, `start`, `stop`, `restart`, `status`, `logs`, `diagnose`, all with `--json`) works opt-in while legacy `grid daemon` verbs remain unchanged, and `grid doctor` includes advisory `gridd supervision` and enriched `gmuxd` lost-engine reporting.

### Behavioral Correctness

- [x] A-009 R1: Existing `gridstore` tests using `NewMuxManager` continue to default to hermetic `direct` mode and pass under `-race` without touching host systemd/launchd.
- [x] A-010 R8: Legacy `grid daemon start|stop|restart|status|autostart` commands and tests remain byte-compatible and default when `grid daemon supervise` is not enabled.

### Scenario Coverage

- [x] A-011 R9: Isolated integration test proves headless `gridd` startup without a workspace (`GET /api/health` 200 OK, durable `host_id`, zero `gmuxd` processes).
- [x] A-012 R9: Isolated integration test proves real `gmuxd` + live terminal + child process survival across intentional `gridd` stop, `SIGKILL` crash, and restart/reconnect with recorded unchanged `gmuxd` PID, `shell_pid`, child `foreground_pid`, `(mux_id, terminal_id, incarnation)`, and intact terminal output.
- [x] A-013 R9: Real Linux systemd cgroup test proves `Setsid: true` alone is killed by a `KillMode=control-group` transient unit stop while `MuxSpawnSystemd` survives with unchanged PIDs and cleans up its transient unit on teardown.
- [x] A-014 R9: Offline diagnostics test proves `server_down_engines_alive` when `gridd` stops while `gmuxd` lives, and `server_up_engine_lost` / `both_down` when `gmuxd` dies.
- [x] A-015 R9: Isolated sibling test proves `grid-jobs` / sibling tmux sessions survive `gridd` stop and restart and `daemon.RunJob` works while supervised `gridd` is running without a `grid-daemon` tmux session.
- [x] A-016 R10: `docs/specs/architecture.md` documents the supervision and independent engine contract, and `just demo gridd-supervision --before main` generates clean Before/After CLI transcripts on the isolated rig.

### Edge Cases & Error Handling

- [x] A-017 R3: Linux `Install` rolls back unit disable/removal/daemon-reload cleanly when `loginctl enable-linger` fails, refuses foreign unit files lacking `SuperviseManagedMarker`, and fails before any write when `gmuxd` is missing on the login-shell PATH.
- [x] A-018 R4: macOS `Install`/`Uninstall` refuse foreign plists lacking `SuperviseManagedMarker`, and `DiagnoseHost` handles absent/uninitialized `state.db`, corrupt `gmuxd.meta.json`, and missing log files gracefully without panicking.

### Code Quality

- [x] A-019 Pattern consistency: New Go packages/files follow `internal/daemon/autostart` seam-struct, no-build-tag cross-platform testing, and `cmd/grid` `outputSink.Envelope` patterns.
- [x] A-020 No unnecessary duplication: Shared escaping, login-shell parsing, atomic writes (`fsatomic`), shell quoting (`shellq`), and port-owner probes (`internal/ports`) are reused rather than duplicated.
- [x] A-021 Closed-set enums & exhaustiveness: `MuxSpawnMode`, `DaemonEngineStatus`, and `DiagnosticClassification` are named string types with `Parse*` functions and pass `just lint` (`exhaustive` / `exhaustiveguard`).
- [x] A-022 Bounded subprocesses & security: Every new subprocess call uses `exec.CommandContext` with explicit argv slices, bounded timeouts, and validated `mux_id`/unit/path inputs (zero shell-string injection, Constitution §I).
- [x] A-023 Qualification checks: `just lint`, `just test-backend`, `just test-backend-race`, and `just test-demo` pass with zero live-workspace mutations.

### Security

- [x] A-024 R1: `mux_id` and unit/label/path values passed to `systemd-run`, `systemctl`, `launchctl`, and unit/plist templates are strictly validated (`gmux.ValidateMuxID`, absolute-path & control-char checks, `systemdEscape` / `xml.EscapeText`) preventing unit-directive or shell injection.

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/selfpath/selfpath.go:285` (`LauncherOrStable`) — now has zero callers after `codeServerSelfPath` (`internal/daemon/codeserver.go:83`) switched to `gridCLILauncherOrPath`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Keep OS-supervised `gridd` strictly opt-in under `grid daemon supervise` and dedicated unit/label names (`gridd.service`, `ai.shll.grid.gridd`) so legacy `grid daemon` and `grid daemon autostart` stay intact | Issue brief specifies "Keep the new launch path opt-in" and Constitution § Client–Server Transition retains `grid serve` | S:95 R:90 A:95 D:95 |
| 2 | Certain | Default `NewMuxManager(muxDir, binPath)` to `MuxSpawnDirect` and `NewDefaultMuxManager()` to `MuxSpawnAuto` (honoring `GRID_MUX_SPAWN_MODE` and skipping OS-unit spawn when `HOME` differs from account home unless explicitly forced) | Keeps all existing unit/integration tests and isolated CLI rigs fast and hermetic while enabling automatic OS isolation for real host runs and explicit `GRID_MUX_SPAWN_MODE=systemd` proof tests | S:85 R:90 A:95 D:90 |
| 3 | Confident | Place `SupervisorBackend`, Linux/macOS `gridd` supervision backends, `GriddPath()`, and `DiagnoseHost` in `internal/daemon/autostart` rather than a new package | Directly reuses `systemdInjectedEnv`, `launchdInjectedEnv`, `systemdEscape`, `launchdEscape`, `launchdRun`, `systemdExec`, and login-shell helpers without circular imports or duplication | S:80 R:80 A:90 D:80 |
| 4 | Confident | Recognize a supervised local `gridd` server in `internal/daemon` (`jobDaemonRunning` / sibling liveness) via a short bounded loopback TCP/health probe when the legacy `grid-daemon` tmux session is absent | Allows `grid daemon run`, `code-server`, `gui`, `openai-mcp`, and `gh-hooks` to operate identically under supervised `gridd` without introducing any new state file (Constitution §II) | S:75 R:80 A:85 D:75 |
| 5 | Tentative | Validate macOS `launchd` supervision and independent launchd engine isolation via full cross-platform Go unit tests on Linux CI and record live-Mac `launchctl` verification as a documented host-OS limit in PR evidence | Executing on Linux host `aws-01`; matches existing `launchd_test.go` / `launchd_start_test.go` pattern while remaining transparent about live macOS verification | S:45 R:65 A:35 D:45 |

5 assumptions (2 certain, 2 confident, 1 tentative).
