package autostart

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type superviseFakeLaunchd struct {
	calls        [][]string
	loaded       bool
	running      bool
	pid          int
	runs         int
	lastExit     string
	disabledJobs map[string]bool
}

func (f *superviseFakeLaunchd) run(_ context.Context, name string, args ...string) ([]byte, int, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if name == "dscl" {
		return []byte("UserShell: /bin/zsh\n"), 0, nil
	}
	if name != "launchctl" || len(args) == 0 {
		return nil, 1, nil
	}
	switch args[0] {
	case "enable":
		if f.disabledJobs != nil {
			delete(f.disabledJobs, superviseLaunchdLabel)
		}
		return nil, 0, nil
	case "disable":
		if f.disabledJobs == nil {
			f.disabledJobs = map[string]bool{}
		}
		f.disabledJobs[superviseLaunchdLabel] = true
		return nil, 0, nil
	case "bootstrap":
		f.loaded = true
		f.running = true
		f.runs++
		if f.pid == 0 {
			f.pid = 7777
		}
		return nil, 0, nil
	case "bootout":
		f.loaded = false
		f.running = false
		return nil, 0, nil
	case "kickstart":
		if !f.loaded {
			return []byte("not loaded"), 113, nil
		}
		f.running = true
		f.runs++
		if f.pid == 0 {
			f.pid = 7777
		}
		return nil, 0, nil
	case "print":
		if !f.loaded {
			return []byte("Could not find service"), 113, nil
		}
		state := "not running"
		if f.running {
			state = "running"
		}
		last := "(never exited)"
		if f.lastExit != "" {
			last = f.lastExit
		}
		return []byte(
			"gui/501/" + superviseLaunchdLabel + " = {\n" +
				"\tstate = " + state + "\n" +
				"\tpid = " + itoaOrZero(f.pid) + "\n" +
				"\truns = " + itoaOrZero(f.runs) + "\n" +
				"\tlast exit code = " + last + "\n" +
				"}\n",
		), 0, nil
	case "print-disabled":
		if f.disabledJobs[superviseLaunchdLabel] {
			return []byte("\t\"" + superviseLaunchdLabel + "\" => disabled\n"), 0, nil
		}
		return []byte(""), 0, nil
	}
	return nil, 0, nil
}

func itoaOrZero(n int) string {
	return strconv.Itoa(n)
}

func newSuperviseLaunchdTestBackend(t *testing.T, f *superviseFakeLaunchd) (*superviseLaunchd, string, string) {
	t.Helper()
	home := t.TempDir()
	logs := filepath.Join(t.TempDir(), "logs")
	l := &superviseLaunchd{
		run:                 f.run,
		homeDir:             func() (string, error) { return home, nil },
		uid:                 func() int { return 501 },
		username:            func() (string, error) { return "sahil", nil },
		griddPath:           func() (string, error) { return "/opt/homebrew/bin/gridd", nil },
		logsDir:             func() (string, error) { return logs, nil },
		legacyDaemonRunning: func(context.Context) bool { return false },
	}
	return l, filepath.Join(home, "Library", "LaunchAgents", superviseLaunchdLabel+".plist"), filepath.Join(logs, "gridd.log")
}

func TestSuperviseLaunchd_Registered(t *testing.T) {
	b, err := SupervisorFor("darwin")
	if err != nil {
		t.Fatalf("SupervisorFor(darwin): %v", err)
	}
	if _, ok := b.(*superviseLaunchd); !ok {
		t.Fatalf("SupervisorFor(darwin) = %T, want *superviseLaunchd", b)
	}
}

func TestSuperviseLaunchd_RenderPlistGolden(t *testing.T) {
	plist := string(superviseLaunchdRenderPlist(
		superviseLaunchdLabel,
		"/bin/zsh",
		StartServerScript("/opt/homebrew/bin/gridd", launchdInjectedEnv),
		"/Users/t/.local/state/grid/logs/gridd.log",
	))
	for _, want := range []string{
		SuperviseManagedMarker,
		"<string>" + superviseLaunchdLabel + "</string>",
		"<key>KeepAlive</key>\n  <dict>\n    <key>SuccessfulExit</key>\n    <false/>\n  </dict>",
		"<key>ThrottleInterval</key>\n  <integer>5</integer>",
		"<key>AbandonProcessGroup</key>\n  <true/>",
		"<key>GRID_DAEMON_LOG</key>\n    <string>/Users/t/.local/state/grid/logs/gridd.log</string>",
		launchdEscape(StartServerScript("/opt/homebrew/bin/gridd", launchdInjectedEnv)),
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q:\n%s", want, plist)
		}
	}
}

func TestSuperviseLaunchd_InstallLifecycleStatusLogsAndForeignGuard(t *testing.T) {
	f := &superviseFakeLaunchd{pid: 888, runs: 0}
	l, plistPath, logPath := newSuperviseLaunchdTestBackend(t, f)

	res, err := l.Install(context.Background(), SuperviseInstallOptions{Now: true})
	if err != nil {
		t.Fatalf("Install --now: %v", err)
	}
	if !res.Changed || !res.Started {
		t.Fatalf("Install result = %+v", res)
	}

	st, err := l.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Registered || !st.Enabled || st.Active != SuperviseActiveRunning || st.StartsAt != StartsAtLogin || st.Summary() != "running (login only)" {
		t.Fatalf("Status = %+v (summary=%q)", st, st.Summary())
	}

	// Intentional Stop runs bootout and leaves plist on disk.
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := os.Stat(plistPath); err != nil {
		t.Fatalf("Stop must preserve plist on disk: %v", err)
	}
	stStopped, err := l.Status(context.Background())
	if err != nil || stStopped.Active != SuperviseActiveStopped || stStopped.Summary() != "stopped (login only)" {
		t.Fatalf("stopped Status = (%+v, %v)", stStopped, err)
	}

	// Start & Restart work cleanly.
	if err := l.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := l.Restart(context.Background()); err != nil {
		t.Fatalf("Restart: %v", err)
	}

	// Logs tail gridd.log.
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("l1\nl2\nl3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logs, err := l.Logs(context.Background(), 2)
	if err != nil || logs != "l2\nl3\n" {
		t.Fatalf("Logs = (%q, %v)", logs, err)
	}

	// Uninstall without Stop leaves running job loaded (no bootout).
	f.calls = nil
	ures, err := l.Uninstall(context.Background(), SuperviseUninstallOptions{Stop: false})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !ures.Changed || ures.Stopped {
		t.Fatalf("Uninstall result = %+v", ures)
	}
	for _, c := range f.calls {
		if len(c) >= 2 && c[1] == "bootout" {
			t.Errorf("Uninstall without --stop must not bootout running job")
		}
	}

	// Foreign plist refused.
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Install(context.Background(), SuperviseInstallOptions{}); err == nil || !strings.Contains(err.Error(), "not written by") {
		t.Fatalf("Install must refuse foreign plist, got %v", err)
	}
}
