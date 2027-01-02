package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"grid/internal/apphome"
	"grid/internal/codebridge"
	"grid/internal/codeserver"
	"grid/internal/config"
	"grid/internal/cron"
	"grid/internal/daemon"
	"grid/internal/daemon/autostart"
	"grid/internal/fabconfig"
	"grid/internal/gigfacts"
	"grid/internal/gmux"
	"grid/internal/gridpages"
	"grid/internal/gui"
	"grid/internal/hop"
	"grid/internal/linear"
	"grid/internal/mcp"
	"grid/internal/portpolicy"
	"grid/internal/settings"
	"grid/internal/tailnet"
	"grid/internal/tmux"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// tmuxVersionProbe is the seam for the PATH tmux version probe, shared by the
// doctor tmux row and the serve-startup warning — tests substitute it to
// drive the below-floor / unknown branches without a real tmux.
var tmuxVersionProbe = tmux.CurrentVersion

// gmuxd / Grid seams — tests substitute these to drive gmuxd primary and
// optional-tmux doctor verdicts without host-dependent binaries.
var (
	gmuxdLookPathFn = exec.LookPath
	gmuxdVersionFn  = probeGmuxdVersion
	gmuxdMuxDirFn   = apphome.MuxDir
	gridStoreDirFn  = apphome.GridDir
	tmuxRealFindFn  = findRealTmux
)

const gmuxdVersionTimeout = 5 * time.Second

func probeGmuxdVersion(ctx context.Context, bin string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func probeGridStoreNote() string {
	dir, err := gridStoreDirFn()
	if err != nil {
		return fmt.Sprintf("store unresolvable: %v", err)
	}
	dbPath := filepath.Join(dir, "state.db")
	info, err := os.Stat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "store uninitialized"
		}
		return fmt.Sprintf("store error: %v", err)
	}
	if info.IsDir() {
		return "store error: state.db is a directory"
	}
	return "store ok"
}

func gmuxdCheck() doctorCheck {
	check := doctorCheck{Name: "gmuxd", OK: true}
	bin, err := gmuxdLookPathFn("gmuxd")
	if err != nil {
		check.OK = false
		check.Hint = "install gmuxd from shllai/gmux (`scripts/ensure-pinned-gmux.sh` or `shll install gmux`) and ensure it is on PATH"
		return check
	}

	ctx, cancel := context.WithTimeout(context.Background(), gmuxdVersionTimeout)
	defer cancel()
	ver, verErr := gmuxdVersionFn(ctx, bin)
	if verErr != nil {
		check.OK = false
		check.failLabel = "gmuxd"
		check.Hint = fmt.Sprintf("gmuxd --version failed (%v) — reinstall from shllai/gmux", verErr)
		return check
	}
	if ver == "" {
		ver = bin
	}

	running := 0
	lost := 0
	if muxDir, dirErr := gmuxdMuxDirFn(); dirErr == nil {
		running = gmux.CountActiveSockets(muxDir)
		lost = countLostMuxEngines(muxDir)
	}
	storeNote := probeGridStoreNote()
	if lost > 0 {
		check.Warn = true
		check.Note = fmt.Sprintf("%s (primary; %d active workspace daemon(s); %d engine_lost; %s — run `grid daemon supervise diagnose`)", ver, running, lost, storeNote)
		return check
	}
	check.Note = fmt.Sprintf("%s (primary; %d active workspace daemon(s); %s)", ver, running, storeNote)
	return check
}

func countLostMuxEngines(muxDir string) int {
	if muxDir == "" {
		return 0
	}
	entries, err := os.ReadDir(muxDir)
	if err != nil {
		return 0
	}
	lost := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(muxDir, entry.Name())
		pid, perr := gridpages.ReadMuxPID(dir)
		if perr != nil {
			if meta, merr := gridpages.ReadMuxMeta(dir); merr == nil && meta.PID > 0 {
				pid = meta.PID
				perr = nil
			}
		}
		if perr == nil && pid > 0 {
			if kerr := syscall.Kill(pid, 0); kerr != nil && !errors.Is(kerr, syscall.EPERM) {
				lost++
			}
			continue
		}
		sockPath := filepath.Join(dir, "gmux.sock")
		if info, serr := os.Stat(sockPath); serr == nil && info.Mode()&os.ModeSocket != 0 {
			conn, derr := net.DialTimeout("unix", sockPath, 200*time.Millisecond)
			if derr != nil {
				if errors.Is(derr, syscall.ECONNREFUSED) {
					lost++
				}
			} else {
				_ = conn.Close()
			}
		}
	}
	return lost
}

// doctorCheck is one dependency check in the --json report. `ok` is the pass
// flag; `warn` marks an advisory warning that renders [WARN] while keeping
// `ok: true` and exit 0; `hint` carries the remediation string on failure
// (empty when ok); `note` carries informational state on a passing check (e.g.
// an optional artifact reported as not installed).
type doctorCheck struct {
	Name      string                           `json:"name"`
	OK        bool                             `json:"ok"`
	Warn      bool                             `json:"warn,omitempty"`
	Hint      string                           `json:"hint,omitempty"`
	Note      string                           `json:"note,omitempty"`
	Preflight *gridpages.WriterPreflightReport `json:"preflight,omitempty"`
	// failLabel overrides the human [FAIL] row's default "<name> not found"
	// lead-in for checks whose failures are not absences (the shim check fails
	// on mis-wiring, not on a missing binary). Unexported on purpose: it is
	// human rendering only and never appears in --json.
	failLabel string
}

// doctorReport is the top-level --json document. `ok` is the overall verdict:
// worst-check-wins — false when any check failed (Principle 4 aggregation rule).
type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

