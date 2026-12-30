package autostart

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"grid/internal/apphome"
	"grid/internal/buildid"
	"grid/internal/fsatomic"
	"grid/internal/loginshell"
)

const (
	superviseLaunchdLabel            = "ai.shll.grid.gridd"
	superviseLaunchdThrottleInterval = 5
	superviseLaunchdWriter           = "grid daemon supervise"
)

func activeLaunchdServerLabel() string {
	if lbl := buildid.Current().LaunchdServerLabel; lbl != "" {
		return lbl
	}
	return superviseLaunchdLabel
}

func init() {
	RegisterSupervisor("darwin", func() SupervisorBackend { return newSuperviseLaunchd() })
}

// superviseLaunchd implements SupervisorBackend for macOS launchd LaunchAgents.
type superviseLaunchd struct {
	run                 func(ctx context.Context, name string, args ...string) (out []byte, exitCode int, err error)
	homeDir             func() (string, error)
	uid                 func() int
	username            func() (string, error)
	griddPath           func() (string, error)
	logsDir             func() (string, error)
	legacyDaemonRunning func(context.Context) bool
}

func newSuperviseLaunchd() *superviseLaunchd {
	return &superviseLaunchd{
		run:                 launchdRun,
		homeDir:             os.UserHomeDir,
		uid:                 os.Getuid,
		username:            launchdUsername,
		griddPath:           GriddPath,
		logsDir:             apphome.LogsDir,
		legacyDaemonRunning: defaultLegacyTmuxDaemonRunning,
	}
}

type superviseLaunchdDesired struct {
	label string
	path  string
	plist []byte
	shell string
	gridd string
	log   string
}

func (l *superviseLaunchd) desired(ctx context.Context) (superviseLaunchdDesired, error) {
	home, err := l.homeDir()
	if err != nil {
		return superviseLaunchdDesired{}, fmt.Errorf("resolving home directory: %w", err)
	}
	gridd, err := l.griddPath()
	if err != nil {
		return superviseLaunchdDesired{}, fmt.Errorf("resolving gridd path: %w", err)
	}
	logs, err := l.logsDir()
	if err != nil {
		return superviseLaunchdDesired{}, fmt.Errorf("resolving logs directory: %w", err)
	}
	shell := l.loginShell(ctx)
	logPath := filepath.Join(logs, superviseSystemdLogName)
	label := activeLaunchdServerLabel()
	plist := superviseLaunchdRenderPlist(label, shell, StartServerScript(gridd, launchdInjectedEnv), logPath)
	return superviseLaunchdDesired{
		label: label,
		path:  filepath.Join(home, filepath.FromSlash(launchdAgentsRelDir), label+".plist"),
		plist: plist,
		shell: shell,
		gridd: gridd,
		log:   logPath,
	}, nil
}

func (l *superviseLaunchd) loginShell(ctx context.Context) string {
	name, err := l.username()
	if err != nil || name == "" {
		return launchdFallbackShell
	}
	out, code, err := l.run(ctx, "dscl", ".", "-read", "/Users/"+name, "UserShell")
	if err != nil || code != 0 {
		return launchdFallbackShell
	}
	if shell, ok := loginshell.ParseDscl(out); ok {
		return shell
	}
	return launchdFallbackShell
}

func superviseLaunchdRenderPlist(label, shell, script, logPath string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- ` + SuperviseManagedMarker + ` -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + launchdEscape(label) + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + launchdEscape(shell) + `</string>
    <string>-lc</string>
    <string>` + launchdEscape(script) + `</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>` + strconv.Itoa(superviseLaunchdThrottleInterval) + `</integer>
  <key>AbandonProcessGroup</key>
  <true/>
  <key>StandardOutPath</key>
  <string>` + launchdEscape(logPath) + `</string>
  <key>StandardErrorPath</key>
  <string>` + launchdEscape(logPath) + `</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>GRID_DAEMON_LOG</key>
    <string>` + launchdEscape(logPath) + `</string>
  </dict>
</dict>
</plist>
`)
	return b.Bytes()
}

func (l *superviseLaunchd) domain() string {
	return "gui/" + strconv.Itoa(l.uid())
}

func (l *superviseLaunchd) service() string {
	return l.domain() + "/" + activeLaunchdServerLabel()
}

