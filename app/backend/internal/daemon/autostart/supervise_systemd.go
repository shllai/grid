package autostart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"grid/internal/apphome"
	"grid/internal/buildid"
	"grid/internal/fsatomic"
	"grid/internal/loginshell"
	"grid/internal/selfpath"
	"grid/internal/tmux"
)

const (
	superviseSystemdLogName = "gridd.log"
	superviseSystemdService = "gridd.service"
)

func activeSystemdServerUnitName() string {
	if name := buildid.Current().SystemdServerUnitName; name != "" {
		return name
	}
	return superviseSystemdService
}

const superviseSystemdUnitTemplate = `# %s — rewritten by ` + "`%s daemon supervise on`" + `, removed by ` + "`off`" + `. Do not edit.
[Unit]
Description=%s headless server (gridd)
After=network-online.target

[Service]
Type=simple
KillMode=process
Restart=on-failure
RestartSec=2s
TimeoutStopSec=15s
StartLimitIntervalSec=60s
StartLimitBurst=5
Environment="GRID_DAEMON_LOG=%s"
ExecStart=%s -lc "%s"

[Install]
WantedBy=default.target
`

var superviseSystemdErrMissing = errors.New("gridd supervision: systemd not found — on Linux, supervision needs a systemd user manager (systemctl --user)")

// superviseSystemd implements SupervisorBackend for Linux systemd user units.
type superviseSystemd struct {
	run                 systemdRunFunc
	runEnv              systemdRunEnvFunc
	runTTY              systemdRunFunc
	managedGmuxd        func() string
	legacyDaemonRunning func(context.Context) bool
	configDir           func() (string, error)
	logsDir             func() (string, error)
	username            func() (string, error)
	lookPath            func(string) (string, error)
	booted              func() bool
	griddPath           func() (string, error)
	getenv              func(string) string
	executable          func(string) bool
	hasTTY              func() bool
}

func init() {
	RegisterSupervisor("linux", func() SupervisorBackend { return newSuperviseSystemd() })
}

func newSuperviseSystemd() *superviseSystemd {
	return &superviseSystemd{
		run:                 systemdExecRun,
		runEnv:              systemdExecRunEnv,
		runTTY:              systemdExecRunTTY,
		managedGmuxd:        defaultManagedGmuxd,
		legacyDaemonRunning: defaultLegacyTmuxDaemonRunning,
		configDir:           os.UserConfigDir,
		logsDir:             apphome.LogsDir,
		username:            systemdCurrentUsername,
		lookPath:            exec.LookPath,
		booted:              func() bool { return systemdIsDir(systemdBootedPath) },
		griddPath:           GriddPath,
		getenv:              os.Getenv,
		executable:          systemdIsExecutable,
		hasTTY:              systemdHasTTY,
	}
}

func defaultManagedGmuxd() string {
	binDir := selfpath.ShllBinDir()
	if binDir == "" {
		return ""
	}
	candidate := filepath.Join(binDir, "gmuxd")
	if systemdIsExecutable(candidate) {
		return candidate
	}
	return ""
}

func defaultLegacyTmuxDaemonRunning(ctx context.Context) bool {
	if _, err := exec.LookPath("tmux"); err != nil {
		return false
	}
	p := buildid.Current()
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := tmux.RunOutput(probeCtx, []string{"-N", "-L", p.DaemonSocket, "list-sessions", "-F", "#{session_name}"}, tmux.RunOpts{})
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == p.DaemonSession {
			return true
		}
	}
	return false
}