// runDoctorChecks performs every dependency check and returns the structured
// report. It is pure of any output stream so both the human and JSON renderers
// consume the same result — the single source of truth for the verdict.
func runDoctorChecks() doctorReport {
	report := doctorReport{OK: true}

	gm := gmuxdCheck()
	report.Checks = append(report.Checks, gm)
	if !gm.OK {
		report.OK = false
	}

	_, tmuxErr := tmuxRealFindFn(os.Getenv("PATH"), "")
	tmuxPresent := tmuxErr == nil
	if !tmuxPresent {
		report.Checks = append(report.Checks, doctorCheck{
			Name: "tmux",
			OK:   true,
			Note: "not installed (optional — internal sibling services & tmux import)",
		})
	} else {
		c := tmuxVersionCheck()
		if c.Note != "" {
			c.Note += " (optional — internal sibling services & tmux import)"
		} else {
			c.Note = "optional — internal sibling services & tmux import"
		}
		report.Checks = append(report.Checks, c)
	}

	if home, err := os.UserHomeDir(); err == nil {
		c := browserShimCheck(home, os.Getenv("PATH"), exec.LookPath, os.Getenv)
		report.Checks = append(report.Checks, c)
		report.OK = report.OK && c.OK
	}

	// code-server (260811-a2bo) — the daemon-managed editor behind /code/.
	// Always WARN-shaped (OK with a note), never a FAIL: an absent or
	// not-yet-started editor must not fail doctor — daemon start itself only
	// warns and continues (internal/daemon ensureCodeServer). home may be ""
	// when unresolvable — the managed-install rung is then skipped.
	home, _ := os.UserHomeDir()
	report.Checks = append(report.Checks, codeServerCheck(home, exec.LookPath, dialTCP))

	// code bridge — the rk-code-bridge extension behind `rk code exec`,
	// installed by `rk code-server install`/`update`. Always OK-shaped (the
	// code-server posture): absence is a note, never a verdict flipper.
	report.Checks = append(report.Checks, codeBridgeCheck(codeserver.ExtensionsDir(home), codeBridgeEmbeddedVersion(), codeBridgeLiveHostCount))

	// gui — the host desktop surface (the rk-gui session + RFB relay).
	// Always OK-shaped: off is the default and not-running is a state, never
	// a dependency failure. See guiDoctorCheck.
	report.Checks = append(report.Checks, guiDoctorCheck())

	// openai-mcp: the ChatGPT connector's tunnel-client. Always OK-shaped
	// (the gui posture). See openAIMCPDoctorCheck.
	report.Checks = append(report.Checks, openAIMCPDoctorCheck())

	// gig context hook: the hook that makes gig lookups inside a hexokit pane
	// follow the pane's tab/group/workspace preset. A missing hook flips the
	// verdict; no gig at all does not.
	gigHook := gigContextHookCheck()
	report.Checks = append(report.Checks, gigHook)
	if !gigHook.OK {
		report.OK = false
	}

	gigVersion, gigVersionValue, gigVersionErr := gigVersionCheck()
	report.Checks = append(report.Checks, gigVersion)
	if !gigVersion.OK {
		report.OK = false
	}

	// pr hooks: one row per repo in operator.pr_hooks (or a single off row).
	// Always OK-shaped — see prHooksDoctorChecks.
	report.Checks = append(report.Checks, prHooksDoctorChecks()...)

	// mcp — the policy-table drift guard. Unlike the state rows above, a table
	// that cannot resolve is a real defect, so this row is a verdict flipper.
	c, mcpTools := mcpDoctorCheck()
	report.Checks = append(report.Checks, c)
	if !c.OK {
		report.OK = false
	}

	// mcp route — the daemon's /mcp streamable-HTTP transport, probed over the
	// resolved origin. Always OK-shaped (the code-server state posture): a
	// stopped or pre-route daemon is a state, not a dependency failure — the
	// mcp row above remains the verdict flipper. The tool count rides the
	// drift guard's resolution (0 when it failed, dropping the tools suffix).
	report.Checks = append(report.Checks, mcpRouteDoctorCheck(context.Background(), mcpTools))

	// tailscale — embedded tsnet state, probed over local daemon HTTP.
	// the resolved origin. Always OK-shaped (verdict-neutral): off is the
	// default and transient/login states are never dependency failures.
	report.Checks = append(report.Checks, tailscaleDoctorCheck())

	// Agent hooks — the grid-owned hook integration state via gig's relay.
	if home != "" {
		c := agentHooksCheck(home, gigVersionValue, gigVersionErr, eventsStatusFn)
		report.Checks = append(report.Checks, c)
		if !c.OK {
			report.OK = false
		}
	}

	// Cron ticker — configuration + disk facts only (the setting state and
	// the cron state dir's resolvability), always OK-shaped: doctor runs in a
	// separate process from the daemon, so live goroutine state is not
	// reportable and nothing here may fail the report.
	report.Checks = append(report.Checks, cronTickerCheck())

	// Supervised gridd — standard server supervision row (OK: true when
	// unregistered; warns on stale registration, lingering off, crash restarts,
	// or server down with live gmuxd engines).
	report.Checks = append(report.Checks, superviseCheck(superviseStatusFn, gmuxdMuxDirFn))

	// Locale — whether this process and the grid-daemon server's global env pass
	// tmux's client UTF-8 rule, always OK-shaped: the process side is already
	// repaired at startup (only the forced record can say the host lacked a
	// locale) and a locale-less server is a state its panes inherit, never a
	// dependency failure.
	if !tmuxPresent {
		report.Checks = append(report.Checks, localeCheck(localeForced, os.LookupEnv, func(context.Context) (map[string]string, error) {
			return nil, nil
		}))
	} else {
		report.Checks = append(report.Checks, localeCheck(localeForced, os.LookupEnv, daemonGlobalEnv))
	}

	// Set-but-ignored env vars: GRID_SSH_HOST no longer has any reader (the
	// ssh_host setting is the only source), so a row appears ONLY when it is
	// set — steady-state output stays noise-free.
	if c, ok := removedEnvCheck(); ok {
		report.Checks = append(report.Checks, c)
		if !c.OK {
			report.OK = false
		}
	}

	// Stale project riff: block — the riff preset layer moved to run-kit's own
	// riff_presets setting, so a leftover top-level riff: key in the cwd repo's
	// fab/project/config.yaml is silently ignored at spawn. Advisory only,
	// WARN-shaped (the removedEnvCheck "second return false → no row" pattern,
	// but never flipping the verdict — a third-party repo's stale config must
	// not fail rk doctor).
	if cwd, err := os.Getwd(); err == nil {
		if repoRoot := config.FindGitRoot(cwd); repoRoot != "" && fabconfig.IsFabProject(repoRoot) {
			if c, ok := riffPresetsBlockCheck(repoRoot, fabconfig.HasTopLevelKey); ok {
				report.Checks = append(report.Checks, c)
			}
		}
	}

	// Ports — the effective daemon port against the reserved blocks
	// (portpolicy). Always OK-shaped (the code-server/ephemeral posture): a
	// collision is advisory only — warn, never refuse, never a verdict flipper.
	report.Checks = append(report.Checks, portsDoctorCheck(config.Load()))

	// hop — optional personal repo registry powering ⌘N and NewSheet.
	// Always OK-shaped (the code-server/gui posture): missing or unconfigured
	// hop never fails doctor.
	report.Checks = append(report.Checks, hopDoctorCheck())

	// linear — optional Plan Machine backend (OAuth or state-home API key).
	// Always OK-shaped: absence never fails doctor.
	report.Checks = append(report.Checks, linearDoctorCheck())

	// sole-writer preflight — explicit obsolete-writer and schema readiness check.
	preflight := soleWriterPreflightCheck()
	report.Checks = append(report.Checks, preflight)
	if !preflight.OK {
		report.OK = false
	}

	return report
}

var soleWriterPreflightFn = defaultSoleWriterPreflight

func defaultSoleWriterPreflight(ctx context.Context) gridpages.WriterPreflightReport {
	gridDir, _ := gridStoreDirFn()
	healthURL := strings.TrimRight(resolveOrigin(ctx), "/") + "/api/health"
	return gridpages.EvaluateWriterPreflight(ctx, gridpages.WriterPreflightOptions{
		GridDir:   gridDir,
		HealthURL: healthURL,
	})
}

