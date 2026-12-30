# Intake: Supervise `gridd` Independently of Live Terminals

**Change**: 261230-1ihi-supervise-gridd-independent-engines
**Created**: 2026-12-30

## Origin

Initiated from Linear Plan **Grid Client–Server Architecture** (`70174c527c42`), Issue **SHL-172 — C · Supervise the server independently of live terminals** (`https://linear.app/shllai/issue/SHL-172/c-supervise-the-server-independently-of-live-terminals`), in a one-shot `/fab-new` invocation following direct upstream **SHL-170** (PR #10: foreground headless `gridd`, `internal/serverboot`, extended `/api/health`, fail-closed write refusal, dual-binary archives).

> **Plan Goal**: Run one locally packaged Grid.app against multiple headless hosts. The CLI must see the same workspaces. Verify that upgrading or rolling back gridd preserves live agents, terminal identity and plan state on Linux and macOS.
>
> **Outcome and acceptance checks**: First prove engine survival on Linux and macOS. Implement systemd and launchd supervision, independent engine lifetimes, opt-in CLI controls and offline diagnostics. Test startup without a workspace, boot or login, logout behavior, PATH, logs, crash backoff, intentional stop and reconnect. Preserve sibling jobs, GUI, code-server and tunnels. Record unchanged terminal and child PIDs.
>
> **Implementation notes**: Start in `app/backend/internal/daemon/autostart` and `internal/gridstore/daemon.go`. Check systemd user units with lingering and independent launchd jobs. A separate process group alone does not isolate systemd cleanup. Confirm engine PID, child PID, terminal identity and output across stop, crash and restart. Distinguish real engine loss from server loss. Keep the new launch path opt-in.
>
> **Evidence**: Use one PR against main in shllai/grid. Follow the repository's test and evidence rules using isolated fixtures. Record verification, limits and downstream handoff in the PR. Keep live workspaces untouched.

## Why

1. **Running `gridd` under real OS supervision without killing live terminals**: Upstream SHL-170 delivered the foreground headless `gridd` executable, but the existing background lifecycle (`grid daemon start|stop|restart|autostart`) still wraps transition `grid serve` inside a `grid-daemon` tmux session using a **oneshot** OS unit (`Type=oneshot`, `RemainAfterExit=yes`, no `Restart=` / no `KeepAlive`). On headless Linux and macOS hosts, operators need opt-in OS-native supervision (`systemd` user service with lingering on Linux; `launchd` LaunchAgent on macOS) that starts `gridd` directly in the foreground, recovers from server crashes with bounded backoff, honors intentional stops without respawning, survives logout on Linux, and writes structured logs — **without** depending on tmux to host the HTTP server.
2. **`Setsid: true` alone does not protect `gmuxd` engines under OS supervisors**: Today `internal/gridstore/daemon.go` (`MuxManager.EnsureRunning`) spawns per-workspace `gmuxd` daemons with only `syscall.SysProcAttr{Setsid: true}`. Under systemd on Linux, a child process that calls `setsid()` remains inside `gridd.service`'s cgroup — so `systemctl --user stop`, `restart`, or unit cleanup tears down `gmuxd` and kills every running agent PTY unless `gmuxd` is spawned in its **own independent OS unit/cgroup** (`systemd-run --user`). Similarly on macOS, launching `gmuxd` as an **independent launchd job** (distinct from `gridd`'s LaunchAgent, stored under `<state>/launchd/mux/` rather than `~/Library/LaunchAgents`) isolates engine lifetime and resource coalition from `gridd` stop/crash/restart (`bootout`/`kickstart -k`).
3. **Preserving sibling services and diagnosing failures offline**: Moving `gridd` out of the `grid-daemon` tmux session must not break or terminate sibling services (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`, embedded `tsnet` tunnels). Furthermore, when `gridd` itself is stopped or crashed, operators and downstream tooling (`Grid.app`, `grid` CLI, upgrade/rollback workflows) must be able to run **offline diagnostics** that inspect `state.db` and `mux/` directly and clearly distinguish **server loss** (`gridd` down while `gmuxd` engines and agent PIDs remain live and reachable) from **real engine loss** (`gmuxd` process died or socket became stale).

## What Changes

### 1. Engine Survival Proof Harness (Linux & macOS)

Before and alongside implementation, establish reproducible isolated survival verification (never touching live `~/.local/state/grid` or live user units):

- **Linux cgroup survival proof (automated isolated integration test + verification script)**:
  - Demonstrate that a `Setsid: true` child spawned inside a `KillMode=control-group` transient systemd unit is killed on unit stop, proving why process-group detachment alone is insufficient on Linux.
  - Demonstrate with a real pinned `gmuxd` binary + live terminal running a long-lived child process (e.g., shell + `sleep` writing periodic marker lines) that when `gmuxd` is launched into an independent transient systemd user unit (`grid-mux-<mux_id>.service`), stopping the supervised `gridd` unit intentionally, crashing `gridd` via `SIGKILL` (triggering systemd `Restart=on-failure` backoff), and restarting/reconnecting leaves all of the following **strictly unchanged**:
    - `gmuxd` engine PID (`gmuxd.pid` + `/proc/<pid>` verification)
    - Terminal shell PID (`shell_pid`) and active child PID (`foreground_pid`)
    - Terminal identity (`mux_id`, `terminal_id`, `incarnation`)
    - Terminal output/scrollback continuity (lines emitted before and during server outage remain readable after `gridd` reconnects)
  - Verify systemd lingering behavior (unit enabled + `Linger=yes` survives logout / starts at boot without login; rollback when lingering cannot be enabled).
- **macOS survival proof (cross-platform unit tests + isolated harness)**:
  - Verify LaunchAgent plist generation (`KeepAlive: {SuccessfulExit: false}`, `ThrottleInterval`, `AbandonProcessGroup: true`, `StandardOutPath`/`StandardErrorPath`, stripped launchd-injected env) and independent per-engine launchd job lifecycle (`ai.shll.grid.mux.<mux_id>` under `<state>/launchd/mux/`, bootstrapped in `gui/<uid>`, immune to `gridd` `bootout`/`kickstart -k`) via scripted `launchctl` unit tests running on every host (no build tags).
  - Real macOS `launchctl` host verification (GUI login, logout, crash backoff, PID survival) is documented explicitly in PR evidence and handoff limits when executed from a Linux host. <!-- assumed: real macOS launchctl host verification may be unavailable on Linux build hosts and will be recorded as a host-OS verification limit for Parallels macOS runner follow-up -->

### 2. Independent `gmuxd` Engine Lifetimes (`app/backend/internal/gridstore/daemon.go`)

Upgrade `MuxManager` so per-workspace `gmuxd` engines run with true OS-level lifetime independence from `gridd`:

- **Typed spawn-mode enum (`MuxSpawnMode`)** (per `code-quality.md` closed-set rule):
  ```go
  type MuxSpawnMode string

  const (
      MuxSpawnAuto    MuxSpawnMode = "auto"
      MuxSpawnSystemd MuxSpawnMode = "systemd"
      MuxSpawnLaunchd MuxSpawnMode = "launchd"
      MuxSpawnDirect  MuxSpawnMode = "direct"
  )
  ```
  - Export `ParseMuxSpawnMode(string) (MuxSpawnMode, error)` and `(MuxSpawnMode) String() string`.
  - Default `NewDefaultMuxManager()` uses `MuxSpawnAuto` (honoring `GRID_MUX_SPAWN_MODE` env override when set); `NewMuxManager(muxDir, binPath)` for tests defaults to `MuxSpawnDirect` unless overridden via option/setter so existing unit/integration tests remain fast and hermetic.
- **Engine metadata sidecar (`<stateDir>/gmuxd.meta.json`)**:
  - Written atomically (`fsatomic.WriteFile`, mode `0600`) alongside `gmuxd.pid` on spawn:
    ```json
    {
      "pid": 12345,
      "mux_id": "ws_01J...",
      "spawn_mode": "systemd",
      "unit": "grid-mux-ws_01J....service",
      "bin_path": "/path/to/gmuxd",
      "started_at": "2026-12-30T15:00:00Z"
    }
    ```
  - Preserves backward compatibility with existing `gmuxd.pid` readers.
- **Linux independent transient systemd unit (`MuxSpawnSystemd` / `MuxSpawnAuto` on Linux)**:
  - Preflight check: `runtime.GOOS == "linux"`, `/run/systemd/system` exists, `systemd-run` and `systemctl` on PATH, systemd user manager reachable (`systemctl --user show-environment` succeeds under bounded timeout), and caller is NOT an isolated test rig (i.e. `HOME` matches account home and `muxDir` is under default user state, unless `GRID_MUX_SPAWN_MODE=systemd` is explicitly requested).
  - Unit naming: deterministic, validated `grid-mux-<mux_id>.service` (valid because `gmux.ValidateMuxID` already restricts characters; sanitize any disallowed systemd unit chars safely).
  - Spawn command via `exec.CommandContext` (explicit argv slice, never a shell string):
    ```text
    systemd-run --user --no-block --unit=grid-mux-<mux_id>.service
      --description=Grid terminal engine (<mux_id>)
      --property=KillMode=process
      --property=CollectMode=inactive-or-failed
      --property=StandardOutput=append:<stateDir>/gmuxd.log
      --property=StandardError=append:<stateDir>/gmuxd.log
      -- <gmuxd-bin> --state-dir <stateDir> --shards 2 [--no-manifest]
    ```
  - Pass required environment (`HOME`, `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, `PATH`, UTF-8 locale) via `--setenv=KEY=VAL` (excluding systemd-injected variables) so `gmuxd` spawns terminals with the expected PATH and state home.
  - After `gmux.sock` passes HMXP `Ping`, read `MainPID` via `systemctl --user show grid-mux-<mux_id>.service -p MainPID --value` and write `gmuxd.pid` + `gmuxd.meta.json`.
  - On `MuxManager.Stop(muxID)`: if metadata indicates `spawn_mode == "systemd"` and `unit != ""`, run `systemctl --user stop <unit>` (bounded timeout) before falling back to PID signaling and cleaning up `gmuxd.pid` / `gmuxd.meta.json` / `gmux.sock`.