func (s *superviseSystemd) Install(ctx context.Context, opts SuperviseInstallOptions) (SuperviseResult, error) {
	if err := s.preflight(); err != nil {
		return SuperviseResult{}, err
	}
	path, err := s.unitPath()
	if err != nil {
		return SuperviseResult{}, err
	}
	unitName := activeSystemdServerUnitName()
	res := SuperviseResult{Name: unitName, Path: path}

	username, err := s.username()
	if err != nil {
		return res, err
	}
	shell, err := s.loginShell(ctx, username)
	if err != nil {
		return res, err
	}
	gridd, err := s.griddPath()
	if err != nil {
		return res, fmt.Errorf("resolving gridd path: %w", err)
	}
	logPath, err := s.logPath()
	if err != nil {
		return res, fmt.Errorf("resolving gridd log path: %w", err)
	}
	unit, err := superviseSystemdRenderUnit(shell, gridd, logPath)
	if err != nil {
		return res, err
	}

	if err := s.probeGmuxd(ctx, username, shell); err != nil {
		return res, err
	}
	if opts.Now && s.legacyDaemonRunning(ctx) {
		return res, fmt.Errorf("cannot start supervised gridd: legacy tmux daemon session (%s) is running — run '%s daemon stop' first", buildid.Current().DaemonSession, buildid.Current().BinaryName)
	}

	written, err := superviseSystemdWriteUnit(path, unit)
	if err != nil {
		return res, err
	}
	if written {
		if _, err := s.systemctl(ctx, systemdCtlTimeout, "daemon-reload"); err != nil {
			return res, err
		}
	}
	wasEnabled := s.isEnabled(ctx)
	if !wasEnabled {
		if _, err := s.systemctl(ctx, systemdCtlTimeout, "enable", unitName); err != nil {
			return res, err
		}
	}
	res.Changed = written || !wasEnabled

	linger, lingerChanged, err := s.ensureLingering(ctx, username, path, opts.NonInteractive)
	if err != nil {
		return res, err
	}
	res.Changed = res.Changed || lingerChanged

	if opts.Now {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			return res, fmt.Errorf("creating log dir %s: %w", filepath.Dir(logPath), err)
		}
		verb := "start"
		if written {
			verb = "restart"
		}
		if _, err := s.systemctl(ctx, systemdRestartTimeout, verb, unitName); err != nil {
			return res, err
		}
		res.Started = true
	}
	res.Hints = superviseSystemdHints(username, shell, linger)
	return res, nil
}

func (s *superviseSystemd) Uninstall(ctx context.Context, opts SuperviseUninstallOptions) (SuperviseResult, error) {
	if err := s.preflight(); err != nil {
		return SuperviseResult{}, err
	}
	path, err := s.unitPath()
	if err != nil {
		return SuperviseResult{}, err
	}
	unitName := activeSystemdServerUnitName()
	res := SuperviseResult{Name: unitName, Path: path}

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if !s.isEnabled(ctx) {
			if opts.Stop {
				if stopErr := s.Stop(ctx); stopErr == nil {
					res.Stopped = true
				}
			}
			return res, nil
		}
		if opts.Stop {
			if err := s.Stop(ctx); err != nil {
				return res, err
			}
			res.Stopped = true
		}
		if _, err := s.systemctl(ctx, systemdCtlTimeout, "disable", unitName); err != nil {
			return res, err
		}
		res.Changed = true
		res.Hints = []string{"the unit was enabled from a file outside " + path + "; it is disabled now but that file was left in place"}
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("reading %s: %w", path, err)
	}
	if !superviseSystemdIsManaged(data) {
		return res, superviseSystemdForeignError(path)
	}
	if opts.Stop {
		if err := s.Stop(ctx); err != nil {
			return res, err
		}
		res.Stopped = true
	}
	if _, err := s.systemctl(ctx, systemdCtlTimeout, "disable", unitName); err != nil {
		return res, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, fmt.Errorf("removing %s: %w", path, err)
	}
	if _, err := s.systemctl(ctx, systemdCtlTimeout, "daemon-reload"); err != nil {
		return res, err
	}
	res.Changed = true
	return res, nil
}

func (s *superviseSystemd) Start(ctx context.Context) error {
	if err := s.preflight(); err != nil {
		return err
	}
	if err := s.requireRegistered(); err != nil {
		return err
	}
	if s.legacyDaemonRunning(ctx) {
		return fmt.Errorf("cannot start supervised gridd: legacy tmux daemon session (%s) is running — run '%s daemon stop' first", buildid.Current().DaemonSession, buildid.Current().BinaryName)
	}
	if logPath, err := s.logPath(); err == nil {
		_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	}
	_, err := s.systemctl(ctx, systemdRestartTimeout, "start", activeSystemdServerUnitName())
	return err
}

func (s *superviseSystemd) Stop(ctx context.Context) error {
	if err := s.preflight(); err != nil {
		return err
	}
	_, err := s.systemctl(ctx, systemdCtlTimeout, "stop", activeSystemdServerUnitName())
	return err
}