func soleWriterPreflightCheck() doctorCheck {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rep := soleWriterPreflightFn(ctx)
	return soleWriterPreflightCheckFrom(rep)
}

func soleWriterPreflightCheckFrom(rep gridpages.WriterPreflightReport) doctorCheck {
	check := doctorCheck{
		Name:      "sole-writer preflight",
		Preflight: &rep,
	}
	//exhaustive:enforce
	switch rep.Status {
	case gridpages.WriterPreflightClean:
		check.OK = true
		check.Note = fmt.Sprintf("clean (schema v%d, sole_writer=server)", rep.SchemaVersion)
	case gridpages.WriterPreflightUpgradeReady:
		check.OK = true
		check.Warn = true
		if rep.SchemaVersion == 0 {
			check.Note = "upgrade_ready (state.db not initialized yet; start gridd or grid serve to initialize Schema v3)"
		} else {
			check.Note = fmt.Sprintf("upgrade_ready (state.db schema v%d; start gridd or grid serve)", rep.SchemaVersion)
		}
	case gridpages.WriterPreflightObsoleteWriters:
		check.OK = false
		check.failLabel = "sole-writer preflight (obsolete_writers_detected)"
		parts := make([]string, 0, len(rep.Findings))
		for _, f := range rep.Findings {
			msg := fmt.Sprintf("[%s] %s", f.Kind, f.Detail)
			if f.Remedy != "" {
				msg += " (" + f.Remedy + ")"
			}
			parts = append(parts, msg)
		}
		if len(parts) == 0 {
			check.Hint = "obsolete writers detected — stop legacy server/CLI writers and restart gridd"
		} else {
			check.Hint = strings.Join(parts, "; ")
		}
	case gridpages.WriterPreflightIncompatibleSchema:
		check.OK = false
		check.failLabel = "sole-writer preflight (incompatible_schema)"
		check.Hint = "state.db cannot be used — run 'grid daemon supervise diagnose' for recovery steps"
		for _, f := range rep.Findings {
			if f.Kind == gridpages.ObsoleteWriterIncompatibleSchema {
				check.Hint = f.Detail + " — " + f.Remedy
				break
			}
		}
	}
	if !check.OK && check.failLabel == "" {
		check.failLabel = "sole-writer preflight"
		check.Hint = fmt.Sprintf("unexpected preflight status %q", rep.Status)
	}
	return check
}

func linearDoctorCheck() doctorCheck {
	check := doctorCheck{Name: "linear", OK: true}
	keyPath, oauthPath, err := planAuthPaths()
	if err != nil {
		check.Note = fmt.Sprintf("credential path unavailable (%v)", err)
		return check
	}
	store, err := planAccountStore()
	if err == nil {
		accounts, lerr := store.ListAccounts()
		if lerr == nil && len(accounts) > 0 {
			var orgAccounts []linear.AccountMetadata
			for _, a := range accounts {
				if a.Source == linear.AccountSourceAccounts {
					orgAccounts = append(orgAccounts, a)
				}
			}
			if len(orgAccounts) > 0 {
				parts := make([]string, 0, len(orgAccounts))
				for _, a := range orgAccounts {
					parts = append(parts, fmt.Sprintf("%s (%s)", a.OrgSlug, a.AuthKind))
				}
				check.Note = fmt.Sprintf("configured (%d account(s): %s)", len(orgAccounts), strings.Join(parts, ", "))
				return check
			}
		}
	}
	st := linear.CheckAuthAll(keyPath, oauthPath)
	if !st.Configured {
		check.Note = "not configured (optional — run `grid plan auth login` or `grid plan auth set -`)"
		return check
	}
	//exhaustive:enforce
	switch st.Source {
	case linear.AuthSourceOAuth:
		if st.ExpiresAt != nil {
			check.Note = fmt.Sprintf("configured via oauth (%s, expires %s)", st.OAuthPath, st.ExpiresAt.Format(time.RFC3339))
		} else {
			check.Note = fmt.Sprintf("configured via oauth (%s)", st.OAuthPath)
		}
	case linear.AuthSourceFile:
		check.Note = fmt.Sprintf("configured via file (%s)", st.KeyPath)
	case linear.AuthSourceNone:
		// Already handled by !st.Configured above.
	}
	return check
}

var hopListFn = func(ctx context.Context) (hop.ListResult, error) {
	return hop.NewClient().List(ctx)
}

func hopDoctorCheckFrom(res hop.ListResult, err error) doctorCheck {
	check := doctorCheck{Name: "hop", OK: true}
	if err != nil {
		check.Note = fmt.Sprintf("probe failed (%v)", err)
		return check
	}
	//exhaustive:enforce
	switch res.Status {
	case hop.StatusMissing:
		check.Note = "not installed (optional — repo launcher)"
	case hop.StatusUnconfigured:
		check.Note = "not configured — run 'hop add -r ~/code' to register repos"
	case hop.StatusReady:
		if res.ConfigPath != "" {
			check.Note = fmt.Sprintf("ready (%d repos in %s)", len(res.Repos), res.ConfigPath)
		} else {
			check.Note = fmt.Sprintf("ready (%d repos)", len(res.Repos))
		}
	}
	return check
}

func hopDoctorCheck() doctorCheck {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return hopDoctorCheckFrom(hopListFn(ctx))
}

// portsDoctorCheck reports the effective daemon port and the reserved port
// blocks (portpolicy). Always OK-shaped, never a verdict flipper: a collision
// leads the note with a warning naming the block(s), the actual colliding
// footprint port(s), and the remedy env var(s), followed by the full resolved
// footprint — a code-server-only collision is never attributed to the daemon
// port. A working daemon may already sit inside a block, so the row stays
// advisory. Collisions come from reservedCollisions, the same read serve and
// `rk ports` use (dev builds exempt the rig block). Pure over the resolved
// config for table testing.
func portsDoctorCheck(cfg config.Config) doctorCheck {
	check := doctorCheck{Name: "ports", OK: true}
	daemonFrag := fmt.Sprintf("daemon :%d", cfg.Port)
	if cfg.Port == portpolicy.DaemonDefault {
		daemonFrag += " (default)"
	}
	reserved := "reserved: " + portpolicy.Summary()
	if blocks := reservedCollisions(cfg); len(blocks) > 0 {
		details := make([]string, len(blocks))
		seen := map[string]bool{}
		var envVars []string
		for i, b := range blocks {
			ports, envs := footprintSummary(blockFootprintHits(cfg, b))
			details[i] = b.String() + ": " + ports
			for _, e := range envs {
				if !seen[e] {
					seen[e] = true
					envVars = append(envVars, e)
				}
			}
		}
		footprint := daemonFrag
		if cs := cfg.ResolvedCodeServerPort(); cs != 0 {
			footprint += fmt.Sprintf("; code-server :%d", cs)
		}
		check.Note = fmt.Sprintf("WARNING: port inside reserved block(s) %s — set %s outside; %s; %s",
			strings.Join(details, "; "), strings.Join(envVars, " / "), footprint, reserved)
		return check
	}
	check.Note = fmt.Sprintf("%s; %s", daemonFrag, reserved)
	return check
}