- **macOS independent launchd job (`MuxSpawnLaunchd` / `MuxSpawnAuto` on darwin)**:
  - Preflight check: `runtime.GOOS == "darwin"`, `launchctl` on PATH, `gui/<uid>` domain reachable, and caller is not an isolated test rig (unless `GRID_MUX_SPAWN_MODE=launchd` is explicitly requested).
  - Plist path: `<state>/launchd/mux/ai.shll.grid.mux.<mux_id>.plist` (**never** under `~/Library/LaunchAgents`, so engines never auto-launch at login).
  - Plist properties: `ManagedMarker` comment, `Label = ai.shll.grid.mux.<mux_id>`, `ProgramArguments = [<gmuxd-bin>, "--state-dir", <stateDir>, "--shards", "2", ...]`, `RunAtLoad = true`, `KeepAlive = false`, `AbandonProcessGroup = true`, `StandardOutPath` / `StandardErrorPath` → `<stateDir>/gmuxd.log`, and `EnvironmentVariables` carrying clean `PATH`, `HOME`, `XDG_STATE_HOME` (stripping `XPC_SERVICE_NAME`, `XPC_FLAGS`, `OSLogRateLimit`).
  - Bootstrap into `gui/<uid>` (`launchctl bootstrap gui/<uid> <plist>`, unloading any stale stopped job first if needed), wait for `gmux.sock` HMXP `Ping`, read `pid = N` from `launchctl print gui/<uid>/<label>`, write `gmuxd.pid` + `gmuxd.meta.json`.
  - On `MuxManager.Stop(muxID)`: run `launchctl bootout gui/<uid>/<label>`, remove the transient plist, then clean up `gmuxd.pid` / `gmuxd.meta.json` / `gmux.sock`.