func (l *superviseLaunchd) launchctl(ctx context.Context, args ...string) error {
	out, code, err := l.run(ctx, "launchctl", args...)
	if err != nil {
		return fmt.Errorf("launchctl %s: %w", strings.Join(args, " "), err)
	}
	if code != 0 {
		return fmt.Errorf("launchctl %s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(string(out)))
	}
	return nil
}

func (l *superviseLaunchd) printService(ctx context.Context) ([]byte, bool) {
	out, code, err := l.run(ctx, "launchctl", "print", l.service())
	return out, err == nil && code == 0
}

func superviseLaunchdReadOwned(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !bytes.Contains(data, []byte(SuperviseManagedMarker)) {
		return nil, true, fmt.Errorf("refusing to modify %s: it was not written by %s", path, superviseLaunchdWriter)
	}
	return data, true, nil
}

func (l *superviseLaunchd) Install(ctx context.Context, opts SuperviseInstallOptions) (SuperviseResult, error) {
	want, err := l.desired(ctx)
	if err != nil {
		return SuperviseResult{}, err
	}
	if opts.Now && l.legacyDaemonRunning(ctx) {
		return SuperviseResult{}, fmt.Errorf("cannot start supervised gridd: legacy tmux daemon session (%s) is running — run '%s daemon stop' first", buildid.Current().DaemonSession, buildid.Current().BinaryName)
	}
	have, exists, err := superviseLaunchdReadOwned(want.path)
	if err != nil {
		return SuperviseResult{}, err
	}
	for _, dir := range []string{filepath.Dir(want.path), filepath.Dir(want.log)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return SuperviseResult{}, err
		}
	}
	changed := !exists || !bytes.Equal(have, want.plist)
	if changed {
		if err := fsatomic.WriteFile(want.path, want.plist, 0o644); err != nil {
			return SuperviseResult{}, err
		}
	}
	if err := l.launchctl(ctx, "enable", l.service()); err != nil {
		return SuperviseResult{}, err
	}
	res := SuperviseResult{Name: want.label, Path: want.path, Changed: changed}
	if !opts.Now {
		res.Hints = []string{"gridd starts at login only (not boot) on macOS; add --now to start it now."}
		return res, nil
	}
	out, loaded := l.printService(ctx)
	switch {
	case loaded && changed:
		if err := l.launchctl(ctx, "bootout", l.service()); err != nil {
			return res, err
		}
		if err := l.launchctl(ctx, "bootstrap", l.domain(), want.path); err != nil {
			return res, err
		}
	case loaded:
		if launchdPrintValue(out, launchdPrintKeyState) != launchdStateRunning {
			if err := l.launchctl(ctx, "kickstart", l.service()); err != nil {
				return res, err
			}
		}
	default:
		if err := l.launchctl(ctx, "bootstrap", l.domain(), want.path); err != nil {
			return res, err
		}
	}
	res.Started = true
	return res, nil
}

func (l *superviseLaunchd) Uninstall(ctx context.Context, opts SuperviseUninstallOptions) (SuperviseResult, error) {
	home, err := l.homeDir()
	if err != nil {
		return SuperviseResult{}, fmt.Errorf("resolving home directory: %w", err)
	}
	label := activeLaunchdServerLabel()
	path := filepath.Join(home, filepath.FromSlash(launchdAgentsRelDir), label+".plist")
	_, exists, err := superviseLaunchdReadOwned(path)
	if err != nil {
		return SuperviseResult{}, err
	}
	_, loaded := l.printService(ctx)
	var stopped bool
	if opts.Stop && loaded {
		if err := l.launchctl(ctx, "bootout", l.service()); err != nil {
			return SuperviseResult{}, err
		}
		stopped = true
	} else if exists || loaded {
		_, _, _ = l.run(ctx, "launchctl", "disable", l.service())
	}
	if exists {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return SuperviseResult{}, err
		}
	}
	return SuperviseResult{Name: label, Path: path, Changed: exists || stopped, Stopped: stopped}, nil
}

func (l *superviseLaunchd) Start(ctx context.Context) error {
	want, err := l.desired(ctx)
	if err != nil {
		return err
	}
	if _, exists, err := superviseLaunchdReadOwned(want.path); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("%s is not installed — run '%s daemon supervise on' first", want.label, buildid.Current().BinaryName)
	}
	if l.legacyDaemonRunning(ctx) {
		return fmt.Errorf("cannot start supervised gridd: legacy tmux daemon session (%s) is running — run '%s daemon stop' first", buildid.Current().DaemonSession, buildid.Current().BinaryName)
	}
	_ = os.MkdirAll(filepath.Dir(want.log), 0o755)
	_ = l.launchctl(ctx, "enable", l.service())
	out, loaded := l.printService(ctx)
	if loaded {
		if launchdPrintValue(out, launchdPrintKeyState) == launchdStateRunning {
			return nil
		}
		return l.launchctl(ctx, "kickstart", l.service())
	}
	return l.launchctl(ctx, "bootstrap", l.domain(), want.path)
}