// localeForced / daemonGlobalEnv are the seams for the locale row — tests
// substitute them to drive every note shape without touching the real
// environment or a live tmux server.
var (
	localeForced    = tmux.ForcedLocale
	daemonGlobalEnv = func(ctx context.Context) (map[string]string, error) {
		return tmux.ServerGlobalEnv(ctx, daemon.ActiveServerSocket())
	}
)

// localeCheck reports whether the rk process and the rk-daemon tmux server's
// global environment satisfy tmux's client UTF-8 rule (tmux.LocaleStatus).
// Always OK-shaped. The process fragment reads the forced-locale record
// because EnsureUTF8Locale has already repaired the environment by the time
// any check runs. The server fragment matters because panes born in that
// server inherit its global env, not rk's: an Electron- or launchd-born
// server stays locale-less until `rk daemon restart --full`. Remediation
// rides the note — the human renderer prints Hint only on FAIL rows. A gone
// server (nil env) omits the fragment; any other probe error degrades to a
// skip note.
func localeCheck(forced func() (string, string, bool), lookup func(string) (string, bool), probe func(context.Context) (map[string]string, error)) doctorCheck {
	check := doctorCheck{Name: "locale", OK: true}
	var frags []string
	if name, value, ok := forced(); ok {
		frags = append(frags, fmt.Sprintf("process: no UTF-8 locale in environment; forced %s=%s", name, value))
	} else if name, value, utf8 := tmux.LocaleStatus(lookup); utf8 {
		frags = append(frags, fmt.Sprintf("process: %s=%s", name, value))
	} else {
		frags = append(frags, "process: no UTF-8 locale in environment")
	}

	ctx, cancel := context.WithTimeout(context.Background(), tmux.TmuxTimeout)
	defer cancel()
	sock := daemon.ActiveServerSocket()
	env, err := probe(ctx)
	switch {
	case err != nil:
		frags = append(frags, fmt.Sprintf("%s server env: probe skipped — %v", sock, err))
	case env == nil:
		// Server not running: nothing to report.
	default:
		name, value, utf8 := tmux.LocaleStatus(func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok
		})
		if utf8 {
			frags = append(frags, fmt.Sprintf("%s server: %s=%s", sock, name, value))
		} else {
			frags = append(frags, fmt.Sprintf("%s server env: no UTF-8 locale — panes born there run without one; run 'grid daemon restart --full' from a terminal with LANG set", sock))
		}
	}
	check.Note = strings.Join(frags, "; ")
	return check
}

// cronTickerCheck reports the cron ticker's configuration facts: the
// cron_ticker setting state and the cron state dir's resolvability/path.
// Always OK-shaped (the ephemeral/tmux-config posture) — informational only,
// never a verdict flipper.
func cronTickerCheck() doctorCheck {
	check := doctorCheck{Name: "cron ticker", OK: true}
	state := "on"
	if !settings.Load().CronTicker {
		state = "off"
	}
	dir, err := cron.DefaultDir()
	if err != nil {
		check.Note = fmt.Sprintf("cron_ticker %s; state dir unresolvable: %v", state, err)
		return check
	}
	check.Note = fmt.Sprintf("cron_ticker %s; state dir %s", state, dir)
	return check
}

var superviseStatusFn = defaultSuperviseStatus

func defaultSuperviseStatus(ctx context.Context) (autostart.SuperviseStatus, error) {
	b, err := superviseBackendFn()
	if err != nil {
		return autostart.SuperviseStatus{}, err
	}
	st, err := b.Status(ctx)
	if err != nil {
		return st, err
	}
	if gridDir, dirErr := gridStoreDirFn(); dirErr == nil {
		autostart.CorrectStoppedStatus(ctx, gridDir, &st)
	}
	return st, nil
}

func superviseCheck(status func(context.Context) (autostart.SuperviseStatus, error), muxDirFn func() (string, error)) doctorCheck {
	check := doctorCheck{Name: "gridd supervision", OK: true}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := status(ctx)
	if err != nil {
		check.Note = fmt.Sprintf("unavailable — %v", err)
		return check
	}
	if !s.Registered {
		check.Note = "not registered — enable and start with 'grid daemon supervise on --now' (or 'grid daemon start')"
		return check
	}
	frags := []string{s.Summary()}
	if s.Stale {
		check.Warn = true
		frags = append(frags, "registration stale — re-run 'grid daemon supervise on'")
	}
	if s.Platform == "linux" && (s.Linger == nil || !*s.Linger) {
		check.Warn = true
		frags = append(frags, "lingering off — re-run 'grid daemon supervise on'")
	}
	if s.RestartCount > 0 {
		check.Warn = true
		frags = append(frags, fmt.Sprintf("%d restart(s) recorded", s.RestartCount))
	}
	if s.Active == autostart.SuperviseActiveFailed || (s.LastExitCode != nil && *s.LastExitCode != 0) {
		check.Warn = true
		if s.LastExitCode != nil && *s.LastExitCode != 0 {
			frag := fmt.Sprintf("last exit %d", *s.LastExitCode)
			if s.LastResult != "" {
				frag += " (" + s.LastResult + ")"
			}
			frags = append(frags, frag)
		}
	}
	if s.Enabled && s.Active != autostart.SuperviseActiveRunning && muxDirFn != nil {
		if muxDir, derr := muxDirFn(); derr == nil {
			if active := gmux.CountActiveSockets(muxDir); active > 0 {
				check.Warn = true
				next := "start"
				if s.Active == autostart.SuperviseActiveFailed {
					next = "diagnose"
				}
				frags = append(frags, fmt.Sprintf("server down while %d gmuxd engine(s) live — run 'grid daemon supervise %s'", active, next))
			}
		}
	}
	check.Note = strings.Join(frags, "; ")
	return check
}

// removedEnvCheck flags a set-but-ignored GRID_SSH_HOST: the env read was
// removed (the ssh_host key in ~/.config/hexokit/config.yaml is the only
// ssh-host source), so a still-exported value silently does nothing. The
// second return value is false when the var is unset — no row, no noise.
func removedEnvCheck() (doctorCheck, bool) {
	if os.Getenv("GRID_SSH_HOST") == "" {
		return doctorCheck{}, false
	}
	return doctorCheck{
		Name:      "GRID_SSH_HOST",
		OK:        false,
		Hint:      "GRID_SSH_HOST is no longer read — set the ssh_host key in ~/.config/hexokit/config.yaml",
		failLabel: "GRID_SSH_HOST set but ignored",
	}, true
}