- **Direct fallback (`MuxSpawnDirect`)**:
  - Preserves existing detached `Setsid: true` launch whenever OS service-manager isolation is unavailable (containers, non-systemd Linux, SSH-only macOS without `gui/<uid>`, test rigs), writing `gmuxd.pid` + `gmuxd.meta.json` (`spawn_mode: "direct"`).
  - All OS touchpoints sit behind injectable struct seams so unit tests exercise `systemd`, `launchd`, `auto` fallback, and `direct` modes on any host without touching the real host service manager.

### 3. OS Supervision for `gridd` (`app/backend/internal/daemon/autostart` + `internal/buildid`)

Add opt-in OS supervision for foreground headless `gridd` alongside (and without breaking) legacy oneshot `grid daemon autostart`:

- **Identity additions in `internal/buildid/buildid.go`**:
  - `SystemdServerUnitName: "gridd.service"` (distinct from legacy `grid-daemon.service`)
  - `LaunchdServerLabel: "ai.shll.grid.gridd"` (distinct from legacy `ai.shll.grid.daemon`)
  - `LaunchdMuxLabelPrefix: "ai.shll.grid.mux."`
  - `SystemdMuxUnitPrefix: "grid-mux-"`
- **Stable `gridd` binary resolution (`internal/daemon/autostart` / `internal/selfpath`)**:
  - Add `GriddPath() (string, error)` resolving the sibling `gridd` binary next to `selfpath.Stable()` (`filepath.Join(filepath.Dir(stableGrid), "gridd")`, verified regular+executable), with fallback to `exec.LookPath("gridd")`. Survives `shll` and Homebrew upgrades without pointing at deleted versioned dirs.