func (s *superviseSystemd) Restart(ctx context.Context) error {
	if err := s.preflight(); err != nil {
		return err
	}
	if err := s.requireRegistered(); err != nil {
		return err
	}
	if s.legacyDaemonRunning(ctx) {
		return fmt.Errorf("cannot restart supervised gridd: legacy tmux daemon session (%s) is running — run '%s daemon stop' first", buildid.Current().DaemonSession, buildid.Current().BinaryName)
	}
	if logPath, err := s.logPath(); err == nil {
		_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	}
	_, err := s.systemctl(ctx, systemdRestartTimeout, "restart", activeSystemdServerUnitName())
	return err
}

func (s *superviseSystemd) requireRegistered() error {
	path, err := s.unitPath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not installed — run '%s daemon supervise on' first", activeSystemdServerUnitName(), buildid.Current().BinaryName)
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if !superviseSystemdIsManaged(data) {
		return superviseSystemdForeignError(path)
	}
	return nil
}

func (s *superviseSystemd) Status(ctx context.Context) (SuperviseStatus, error) {
	if err := s.preflight(); err != nil {
		return SuperviseStatus{}, err
	}
	path, err := s.unitPath()
	if err != nil {
		return SuperviseStatus{}, err
	}
	logPath, _ := s.logPath()
	st := SuperviseStatus{
		Platform: "linux",
		Manager:  "systemd",
		Name:     activeSystemdServerUnitName(),
		Path:     path,
		Active:   SuperviseActiveStopped,
		LogPath:  logPath,
	}
	username, err := s.username()
	if err != nil {
		return st, err
	}

	shell, shellErr := s.loginShell(ctx, username)
	if shellErr != nil {
		st.Hints = append(st.Hints, shellErr.Error())
	}
	st.Shell = shell

	gridd, griddErr := s.griddPath()
	if griddErr != nil {
		st.Hints = append(st.Hints, "cannot resolve gridd path: "+griddErr.Error())
	}
	st.GriddPath = gridd

	data, err := os.ReadFile(path)
	st.Registered = err == nil && superviseSystemdIsManaged(data)
	switch {
	case err == nil && !st.Registered:
		st.Hints = append(st.Hints, superviseSystemdForeignError(path).Error())
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		st.Hints = append(st.Hints, fmt.Sprintf("cannot read %s: %v", path, err))
	}
	if st.Registered && shellErr == nil && griddErr == nil && logPath != "" {
		if want, err := superviseSystemdRenderUnit(shell, gridd, logPath); err == nil && want != string(data) {
			st.Stale = true
			st.Hints = append(st.Hints, fmt.Sprintf("the unit differs from what `%s daemon supervise on` would write now: re-run it to refresh", buildid.Current().BinaryName))
		}
	}

	st.Enabled = s.isEnabled(ctx)
	s.populateShow(&st, ctx)
	st.Linger = s.linger(ctx, username)
	if st.Registered && st.Enabled {
		st.StartsAt = StartsAtLogin
		if st.Linger != nil && *st.Linger {
			st.StartsAt = StartsAtBoot
		}
	}
	if st.Registered {
		st.Hints = append(st.Hints, superviseSystemdHints(username, shell, st.Linger)...)
	}
	return st, nil
}

func (s *superviseSystemd) Logs(ctx context.Context, lines int) (string, error) {
	if err := s.preflight(); err != nil {
		return "", err
	}
	if lines <= 0 {
		lines = DefaultSuperviseLogLines
	}
	out, err := s.run(ctx, systemdCtlTimeout, "journalctl", "--user", "-u", activeSystemdServerUnitName(), "-n", strconv.Itoa(lines), "--no-pager")
	trimmed := strings.TrimSpace(string(out))
	if err == nil && len(trimmed) > 0 && !strings.HasPrefix(trimmed, "-- No entries --") {
		return string(out), nil
	}
	logPath, lerr := s.logPath()
	if lerr == nil {
		if tail, terr := tailLogFile(logPath, lines); terr == nil && tail != "" {
			return tail, nil
		}
	}
	if err != nil {
		return "", err
	}
	return "", nil
}

func (s *superviseSystemd) preflight() error {
	if _, err := s.lookPath("systemctl"); err != nil || !s.booted() {
		return superviseSystemdErrMissing
	}
	return nil
}

func (s *superviseSystemd) unitPath() (string, error) {
	dir, err := s.configDir()
	if err != nil {
		return "", fmt.Errorf("resolving the config dir: %w", err)
	}
	return filepath.Join(dir, "systemd", "user", activeSystemdServerUnitName()), nil
}