// riffPresetsBlockCheck advises when the repo's fab/project/config.yaml still
// carries a top-level riff: key — rk no longer reads it (riff presets live under
// riff_presets in ~/.config/hexokit/config.yaml). WARN-shaped: OK with a Note,
// never a verdict flipper. The second return value is false when the key is
// absent — no row, no noise (the removedEnvCheck pattern).
func riffPresetsBlockCheck(repoRoot string, hasKey func(string, string) bool) (doctorCheck, bool) {
	if !hasKey(repoRoot, "riff") {
		return doctorCheck{}, false
	}
	return doctorCheck{
		Name: "riff presets",
		OK:   true,
		Note: "fab/project/config.yaml has a riff: block that HexoKit no longer reads — define riff presets under riff_presets in ~/.config/hexokit/config.yaml",
	}, true
}

// tmuxVersionCheck is the passing tmux row, enriched with the probed version.
func tmuxVersionCheck() doctorCheck {
	check := doctorCheck{Name: "tmux", OK: true}
	ctx, cancel := context.WithTimeout(context.Background(), tmux.TmuxTimeout)
	defer cancel()
	v, ok := tmuxVersionProbe(ctx)
	if !ok {
		return check
	}
	if v.BelowFloor() {
		check.Note = tmux.UpgradeHint(runtime.GOOS, exec.LookPath, v.Raw)
	} else {
		check.Note = v.Raw
	}
	return check
}

// guiCheck reports the GUI surface's state: off (the default), on+reachable
// with the resolved backend/display/geometry/viewer count/window manager and
// the resolution pin — the geometry segment carries the gui.geometry setting's
// fixed/auto marker next to the probe's live WxH (a bare display appends the
// install hint — doctor is the diagnostic surface; 'rk gui status' keeps the
// bare 'no window manager') — or on+not-running with the fixed reason set
// (gui.NotRunningReason owns the strings). Always OK-shaped — the code-server
// posture: a missing or down desktop is a note, never a verdict flipper. Pure
// over the injected inputs so tests never touch tmux, the probe, or PATH.
func guiCheck(enabled, session bool, display, backend, wm, geometry string, probe gui.Info, viewers int, locked bool, lookPath func(string) (string, error)) doctorCheck {
	check := doctorCheck{Name: "gui", OK: true}
	if !enabled {
		check.Note = "off"
		return check
	}
	if probe.Reachable {
		bin := backend
		if bin == "" {
			bin, _ = gui.ResolveBackend(lookPath)
		}
		if wm == "" {
			wm = "no window manager"
			// Empty off Linux — the darwin mirror runs no WM, so no hint.
			if hint := gui.WMInstallHint(lookPath); hint != "" {
				wm += " — " + hint
			}
		}
		check.Note = guiOnSummary(bin, display, probe.Width, probe.Height, geometry, viewers, wm, locked)
		return check
	}
	check.Note = "on — not running (" + gui.NotRunningReason(session, backend, lookPath) + ")"
	return check
}

// guiDoctorCheck gathers the live facts for the gui row. Every tmux read is
// gated on the daemon running — a has-session probe on a dead rk-daemon
// socket would birth a tmux server; with the daemon down the row reads as
// session-absent.
func guiDoctorCheck() doctorCheck {
	st := settings.Load()
	if !st.GUIEnabled {
		return guiCheck(false, false, "", "", "", "", gui.Info{}, 0, false, guiLookPathFn)
	}
	if !guiDaemonRunningFn() {
		return guiCheck(true, false, "", "", "", "", gui.Info{}, 0, false, guiLookPathFn)
	}
	ctx, cancel := context.WithTimeout(context.Background(), tmux.TmuxTimeout)
	defer cancel()
	session := guiSessionExistsFn(ctx)
	display, backend, wm := "", "", ""
	locked := false
	if session {
		display, backend, wm, _ = guiSessionOptionsFn(ctx)
		locked = guiLockedFn(ctx)
	}
	var info gui.Info
	if session {
		if network, addr, err := gui.BackendAddr(daemon.GUIWindowName); err == nil {
			info, _ = guiProbeFn(ctx, network, addr)
		}
	}
	return guiCheck(true, session, display, backend, wm, st.GUIGeometry, info, guiViewersFn(), locked, guiLookPathFn)
}