func (l *superviseLaunchd) Stop(ctx context.Context) error {
	if _, loaded := l.printService(ctx); !loaded {
		return nil
	}
	return l.launchctl(ctx, "bootout", l.service())
}

func (l *superviseLaunchd) Restart(ctx context.Context) error {
	want, err := l.desired(ctx)
	if err != nil {
		return err
	}
	have, exists, err := superviseLaunchdReadOwned(want.path)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%s is not installed — run '%s daemon supervise on' first", want.label, buildid.Current().BinaryName)
	}
	if l.legacyDaemonRunning(ctx) {
		return fmt.Errorf("cannot restart supervised gridd: legacy tmux daemon session (%s) is running — run '%s daemon stop' first", buildid.Current().DaemonSession, buildid.Current().BinaryName)
	}
	_ = os.MkdirAll(filepath.Dir(want.log), 0o755)
	_, loaded := l.printService(ctx)
	stale := !bytes.Equal(have, want.plist)
	switch {
	case loaded && stale:
		if err := l.launchctl(ctx, "bootout", l.service()); err != nil {
			return err
		}
		return l.launchctl(ctx, "bootstrap", l.domain(), want.path)
	case loaded:
		return l.launchctl(ctx, "kickstart", "-k", l.service())
	default:
		return l.launchctl(ctx, "bootstrap", l.domain(), want.path)
	}
}

func (l *superviseLaunchd) Status(ctx context.Context) (SuperviseStatus, error) {
	want, err := l.desired(ctx)
	if err != nil {
		return SuperviseStatus{}, err
	}
	st := SuperviseStatus{
		Platform:  "darwin",
		Manager:   "launchd",
		Name:      want.label,
		Path:      want.path,
		Active:    SuperviseActiveStopped,
		GriddPath: want.gridd,
		Shell:     want.shell,
		LogPath:   want.log,
	}
	have, err := os.ReadFile(want.path)
	if errors.Is(err, fs.ErrNotExist) {
		st.Hints = []string{fmt.Sprintf("Turn it on with: %s daemon supervise on", buildid.Current().BinaryName)}
		return st, nil
	}
	if err != nil {
		return SuperviseStatus{}, err
	}
	if !bytes.Contains(have, []byte(SuperviseManagedMarker)) {
		st.Hints = []string{fmt.Sprintf("A plist at %s was not written by %s; Grid will not modify it.", want.path, superviseLaunchdWriter)}
		return st, nil
	}
	st.Registered = true
	st.StartsAt = StartsAtLogin
	st.Enabled = !l.disabled(ctx, want.label)
	st.Stale = !bytes.Equal(have, want.plist)

	if out, loaded := l.printService(ctx); loaded {
		if launchdPrintValue(out, launchdPrintKeyState) == launchdStateRunning {
			st.Active = SuperviseActiveRunning
		}
		if pid := superviseLaunchdPrintPID(out); pid > 0 {
			st.PID = pid
		}
		if runs, ok := launchdPrintInt(out, launchdPrintKeyRuns); ok && runs > 1 {
			st.RestartCount = runs - 1
		}
		st.LastExitCode, st.LastResult = launchdLastExit(out)
	} else {
		st.LastResult = "not loaded"
	}

	if !st.Enabled {
		st.Hints = append(st.Hints, fmt.Sprintf("launchd has this job disabled; re-run: %s daemon supervise on", buildid.Current().BinaryName))
	}
	if st.Stale {
		st.Hints = append(st.Hints, fmt.Sprintf("The registration differs from what Grid would write now; refresh it with: %s daemon supervise on", buildid.Current().BinaryName))
	}
	if st.LastExitCode != nil && *st.LastExitCode != 0 {
		st.Hints = append(st.Hints, "The last exit failed; see "+want.log)
	}
	if h := launchdRCHint(want.shell); h != "" {
		st.Hints = append(st.Hints, h)
	}
	st.Hints = append(st.Hints, "login only (not boot) on macOS")
	return st, nil
}

func (l *superviseLaunchd) Logs(_ context.Context, lines int) (string, error) {
	logs, err := l.logsDir()
	if err != nil {
		return "", err
	}
	return tailLogFile(filepath.Join(logs, superviseSystemdLogName), lines)
}

func (l *superviseLaunchd) disabled(ctx context.Context, label string) bool {
	out, code, err := l.run(ctx, "launchctl", "print-disabled", l.domain())
	if err != nil || code != 0 {
		return false
	}
	key := `"` + label + `" =>`
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), key); ok {
			v = strings.TrimSpace(v)
			return v == "disabled" || v == "true"
		}
	}
	return false
}

func superviseLaunchdPrintPID(out []byte) int {
	v := launchdPrintValue(out, "pid =")
	pid, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}