func (s *superviseSystemd) logPath() (string, error) {
	dir, err := s.logsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, superviseSystemdLogName), nil
}

func (s *superviseSystemd) systemctl(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	return s.run(ctx, timeout, "systemctl", append([]string{"--user"}, args...)...)
}

func (s *superviseSystemd) isEnabled(ctx context.Context) bool {
	out, _ := s.systemctl(ctx, systemdCtlTimeout, "is-enabled", activeSystemdServerUnitName())
	return strings.TrimSpace(string(out)) == "enabled"
}

func (s *superviseSystemd) populateShow(st *SuperviseStatus, ctx context.Context) {
	out, err := s.systemctl(ctx, systemdCtlTimeout, "show", activeSystemdServerUnitName(),
		"-p", "ActiveState",
		"-p", "SubState",
		"-p", "MainPID",
		"-p", "NRestarts",
		"-p", "Result",
		"-p", "ExecMainStatus",
		"-p", "ExecMainStartTimestampMonotonic",
	)
	if err != nil {
		return
	}
	props := systemdParseProperties(out)
	switch props["ActiveState"] {
	case "active":
		st.Active = SuperviseActiveRunning
	case "activating", "reloading", "deactivating":
		st.Active = SuperviseActiveActivating
	case "failed":
		st.Active = SuperviseActiveFailed
	default:
		st.Active = SuperviseActiveStopped
	}
	if pid, err := strconv.Atoi(props["MainPID"]); err == nil && pid > 0 {
		st.PID = pid
	}
	if nr, err := strconv.Atoi(props["NRestarts"]); err == nil && nr >= 0 {
		st.RestartCount = nr
	}
	if started := props["ExecMainStartTimestampMonotonic"]; started != "" && started != "0" {
		st.LastResult = props["Result"]
		if code, err := strconv.Atoi(props["ExecMainStatus"]); err == nil {
			st.LastExitCode = &code
		}
	}
}

func (s *superviseSystemd) linger(ctx context.Context, username string) *bool {
	out, err := s.run(ctx, systemdLookupTimeout, "loginctl", "show-user", username, "-p", "Linger", "--value")
	if err != nil {
		return nil
	}
	switch strings.TrimSpace(string(out)) {
	case "yes":
		on := true
		return &on
	case "no":
		off := false
		return &off
	}
	return nil
}

func (s *superviseSystemd) probeGmuxd(ctx context.Context, username, shell string) error {
	if s.managedGmuxd() != "" {
		return nil
	}
	env := []string{
		"HOME=" + s.getenv("HOME"),
		"USER=" + username,
		"LOGNAME=" + username,
		"SHELL=" + shell,
		"PATH=" + systemdServicePath,
	}
	if _, err := s.runEnv(ctx, systemdProbeTimeout, env, shell, "-lc", "command -v gmuxd"); err != nil {
		return fmt.Errorf("gridd supervision: login shell %s cannot find gmuxd on PATH, so gridd would fail to spawn terminals at boot; nothing was installed (%s). For shll/Homebrew on Linux, ensure your login profile exports PATH: %w", shell, systemdProfileHint(shell), err)
	}
	return nil
}

func (s *superviseSystemd) ensureLingering(ctx context.Context, username, unitPath string, nonInteractive bool) (*bool, bool, error) {
	linger := s.linger(ctx, username)
	if linger != nil && *linger {
		return linger, false, nil
	}

	type attempt struct {
		name    string
		args    []string
		timeout time.Duration
		tty     bool
	}
	attempts := []attempt{{name: "loginctl", args: []string{"enable-linger", username}, timeout: systemdLookupTimeout}}
	if !nonInteractive && s.hasTTY() {
		attempts = append(attempts, attempt{name: "sudo", args: []string{"loginctl", "enable-linger", username}, timeout: systemdSudoTimeout, tty: true})
	} else {
		attempts = append(attempts, attempt{name: "sudo", args: []string{"-n", "loginctl", "enable-linger", username}, timeout: systemdLookupTimeout})
	}

	var lastErr error
	for _, attempt := range attempts {
		var err error
		if attempt.tty {
			_, err = s.runTTY(ctx, attempt.timeout, attempt.name, attempt.args...)
		} else {
			_, err = s.run(ctx, attempt.timeout, attempt.name, attempt.args...)
		}
		linger = s.linger(ctx, username)
		if linger != nil && *linger {
			return linger, true, nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("%s %s exited successfully but Linger is not yes", attempt.name, strings.Join(attempt.args, " "))
		}
	}

	rollbackErr := s.rollbackUnit(ctx, unitPath)
	err := fmt.Errorf("gridd supervision: could not enable lingering for %s, so gridd would not survive logout/boot; nothing was installed.\nLast error: %v\nRun this, then re-run '%s daemon supervise on':\n  sudo loginctl enable-linger %s", username, lastErr, buildid.Current().BinaryName, username)
	if rollbackErr != nil {
		err = fmt.Errorf("%w\nRollback also failed: %v", err, rollbackErr)
	}
	return linger, false, err
}