- **Shared supervision interface (`SupervisorBackend` in `internal/daemon/autostart/supervise.go`)**:
  - Methods (all idempotent, bounded `exec.CommandContext` with argv slices):
    - `Install(ctx, SuperviseInstallOptions{Now, NonInteractive}) (SuperviseResult, error)` — registers unit/plist (and enables lingering on Linux, rolling back on failure); with `Now`, also starts `gridd`.
    - `Uninstall(ctx, SuperviseUninstallOptions{Stop}) (SuperviseResult, error)` — removes managed unit/plist; leaves running `gridd` alone unless `Stop: true`; never touches lingering; refuses foreign files lacking `SuperviseManagedMarker`.
    - `Start(ctx) error` / `Stop(ctx) error` / `Restart(ctx) error` — explicit lifecycle operations through `systemctl --user` / `launchctl`. Intentional `Stop` stops `gridd` cleanly without triggering crash restart and **never** stops `gmuxd` engines or sibling tmux sessions.
    - `Status(ctx) (SuperviseStatus, error)` — reports `platform`, `manager`, `name`, `path`, `registered`, `enabled`, `active` (running/stopped/activating/failed), `pid`, `starts_at` (`boot` | `login`), `linger` (Linux), `restart_count`, `last_exit_code`, `last_result`, `gridd_path`, `shell`, `log_path`, `stale`, `hints`, plus `Summary()` reusing consistent vocabulary (`running (boot)`, `stopped (boot)`, `failed (boot)`, `running (login only)`, `off`, etc.).
    - `Logs(ctx, lines int) (string, error)` — reads recent `gridd` logs (`journalctl --user -u gridd.service -n N --no-pager` with fallback to `<state>/logs/gridd.log` on Linux; `<state>/logs/gridd.log` tail on macOS).
  - GOOS registry (`RegisterSupervisor(goos, ctor)` / `SupervisorFor(goos)`), no build tags so both backends compile and test on every OS.
- **Linux `systemd` supervision backend (`internal/daemon/autostart/supervise_systemd.go`)**:
  - Unit path: `<os.UserConfigDir()>/systemd/user/gridd.service`.
  - Preflight checks before writing anything:
    1. `systemctl` on PATH and `/run/systemd/system` present (`sd_booted`).
    2. Login shell from `getent passwd` (executable, not `nologin`/`false`).
    3. Clean service-like environment probe: `<login shell> -lc 'command -v gmuxd'` (accepting managed `<shll>/bin/gmuxd` directly) — ensures `gridd` will find `gmuxd` at boot; fails cleanly with profile hints (`~/.profile`, `~/.zprofile`, Homebrew `brew shellenv`) before writing anything.
  - Unit template (`SuperviseManagedMarker` header):
    ```ini
    # Managed by grid daemon supervise — rewritten by `grid daemon supervise on`, removed by `off`. Do not edit.
    [Unit]
    Description=Grid headless server (gridd)
    After=network-online.target

    [Service]
    Type=simple
    KillMode=process
    Restart=on-failure
    RestartSec=2s
    TimeoutStopSec=15s
    StartLimitIntervalSec=60s
    StartLimitBurst=5
    Environment=GRID_DAEMON_LOG=<escaped-log-path>
    ExecStart=<login shell> -lc "exec env -u 'INVOCATION_ID' -u 'JOURNAL_STREAM' -u 'MANAGERPID' -u 'SYSTEMD_EXEC_PID' -u 'MEMORY_PRESSURE_WATCH' -u 'MEMORY_PRESSURE_WRITE' '<gridd>'"

    [Install]
    WantedBy=default.target
    ```
  - Ensures lingering via the existing unprivileged `loginctl enable-linger` → `sudo` (TTY) / `sudo -n` (non-interactive) ladder, with full rollback on failure (disable + remove managed unit + `daemon-reload`).
  - `Status` queries `systemctl --user show gridd.service -p ActiveState -p SubState -p MainPID -p NRestarts -p Result -p ExecMainStatus -p ExecMainStartTimestampMonotonic`.
  - `Stop` runs `systemctl --user stop gridd.service` (clean SIGTERM; `Restart=on-failure` ensures intentional stop stays stopped and does NOT respawn).
  - `Start` / `Restart` run `systemctl --user start|restart gridd.service`.
  - Conflict guard on `Install --now` / `Start`: if legacy tmux `grid-daemon` session is already holding the configured port, surface a clear actionable error naming `grid daemon stop` rather than entering a crash-loop on `address already in use`.