// dialTCP is the production reachability probe for the code-server doctor row:
// a bare TCP dial of 127.0.0.1:{port}, mirroring the SSE hub's probe shape.
func dialTCP(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 400*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// codeServerCheck reports the daemon-managed code-server's state: install
// source (rk-managed under <state>/code-server/bin — display:
// ~/.local/state/hexokit/code-server/bin — else a user-managed PATH install),
// the resolved port (preset GRID_CODE_SERVER_PORT, else GRID_PORT+2), and
// reachability. Pure over an injected (home, lookPath, dial) triple so tests
// never depend on the host. Never OK=false — absence is the WARN case (the
// daemon warns and continues without it, spawning the install job), so the row
// carries a remediation Note.
func codeServerCheck(home string, lookPath func(string) (string, error), dial func(string) bool) doctorCheck {
	port := config.Load().ResolvedCodeServerPort()
	check := doctorCheck{Name: "code-server", OK: true}
	// A degenerate config (GRID_PORT whose +2 leaves 1-65535, no valid override)
	// resolves to 0 — the feature is off, so report that rather than probing
	// the meaningless 127.0.0.1:0. Mirrors the /code route's 503 branch.
	if port == 0 {
		check.Note = "port not resolvable — GRID_PORT+2 falls outside 1-65535 and no valid GRID_CODE_SERVER_PORT is set, so /code/ is off (lower GRID_PORT or set GRID_CODE_SERVER_PORT)"
		return check
	}
	reachability := func() string {
		if dial(fmt.Sprintf("127.0.0.1:%d", port)) {
			return fmt.Sprintf("reachable on 127.0.0.1:%d", port)
		}
		return fmt.Sprintf("not currently reachable on 127.0.0.1:%d (the daemon starts it on `grid daemon start`)", port)
	}
	// The managed rung mirrors the daemon's resolution ladder: the rk-owned
	// install wins over a PATH install when both exist.
	if home != "" {
		if managed := codeserver.ManagedBinary(home); managed != "" {
			version, err := codeserver.InstalledVersion(home)
			if err != nil || version == "" {
				version = "unknown"
			}
			check.Note = fmt.Sprintf("managed v%s at %s; %s", version, codeserver.BinDir(home), reachability())
			return check
		}
	}
	if _, err := lookPath("code-server"); err != nil {
		check.Note = fmt.Sprintf("not installed — the daemon-managed editor behind /code/ is unavailable (resolved port :%d; the daemon installs it automatically on start, or run `grid code-server install`)", port)
		return check
	}
	check.Note = "installed (PATH); " + reachability()
	return check
}

// codeBridgeEmbeddedVersion / codeBridgeLiveHostCount are the seams for the
// code bridge row's production inputs — tests substitute them so
// runDoctorChecks never touches the real embed dir or state dir. The version
// is "" when the build carries no VSIX (a dev build — the row then omits the
// bundled-is-newer clause); the editor count is the same liveness-pruning
// enumeration `rk code editors` performs.
var codeBridgeEmbeddedVersion = func() string {
	_, version, ok := codebridge.Embedded()
	if !ok {
		return ""
	}
	return version
}
var codeBridgeLiveHostCount = func() (int, error) {
	// Bounded: each ping is capped inside LiveHosts and the sweep as a
	// whole gets a ceiling so doctor never hangs on a dead socket.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir, err := codebridge.HostsDir()
	if err != nil {
		return 0, err
	}
	live, _, err := codebridge.LiveHosts(ctx, dir)
	if err != nil {
		return 0, err
	}
	return len(live), nil
}

// codeBridgeCheck reports the rk-code-bridge extension's state: not installed
// (a remediation note), else the installed version and live editor count, plus
// a bundled-is-newer clause when the embedded VSIX is ahead. Always OK-shaped
// — the bridge is optional tooling, never a dependency failure. Pure over the
// injected (extensionsDir, embeddedVersion, listHosts) triple so tests never
// touch the real state dir.
func codeBridgeCheck(extensionsDir string, embeddedVersion string, listHosts func() (int, error)) doctorCheck {
	check := doctorCheck{Name: "code bridge", OK: true}
	installed, err := codeserver.InstalledBridgeVersion(extensionsDir)
	if err != nil {
		check.Note = fmt.Sprintf("state unreadable: %v", err)
		return check
	}
	if installed == "" {
		check.Note = "not installed — run grid code-server install"
		return check
	}
	n, err := listHosts()
	if err != nil {
		check.Note = fmt.Sprintf("installed v%s; live editor count unavailable — enumeration failed: %v", installed, err)
	} else {
		check.Note = fmt.Sprintf("installed v%s; %d live editor(s)", installed, n)
	}
	if embeddedVersion != "" && codebridge.OlderThan(installed, embeddedVersion) {
		check.Note += fmt.Sprintf("; bundled v%s is newer — run grid code-server update", embeddedVersion)
	}
	return check
}

func browserShimCheck(home, pathEnv string, lookPath func(string) (string, error), getenv func(string) string) doctorCheck {
	check := doctorCheck{Name: "browser opener shims", failLabel: "browser opener shims", OK: true}
	shims := []struct{ name, marker string }{{browserShimName, browserMarker}}
	if runtime.GOOS == "linux" {
		shims = append(shims, struct{ name, marker string }{xdgOpenName, xdgOpenMarker})
	}
	var notes, hints []string
	for _, shim := range shims {
		note, hint := browserShimStatus(rkShimsDir(home), shim.name, shim.marker, lookPath, getenv)
		if note != "" {
			notes = append(notes, note)
		}
		if hint != "" {
			hints = append(hints, hint)
		}
	}
	if len(hints) > 0 {
		check.OK = false
		check.Hint = strings.Join(hints, ". ")
		return check
	}
	if runtime.GOOS == "linux" && len(notes) > 0 && strings.Contains(strings.Join(notes, " "), "resolves to its shim") {
		if _, err := findRealXdgOpen(pathEnv, rkShimsDir(home)); err != nil {
			notes = append(notes, "no real xdg-open on PATH (routing works in covered panes)")
		}
	}
	check.Note = strings.Join(notes, ". ")
	return check
}

func browserShimStatus(dir, name, marker string, lookPath func(string) (string, error), getenv func(string) string) (note, hint string) {
	path := filepath.Join(dir, name)
	content, shimInfo, err := readShimEntry(path)
	if err != nil {
		return "", fmt.Sprintf("unreadable shim at %s (%v), fix its permissions (chmod 0755) or repair the path", path, err)
	}
	if shimInfo == nil {
		return name + " not installed (optional, install with `grid agent setup`)", ""
	}
	if !hasShimOwnership(content, marker) {
		return fmt.Sprintf("%s not installed (a non-Grid file occupies %s)", name, path), ""
	}
	if shimInfo.Mode().Perm()&0o111 == 0 {
		return "", fmt.Sprintf("shim at %s is not executable, restore permissions with chmod 0755 or rerun `grid agent setup`", path)
	}
	target := tmuxShimExecTarget(content)
	info, err := os.Stat(target)
	if !filepath.IsAbs(target) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Sprintf("shim at %s has an unusable Grid executable %q, reinstall with `grid agent setup`", path, target)
	}
	if strings.Contains(content, `" browse "$@"`) {
		return "", fmt.Sprintf("shim at %s invokes retired `browse` command, migrate with `grid agent setup`", path)
	}
	if name == browserShimName && getenv("BROWSER") != browserShimName {
		return "", fmt.Sprintf("BROWSER is not set to %s, open a new shell to load the managed startup block", browserShimName)
	}
	resolved, err := lookPath(name)
	if err != nil || !doctorSamePath(resolved, path) {
		return "", fmt.Sprintf("PATH does not resolve %s to %s, put the shims directory first and open a new shell", name, path)
	}
	return name + " resolves to its shim", ""
}

// mcpCheck builds the mcp doctor row from the policy-table resolution result.
// A table that cannot resolve against the live Cobra tree is a defect (a
// renamed or re-flagged verb), so this row is a verdict flipper — unlike the
// always-OK state rows (gui, code-server). Pure over its inputs for tests.
func mcpCheck(n int, err error) doctorCheck {
	if err != nil {
		return doctorCheck{Name: "mcp", OK: false, failLabel: "mcp", Hint: err.Error()}
	}
	return doctorCheck{Name: "mcp", OK: true, Note: fmt.Sprintf("%d tools; all policy rows resolve", n)}
}

// mcpDoctorCheck resolves the shipped policy table in-process (introspection
// only — no exec, no tmux), reports the tool count, and returns the resolved
// count alongside so the mcp route row can quote it without re-resolving (0
// on failure).
func mcpDoctorCheck() (doctorCheck, int) {
	resolved, err := mcp.Resolve(newRootCmd(), mcp.Table)
	if err != nil {
		return mcpCheck(0, err), 0
	}
	return mcpCheck(len(resolved), nil), len(resolved)
}

// doctorMCPClientTimeout bounds the /mcp route probe's HTTP client;
// doctorMCPBodyCap caps the response body read — the probe keys on the
// status, the body is diagnostic only.
const (
	doctorMCPClientTimeout = 2 * time.Second
	doctorMCPBodyCap       = 1 << 10
)

// doctorHTTPGet is the seam for the mcp route row's live probe (the dialTCP
// idiom): a session-less GET with the SSE accept header, which the SDK
// handler rejects without opening an MCP session; that rejection is the
// "route is mounted" signature. Tests substitute it so runDoctorChecks never
// dials.
var doctorHTTPGet = func(url string) (int, string, error) {
	client := &http.Client{Timeout: doctorMCPClientTimeout}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, doctorMCPBodyCap))
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(body), nil
}