func (s *superviseSystemd) rollbackUnit(ctx context.Context, path string) error {
	var errs []error
	if _, err := s.systemctl(ctx, systemdCtlTimeout, "disable", activeSystemdServerUnitName()); err != nil {
		errs = append(errs, err)
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil && superviseSystemdIsManaged(data):
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("removing %s: %w", path, err))
		}
	case err == nil:
		errs = append(errs, superviseSystemdForeignError(path))
	case !errors.Is(err, fs.ErrNotExist):
		errs = append(errs, fmt.Errorf("reading %s during rollback: %w", path, err))
	}
	if _, err := s.systemctl(ctx, systemdCtlTimeout, "daemon-reload"); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (s *superviseSystemd) loginShell(ctx context.Context, username string) (string, error) {
	shell, found := "", false
	if out, err := s.run(ctx, systemdLookupTimeout, "getent", "passwd", username); err == nil {
		shell, found = loginshell.ParsePasswd(out)
	}
	if !found {
		shell = s.getenv("SHELL")
	}
	if shell == "" {
		shell = systemdFallbackShell
	}
	if err := systemdCheckShell(shell); err != nil {
		return "", err
	}
	if !s.executable(shell) {
		return "", fmt.Errorf("login shell %s is not an executable file", shell)
	}
	return shell, nil
}

func superviseSystemdHints(username, shell string, linger *bool) []string {
	var hints []string
	bin := buildid.Current().BinaryName
	switch {
	case linger == nil:
		hints = append(hints, fmt.Sprintf("cannot read the lingering state (loginctl); re-run `%s daemon supervise on` or run: sudo loginctl enable-linger %s", bin, username))
	case !*linger:
		hints = append(hints, fmt.Sprintf("lingering is off, so gridd stops on logout and starts at login rather than boot; re-run `%s daemon supervise on` or run: sudo loginctl enable-linger %s", bin, username))
	}
	if shell != "" {
		hints = append(hints, systemdProfileHint(shell))
	}
	return hints
}

func superviseSystemdRenderUnit(shell, griddPath, logPath string) (string, error) {
	if err := systemdCheckShell(shell); err != nil {
		return "", err
	}
	if err := systemdCheckPath("gridd path", griddPath); err != nil {
		return "", err
	}
	if err := systemdCheckPath("gridd log path", logPath); err != nil {
		return "", err
	}
	script := StartServerScript(griddPath, systemdInjectedEnv)
	p := buildid.Current()
	return fmt.Sprintf(
		superviseSystemdUnitTemplate,
		SuperviseManagedMarker,
		p.BinaryName,
		p.DesktopProductName,
		systemdEscape(logPath),
		systemdEscape(shell),
		systemdEscape(script),
	), nil
}

func superviseSystemdIsManaged(data []byte) bool {
	return bytes.Contains(data, []byte(SuperviseManagedMarker))
}

func superviseSystemdForeignError(path string) error {
	return fmt.Errorf("%s exists and is not managed by %s daemon supervise; remove or rename it first", path, buildid.Current().BinaryName)
}

func superviseSystemdWriteUnit(path, unit string) (bool, error) {
	existing, err := os.ReadFile(path)
	switch {
	case err == nil && !superviseSystemdIsManaged(existing):
		return false, superviseSystemdForeignError(path)
	case err == nil && string(existing) == unit:
		return false, nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	if err := fsatomic.WriteFile(path, []byte(unit), 0o644); err != nil {
		return false, fmt.Errorf("writing %s: %w", path, err)
	}
	return true, nil
}