- **macOS `launchd` supervision backend (`internal/daemon/autostart/supervise_launchd.go`)**:
  - Plist path: `~/Library/LaunchAgents/ai.shll.grid.gridd.plist`; log path: `<state>/logs/gridd.log` (ensuring both dirs exist before write/bootstrap).
  - Plist structure (`SuperviseManagedMarker` XML comment):
    - `Label`: `ai.shll.grid.gridd`
    - `ProgramArguments`: `[<login shell>, "-lc", "exec env -u 'XPC_SERVICE_NAME' -u 'XPC_FLAGS' -u 'OSLogRateLimit' '<gridd>'"]`
    - `RunAtLoad`: `<true/>`
    - `KeepAlive`: `<dict><key>SuccessfulExit</key><false/></dict>` (restarts after crash/non-zero exit/SIGKILL; stays stopped after clean exit 0 or `launchctl bootout`)
    - `ThrottleInterval`: `<integer>5</integer>` (crash backoff floor)
    - `AbandonProcessGroup`: `<true/>` (never kills sibling processes on stop/bootout)
    - `StandardOutPath` & `StandardErrorPath`: `<state>/logs/gridd.log`
    - `EnvironmentVariables`: `GRID_DAEMON_LOG` set to `<state>/logs/gridd.log` (plus caller `PATH` when configured/needed)
  - `Install`: writes plist if changed, runs `launchctl enable gui/<uid>/ai.shll.grid.gridd`; with `--now`, triggers `bootstrap` / `kickstart -k` (or `bootout` + `bootstrap` on stale plist). Reports `starts_at: "login"` honestly (`login only (not boot)`).
  - `Stop`: runs `launchctl bootout gui/<uid>/ai.shll.grid.gridd` (leaves plist on disk and enabled for next login, stops `gridd` cleanly without respawning, leaves all `ai.shll.grid.mux.*` engine jobs and sibling tmux sessions running).
  - `Start`: `bootstrap` if not loaded, else `kickstart` (without `-k` if running).
  - `Restart`: `kickstart -k gui/<uid>/ai.shll.grid.gridd` (or `bootout` + `bootstrap` if plist stale/unloaded).
  - `Status`: parses `launchctl print gui/<uid>/ai.shll.grid.gridd` (`state = running|not running`, `pid = N`, `runs = N`, `last exit code = ...`) and `launchctl print-disabled gui/<uid>`.

### 4. Preserving Sibling Jobs, GUI, Code-Server, and Tunnels

Ensure all sibling services survive and remain operational when `gridd` runs under OS supervision (no tmux `=grid-daemon:=serve` session):

- **Supervised server awareness in `internal/daemon/`**:
  - Update `jobDaemonRunning` (`internal/daemon/jobs.go`) and sibling liveness checks (`internal/daemon/openaimcp.go`, `internal/daemon/ghhooks.go`, `internal/daemon/codeserver.go`, `internal/daemon/gui.go`) so they accept EITHER the legacy tmux `grid-daemon` session OR a live local Grid server (verified via loopback health probe / configured port listener), so `grid daemon run --window ...`, `grid code-server restart`, `grid gui ...`, `grid openai-mcp`, and `gh-hooks` work seamlessly under supervised `gridd`.