// mcpRouteCheck classifies a bounded GET <origin>/mcp. A stateless SDK
// handler answers it 405 and a stateful one 400 ("GET requires an
// Mcp-Session-Id header"); either is the positive signature, and no MCP
// session is opened by the probe. Pure over the injected probe so tests
// never dial.
func mcpRouteCheck(origin string, tools int, get func(url string) (int, string, error)) doctorCheck {
	check := doctorCheck{Name: "mcp route", OK: true}
	status, _, err := get(origin + mcp.HTTPRoutePath)
	switch {
	case err != nil:
		check.Note = fmt.Sprintf("not reachable at %s/mcp — is the daemon running? (grid daemon start)", origin)
	case status == http.StatusNotFound:
		check.Note = fmt.Sprintf("daemon at %s answers 404 for /mcp — it predates the route; restart it (grid daemon restart)", origin)
	case status == http.StatusServiceUnavailable:
		check.Note = "route present but the transport is not configured — the daemon logged why at start (see the mcp row above)"
	case status == http.StatusBadRequest || status == http.StatusMethodNotAllowed || (status >= 200 && status < 300):
		check.Note = fmt.Sprintf("mounted at %s/mcp", origin)
		if tools > 0 {
			check.Note += fmt.Sprintf(" (%d tools)", tools)
		}
	default:
		check.Note = fmt.Sprintf("unexpected %d from %s/mcp", status, origin)
	}
	return check
}

// mcpRouteDoctorCheck is the live wrapper: the caller's resolved origin plus
// the production probe.
func mcpRouteDoctorCheck(ctx context.Context, tools int) doctorCheck {
	return mcpRouteCheck(resolveOrigin(ctx), tools, doctorHTTPGet)
}

const tailscaleDoctorTimeout = 2 * time.Second

// tailscaleDoctorStatusFn and tailscaleDoctorSettingsFn are the seams for the
// tailscale doctor row so tests drive every state without dialing a live
// daemon or touching real config files.
var (
	tailscaleDoctorStatusFn   = fetchTailscaleDoctorStatus
	tailscaleDoctorSettingsFn = settings.Load
)

func fetchTailscaleDoctorStatus(ctx context.Context) (*tailnet.Status, error) {
	reqCtx, cancel := context.WithTimeout(ctx, tailscaleDoctorTimeout)
	defer cancel()
	st, err := tailscaleFetchStatus(reqCtx, resolveOrigin(reqCtx))
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// tailscaleDoctorCheckFrom formats the verdict-neutral tailscale doctor row
// purely over its inputs. Always OK: true — Tailscale is opt-in and every
// runtime state is informational, never a dependency failure.
func tailscaleDoctorCheckFrom(enabled bool, st *tailnet.Status, fetchErr error) doctorCheck {
	check := doctorCheck{Name: "tailscale", OK: true}
	if fetchErr != nil || st == nil {
		if !enabled {
			check.Note = "off"
		} else {
			check.Note = "enabled — daemon not running (grid daemon start)"
		}
		return check
	}

	//exhaustive:enforce
	switch st.State {
	case tailnet.StateOff:
		check.Note = "off"
	case tailnet.StateStarting:
		check.Note = "starting"
	case tailnet.StateNeedsLogin:
		check.Note = "needs login (run 'grid tailscale on' to sign in)"
	case tailnet.StateNeedsApproval:
		if st.DocsURL != "" {
			check.Note = "needs admin approval (" + st.DocsURL + ")"
		} else {
			check.Note = "needs admin approval"
		}
	case tailnet.StateTailnetLock:
		if st.LockCommand != "" {
			check.Note = "tailnet lock — sign node with: " + st.LockCommand
		} else {
			check.Note = "tailnet lock"
		}
	case tailnet.StateWaitingCert:
		check.Note = "waiting for HTTPS certificate (can reach other hosts)"
	case tailnet.StateReady:
		check.Note = "ready (" + st.URL + ")"
	case tailnet.StateError:
		note := "error"
		if st.Error != "" {
			note += ": " + st.Error
		}
		if st.Hint != "" {
			note += "; " + st.Hint
		}
		check.Note = note
	}
	return check
}

func tailscaleDoctorCheck() doctorCheck {
	st, err := tailscaleDoctorStatusFn(context.Background())
	return tailscaleDoctorCheckFrom(tailscaleDoctorSettingsFn().TailscaleEnabled, st, err)
}

// doctorFailLabel returns the human [FAIL] row's lead-in. Pre-existing checks
// fail on absence, so the default stays the historical "<name> not found"; a
// check whose failures are not absences (the shim check fails on mis-wiring)
// supplies its own failLabel instead. The row shape "  [FAIL] <label> —
// <hint>" is shared by every check.
func doctorFailLabel(c doctorCheck) string {
	if c.failLabel != "" {
		return c.failLabel
	}
	return c.Name + " not found"
}

// doctorSamePath reports whether two paths name the same file after symlink
// evaluation (falling back to lexical cleaning when resolution fails).
func doctorSamePath(a, b string) bool {
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	return resolve(a) == resolve(b)
}

func newDoctorCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check runtime dependencies",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDoctor(cmd, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit the dependency report as JSON to stdout, wrapped in the {\"ok\",\"result\"} envelope")
	return cmd
}