- **Optional best-effort sibling ensure on `serverboot.Run` startup**:
  - When `gridd` starts in headless mode (`ServerModeHeadless`), if optional `tmux` is present on PATH (never failing or warning loudly when tmux is absent, and never requiring any workspace to exist): run best-effort `daemon.EnsureSiblings()` (`ensureCodeServer`, `ensureGUI`, `ensureOpenAIMCP`, `ensureGHHooks`) asynchronously or non-blocking after startup, respecting each service's existing enablement gate (`gui.enabled`, `openai_mcp.enabled`, `operator.pr_hooks`).
  - When birthing a fresh `grid-daemon` tmux server for sibling sessions from inside a Linux systemd unit (`INVOCATION_ID` or cgroup detection), isolate the birthing tmux server into its own transient scope (`systemd-run --user --scope --unit=grid-siblings.scope ...`, falling back cleanly to direct exec when unavailable) AND keep `KillMode=process` on `gridd.service` so stopping, crashing, or restarting `gridd.service` NEVER terminates `grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, or `grid-gh-hooks`.
- **Startup without a workspace**:
  - Verify `gridd` starts cleanly on an empty `$XDG_STATE_HOME/grid` (zero workspaces, zero `gmuxd` processes spawned, optional tmux absent), initializes `state.db` + `host_id`, binds the listener, and serves `GET /api/health` immediately.
- **Tunnels**:
  - Embedded `tsnet` shuts down cleanly on `gridd` SIGTERM and re-establishes on restart from durable `<state>/tsnet/` state; `grid-openai-mcp` tunnel-client continues running untouched in its sibling tmux session across `gridd` restarts.

### 5. Distinguishing Real Engine Loss from Server Loss & Offline Diagnostics

Make engine-vs-server failure modes explicit in both the store reconciliation model and offline CLI diagnostics:

- **Typed engine status in `internal/gridstore/reconcile.go` & `types.go`**:
  - Add closed-set enum `DaemonEngineStatus` (`ParseDaemonEngineStatus`, `String()`):
    - `EngineRunning = "running"` — `gmux.sock` dialed and answered HMXP `Ping` / `ListTerminals`
    - `EngineNotStarted = "not_started"` — no `gmux.sock` and no `gmuxd.pid` (lazy engine never spawned or cleanly stopped)
    - `EngineLost = "engine_lost"` — `gmuxd.pid` exists with dead PID, OR `gmux.sock` exists but refuses connections (`ECONNREFUSED` / stale socket), OR workspace has persisted terminal resources whose engine disappeared unexpectedly
    - `EngineUnreachable = "unreachable"` — socket present and PID alive (or unknown), but dial/RPC timed out or failed transiently
  - Extend `gridstore.DaemonHealth` additively:
    ```go
    type DaemonHealth struct {
        MuxID         string             `json:"mux_id"`
        Reachable     bool               `json:"reachable"`
        Status        DaemonEngineStatus `json:"status,omitempty"`
        PID           int                `json:"pid,omitempty"`
        PIDAlive      *bool              `json:"pid_alive,omitempty"`
        SocketPresent bool               `json:"socket_present,omitempty"`
        SpawnMode     MuxSpawnMode       `json:"spawn_mode,omitempty"`
        Unit          string             `json:"unit,omitempty"`
        Error         string             `json:"error,omitempty"`
    }
    ```
  - Populate these fields in `probeMux` from `gmuxd.pid`, `gmuxd.meta.json`, `os.Stat(gmux.sock)`, `syscall.Kill(pid, 0)`, and HMXP `Ping`/`ListTerminals` (never spawning `gmuxd`).
- **Offline diagnostics engine (`internal/daemon/diagnose` or `internal/daemon/autostart/diagnose.go`)**:
  - Works **completely offline** (zero dependency on `gridd` being up or reachable over HTTP):
    1. **Server state**: checks OS supervisor (`SupervisorFor(goos).Status`), legacy tmux daemon (`daemon.IsRunning`), port owner (`ports.FindPortOwner`), and bounded HTTP `GET /api/health` probe on configured `host:port`.
    2. **Engine state**: opens `$XDG_STATE_HOME/grid/grid/state.db` read-only (handles absent/uninitialized store cleanly for zero-workspace hosts) AND scans `$XDG_STATE_HOME/grid/mux/*/` directories; for each `mux_id`, inspects `gmuxd.pid`, `gmuxd.meta.json`, `gmux.sock`, OS process liveness, and dials HMXP `Ping` + `ListTerminals` + `DescribeTerminal` directly to report:
       - Engine `mux_id`, workspace slug/ID, `status` (`running` / `not_started` / `engine_lost` / `unreachable`), `pid`, `spawn_mode`, `unit`/`job_label`
       - Each live terminal's `terminal_id`, `incarnation`, `state`, `shell_pid`, `foreground_pid`, `foreground_comm`, `cwd`
    3. **Sibling state**: probes optional tmux sibling sessions (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`) and code-server port / GUI socket reachability without mutating anything.
    4. **Top-level verdict (`DiagnosticClassification` closed-set enum)**:
       - `healthy` — server running & all active engines reachable
       - `server_down_engines_alive` — **server loss only**: `gridd` is stopped/crashed/unreachable, while live `gmuxd` engines and terminals are still running untouched (prints exact surviving engine & child PIDs + recovery command)
       - `server_up_engine_lost` — **real engine loss**: `gridd` is running, but one or more workspace engines died (`engine_lost`)
       - `both_down` — server down and at least one expected engine lost
       - `idle` — server stopped and no active/lost engines (e.g., clean stopped host or zero workspaces)
    5. **Log tail**: includes bounded tail of `gridd` logs when server is failed/stopped (never failing if log is absent).

### 6. Opt-In CLI Controls (`app/backend/cmd/grid/`)

Keep legacy `grid daemon start|stop|restart|status|autostart` untouched and default; add opt-in supervision controls under `grid daemon supervise` (plus `grid doctor` visibility):

- **`grid daemon supervise`** (`cmd/grid/daemon_supervise.go`):
  - `grid daemon supervise on [--now] [--json]` — install & enable supervised `gridd` unit/LaunchAgent (Linux: verifies login-shell `gmuxd` + enables lingering with rollback on failure; macOS: writes & enables LaunchAgent reporting `login only (not boot)`). With `--now`, starts `gridd` immediately (refusing if legacy tmux daemon holds the port).
  - `grid daemon supervise off [--stop] [--json]` — remove supervised `gridd` unit/LaunchAgent (never stops `gridd` unless `--stop` is passed; never disables lingering; never touches `gmuxd` engines or sibling sessions; refuses foreign files).
  - `grid daemon supervise start [--json]` — start registered supervised `gridd` through the OS service manager.
  - `grid daemon supervise stop [--json]` — intentionally stop supervised `gridd` cleanly (does not trigger crash restart; leaves all `gmuxd` engines and siblings alive).
  - `grid daemon supervise restart [--json]` — restart supervised `gridd` through the OS service manager (leaves all `gmuxd` engines and siblings alive).
  - `grid daemon supervise status [--json]` — offline-capable status combining OS supervisor status, port owner, and per-workspace `gmuxd` engine summary (server-vs-engine verdict).
  - `grid daemon supervise logs [--lines N] [--json]` — show recent `gridd` supervisor/daemon logs (default 50 lines).
  - `grid daemon supervise diagnose [--json]` — full offline diagnostic report (server, every `gmuxd` engine with terminal/shell/child PIDs, sibling services, classification verdict, and bounded log tail).
- **`grid doctor` (`cmd/grid/doctor.go`)**:
  - Add an advisory `gridd supervision` row (always `OK: true` when off; warns on stale registration, lingering off, crash restarts, or server-down/engine-lost divergence when registered).
  - Enrich the `gmuxd` doctor row to note any `engine_lost` stale sockets/dead PIDs alongside active workspace daemon count.
- **CLI Demo Evidence (`app/backend/tests/demo/gridd-supervision.demo`)**:
  - Isolated Before/After CLI transcript demonstrating `grid daemon supervise --help`, offline diagnostics distinguishing server loss vs real engine loss with real `gmuxd` + recorded terminal/child PIDs, and startup without a workspace.

## Affected Memory

- `hexokit/daemon-autostart`: (modify) Document opt-in OS supervision for `gridd` (`gridd.service` on Linux with `Restart=on-failure` backoff + lingering; `ai.shll.grid.gridd` on macOS with `KeepAlive` on crash + `ThrottleInterval`), `grid daemon supervise` CLI verbs, conflict guard against legacy tmux daemon, and offline diagnostics.
- `hexokit/daemon-lifecycle`: (modify) Document supervised `gridd` startup without tmux/workspace, `KillMode=process` + sibling scope isolation, supervised-server awareness in `RunJob`/siblings, and preservation of `grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, and `tsnet` across `gridd` stop/crash/restart.
- `hexokit/grid-store`: (modify) Document `MuxManager` independent OS engine lifetimes (`MuxSpawnMode` enum: `systemd` transient unit `grid-mux-<mux_id>.service`, `launchd` state-home job `ai.shll.grid.mux.<mux_id>`, `direct` `Setsid` fallback), `gmuxd.meta.json`, and `DaemonEngineStatus` (`running`/`not_started`/`engine_lost`/`unreachable`) reconciliation distinguishing real engine loss from server loss.
- `hexokit/architecture/cli`: (modify) Document `grid daemon supervise` subcommand tree (`on|off|start|stop|restart|status|logs|diagnose`) and updated `grid doctor` rows (`gridd supervision` + `gmuxd` lost-engine detection).
- `hexokit/architecture/testing`: (modify) Document the isolated engine-survival and systemd-cgroup verification harness and `gridd-supervision.demo` CLI transcript.

## Impact

- **Backend Go packages**:
  - `app/backend/internal/buildid/` — new `SystemdServerUnitName`, `LaunchdServerLabel`, `SystemdMuxUnitPrefix`, `LaunchdMuxLabelPrefix` fields
  - `app/backend/internal/daemon/autostart/` — `supervise.go`, `supervise_systemd.go`, `supervise_launchd.go`, `diagnose.go`, `gridd_path.go` (+ comprehensive `_test.go` files)
  - `app/backend/internal/gridstore/` — `daemon.go` (independent systemd/launchd engine spawning, `MuxSpawnMode`, `gmuxd.meta.json`, `Stop()`), `types.go` (`DaemonEngineStatus`), `reconcile.go` (enriched `DaemonHealth` probing) (+ unit & isolated survival integration tests)
  - `app/backend/internal/daemon/` — `jobs.go`, `codeserver.go`, `gui.go`, `openaimcp.go`, `ghhooks.go`, `daemon.go` (supervised server liveness awareness, optional sibling ensure helper, systemd sibling server birth scope isolation)
  - `app/backend/internal/serverboot/` — `boot.go` (optional best-effort sibling ensure hook for headless `gridd` when tmux is present, clean zero-workspace startup)
  - `app/backend/cmd/grid/` — `daemon.go`, `daemon_supervise.go`, `doctor.go` (+ unit tests)
- **Specs & Docs**:
  - `docs/specs/architecture.md` — add opt-in OS supervision and independent engine lifetime contract under Standalone Grid Architecture
  - `fab/project/constitution.md` — check whether § Self-Improvement Safety needs a brief cross-reference clarifying that opt-in OS supervision (`systemd`/`launchd`) for headless `gridd` uses OS service managers (not an in-process supervisor loop) while keeping tmux-based `grid daemon` intact during transition
- **Demo / Verification**:
  - `app/backend/tests/demo/gridd-supervision.demo` — isolated CLI Before/After evidence transcript via `just demo`
  - Isolated Linux systemd survival verification test/script (temp dirs, private ports, transient units cleaned up on exit; live workspaces and user units never touched)

## Open Questions

- None blocking; the macOS live-host `launchctl` verification coverage depends on whether a macOS host / Parallels runner is reachable before merge (cross-platform unit tests will verify all macOS plist/launchctl/engine-isolation logic regardless, and any live-host limit will be recorded explicitly in the PR body).

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Keep OS-supervised `gridd` strictly opt-in and leave legacy tmux-hosted `grid daemon` / `grid daemon autostart` intact as default | Issue brief explicitly specifies "Keep the new launch path opt-in" and Constitution § Client–Server Transition retains `grid serve` for the transition release | S:95 R:90 A:95 D:95 |
| 2 | Certain | Isolate Linux `gmuxd` engines via independent transient systemd user units (`systemd-run --user --unit=grid-mux-<mux_id>.service`) with `Setsid` fallback when systemd user manager is absent or in isolated test rigs | Brief explicitly states "A separate process group alone does not isolate systemd cleanup" and "Check systemd user units with lingering"; fallback keeps containers and tests hermetic | S:90 R:85 A:95 D:90 |
| 3 | Certain | Isolate macOS `gmuxd` engines via independent on-demand launchd jobs (`<state>/launchd/mux/ai.shll.grid.mux.<mux_id>.plist`) with `AbandonProcessGroup: true`, never under `~/Library/LaunchAgents`, with `Setsid` fallback | Brief specifies "independent launchd jobs"; mirrors existing `launchd_start.go` state-home plist pattern so engines survive `gridd` `bootout`/`kickstart -k` without registering login items | S:85 R:85 A:90 D:85 |
| 4 | Certain | Add typed `DaemonEngineStatus` enum (`running`/`not_started`/`engine_lost`/`unreachable`) to `gridstore.DaemonHealth` and build offline CLI diagnostics reading `state.db` + `mux/` directly | Directly implements "offline diagnostics" and "Distinguish real engine loss from server loss" while following `code-quality.md` closed-set enum convention | S:85 R:80 A:90 D:80 |
| 5 | Confident | Use dedicated OS unit/label names (`gridd.service` on Linux, `ai.shll.grid.gridd` on macOS) separate from legacy oneshot `grid-daemon.service` / `ai.shll.grid.daemon` | Prevents clobbering existing transition autostart registrations and makes opt-in migration and conflict detection unambiguous | S:75 R:75 A:85 D:75 |
| 6 | Confident | Expose opt-in CLI controls under `grid daemon supervise` (`on`, `off`, `start`, `stop`, `restart`, `status`, `logs`, `diagnose`, all with `--json` envelope) plus advisory `grid doctor` rows | Mirrors existing `grid daemon autostart` verb pattern under `grid daemon`, leaves legacy verbs unchanged, and stays consistent with toolkit CLI standards | S:70 R:75 A:80 D:65 |
| 7 | Confident | Configure crash backoff via OS-native primitives: Linux `Restart=on-failure`, `RestartSec=2s`, `StartLimitIntervalSec=60s`, `StartLimitBurst=5`; macOS `KeepAlive: {SuccessfulExit: false}`, `ThrottleInterval: 5` | Standard systemd/launchd semantics: recovers from crashes with bounded backoff while keeping intentional stops (`stop`/`bootout`/exit 0) stopped | S:70 R:85 A:80 D:70 |
| 8 | Confident | Preserve sibling services (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`, `tsnet`) via `KillMode=process` / `AbandonProcessGroup: true`, transient scope isolation for sibling tmux birth on Linux, and supervised-server liveness awareness in `internal/daemon` | Ensures sibling services stay alive across `gridd` stop/crash/restart and remain operable when `gridd` runs outside tmux, while keeping tmux strictly optional | S:75 R:75 A:85 D:75 |
| 9 | Tentative | Verify macOS `launchd` supervision and independent launchd engine survival via comprehensive cross-platform Go unit tests (no build tags) and document live macOS `launchctl` host verification as an explicit host-OS limit if no macOS host is available during execution | Current build host is Linux (`aws-01`); cross-platform unit tests follow existing `launchd_test.go` / `launchd_start_test.go` precedent while recording live-Mac verification honestly in PR evidence and handoff | S:45 R:65 A:35 D:45 |

9 assumptions (4 certain, 4 confident, 1 tentative, 0 unresolved).