// doctorWarnColorFn decides whether [WARN] uses amber ANSI coloring on stderr.
// Disabled automatically on pipes/non-TTY writers and whenever NO_COLOR is set;
// tests substitute it to exercise both plain and TTY rendering deterministically.
var doctorWarnColorFn = func(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

func runDoctor(cmd *cobra.Command, asJSON bool) error {
	report := runDoctorChecks()
	return renderDoctorReport(cmd, report, asJSON)
}

func renderDoctorReport(cmd *cobra.Command, report doctorReport, asJSON bool) error {
	sink := newSink(cmd)

	if asJSON {
		var reportErr error
		if !report.OK {
			reportErr = fmt.Errorf("one or more dependency checks failed")
		}
		return sink.Envelope(report, reportErr)
	}

	// Human diagnostic output goes to stderr (Principle 2: this is status,
	// not the data a machine consumer parses — that is the --json path).
	// Under --quiet (Principle 9) the banner, [ OK ]/[WARN] rows, and success
	// tail are chatter and drop; [FAIL] rows carry the remediation hint
	// (actionable error detail) and MUST survive, so they write to ungated stderr.
	stderr := cmd.ErrOrStderr()
	warnTag := "[WARN]"
	if doctorWarnColorFn(stderr) {
		warnTag = "\x1b[33m[WARN]\x1b[0m"
	}
	warnings := 0
	sink.Notef("Checking runtime dependencies...\n")
	for _, c := range report.Checks {
		switch {
		case c.OK && c.Warn && c.Note != "":
			warnings++
			sink.Notef("  %s %s — %s\n", warnTag, c.Name, c.Note)
		case c.OK && c.Warn:
			warnings++
			sink.Notef("  %s %s\n", warnTag, c.Name)
		case c.OK && c.Note != "":
			sink.Notef("  [ OK ] %s — %s\n", c.Name, c.Note)
		case c.OK:
			sink.Notef("  [ OK ] %s\n", c.Name)
		default:
			fmt.Fprintf(stderr, "  [FAIL] %s — %s\n", doctorFailLabel(c), c.Hint)
		}
	}
	if !report.OK {
		return fmt.Errorf("one or more dependency checks failed")
	}
	if warnings > 0 {
		sink.Notef("\nAll checks passed (%d warning(s)).\n", warnings)
	} else {
		sink.Notef("\nAll checks passed.\n")
	}
	return nil
}

// --- agent hooks check -----------------------------------------------------

// eventsStatusFn reads `gig hooks status --json`; a seam so the check's tests
// never depend on the host's gig.
var eventsStatusFn = gigfacts.HooksStatus

// installedEventCLIsFn returns sorted names of installed events-capable CLIs
// reported by `gig clis --json --full`; a seam so tests never depend on the
// host's gig.
var installedEventCLIsFn = func(ctx context.Context) ([]string, error) {
	facts, err := gigfacts.Read(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, cli := range facts.CLIs {
		if cli.Installed && (len(cli.Events.Moments) > 0 || cli.Events.Path != "") {
			out = append(out, cli.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// agentHooksCheck reports whether gig's lifecycle relay hooks and hexokit's
// event subscription are installed, current, and runnable. It is pure over an
// injected status reader in the tmuxGuardShimCheck style; the legacy scan reads
// files under home only.
func agentHooksCheck(home string, version string, versionErr error, status func(context.Context) (gigfacts.HooksStatusResult, error)) doctorCheck {
	const name = "agent hooks"
	check := doctorCheck{Name: name, failLabel: name, OK: true}

	// One cause, one failure: a missing or too-old gig is the gig version
	// row's failure; this row only names it. The probe's result is passed in —
	// doctor runs `gig --version` once.
	if problem := gigVersionProblem(version, versionErr); problem != nil {
		check.Note = "skipped — " + problem.Error()
		return check
	}

	ctx, cancel := context.WithTimeout(context.Background(), gigHookDoctorTimeout)
	defer cancel()
	st, err := status(ctx)
	if err != nil {
		check.OK = false
		check.Hint = "gig hooks status failed: " + err.Error() + " — fix gig, then re-run `grid doctor`"
		return check
	}

	fileAdvice := func(_ string, detail string) string {
		if strings.Contains(detail, "distinct events.path") {
			return "give the user definition a distinct `events.path`, then re-run `grid agent setup`"
		}
		if strings.Contains(detail, "marker") {
			return "fix or remove the malformed gig events block by hand, then re-run `grid agent setup`"
		}
		return "fix the config file the error names by hand, then re-run `grid agent setup`"
	}

	var installed []string
	var warnings []string
	var legacyDirect []string
	installedSet := make(map[string]bool)
	warnedMissing := make(map[string]bool)

	for _, row := range st.CLIs {
		// An empty or "*" tool is a file-level problem: ownership is unknowable,
		// so no healthy sibling may be blamed. The path names the file.
		if row.Tool == "" || row.Tool == "*" {
			check.OK = false
			check.Hint = fmt.Sprintf("%s: %s: %s — %s", row.CLI, row.Path, orDetail(row.Detail), fileAdvice(row.Path, row.Detail))
			return check
		}
		switch row.Tool {
		case gigfacts.RelayToolName:
			if !row.Present {
				warnedMissing[row.CLI] = true
				warnings = append(warnings, fmt.Sprintf("WARNING: %s installed without hooks — run `grid agent setup`", row.CLI))
				continue
			}
			if row.Runnable != nil && !*row.Runnable {
				check.OK = false
				check.Hint = fmt.Sprintf("%s: gig relay hook at %s no longer resolves — re-run `grid agent setup`", row.CLI, row.Path)
				return check
			}
			if !row.Current {
				check.OK = false
				check.Hint = fmt.Sprintf("%s: gig relay hooks at %s are stale (%s) — re-run `grid agent setup`", row.CLI, row.Path, orDetail(row.Detail))
				return check
			}
			installed = append(installed, row.CLI)
			installedSet[row.CLI] = true
		case gigfacts.ToolName:
			if !row.Present {
				warnedMissing[row.CLI] = true
				warnings = append(warnings, fmt.Sprintf("WARNING: %s installed without hooks — run `grid agent setup`", row.CLI))
				continue
			}
			legacyDirect = append(legacyDirect, fmt.Sprintf("%s (%s)", row.CLI, row.Path))
		default:
			// Ignore foreign tools' direct entries.
		}
	}

	if len(legacyDirect) > 0 {
		check.OK = false
		check.Hint = fmt.Sprintf("legacy direct grid hooks remain in %s — run `grid agent setup` to adopt them into gig's relay", strings.Join(legacyDirect, ", "))
		return check
	}

	sub, subFound := findSubscriber(st.Subscribers, gigfacts.ToolName)
	if subFound && !sub.Runnable {
		check.OK = false
		check.Hint = fmt.Sprintf("grid subscriber is not runnable (%s) — re-run `grid agent setup`", orDetail(sub.Detail))
		return check
	}
	if !subFound && len(installed) > 0 {
		check.OK = false
		check.Hint = "grid is not subscribed to gig's hooks relay — run `grid agent setup`"
		return check
	}

	var uncovered []string
	{
		cliCtx, cliCancel := context.WithTimeout(context.Background(), gigHookDoctorTimeout)
		eventCLIs, cliErr := installedEventCLIsFn(cliCtx)
		cliCancel()
		if cliErr == nil {
			seen := make(map[string]bool)
			for _, cli := range eventCLIs {
				if cli == "" || seen[cli] || installedSet[cli] || warnedMissing[cli] {
					continue
				}
				seen[cli] = true
				uncovered = append(uncovered, cli)
			}
			sort.Strings(uncovered)
		}
	}

	if subFound && sub.Runnable && len(installed) == 0 && len(uncovered) > 0 {
		check.OK = false
		check.Hint = fmt.Sprintf("grid is subscribed but gig relay hooks are not installed (%s) — run `grid agent setup`", strings.Join(uncovered, ", "))
		return check
	}

	var note string
	switch {
	case len(uncovered) > 0 && len(installed) == 0:
		check.Warn = true
		note = fmt.Sprintf("not installed; %d installed CLI(s) without hooks (%s) — run `grid agent setup`",
			len(uncovered), strings.Join(uncovered, ", "))
	case len(uncovered) > 0 && len(installed) > 0:
		check.Warn = true
		note = fmt.Sprintf("installed via gig relay: %s; %d installed CLI(s) without hooks (%s) — run `grid agent setup`",
			strings.Join(installed, ", "), len(uncovered), strings.Join(uncovered, ", "))
	case len(installed) > 0:
		note = fmt.Sprintf("installed via gig relay: %s", strings.Join(installed, ", "))
	default:
		note = "not installed (optional — install with `grid agent setup`)"
	}
	if len(warnings) > 0 {
		note = strings.Join(warnings, "; ") + "; " + note
	}
	check.Note = note
	return check
}

// orDetail falls back to a generic phrase when gig's row carries no detail.
func orDetail(detail string) string {
	if detail == "" {
		return "gig could not validate the entries"
	}
	return detail
}

