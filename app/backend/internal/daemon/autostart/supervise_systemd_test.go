package autostart

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newSuperviseSystemdFakeRun() *systemdFakeRun {
	f := newSystemdFakeRun()
	f.out["systemctl --user is-enabled "+superviseSystemdService] = "not-found\n"
	f.fail["systemctl --user is-enabled "+superviseSystemdService] = true
	return f
}

func newSuperviseSystemdTestBackend(t *testing.T, f *systemdFakeRun) (*superviseSystemd, string, string) {
	t.Helper()
	cfgDir := t.TempDir()
	logsDir := filepath.Join(t.TempDir(), "logs")
	s := &superviseSystemd{
		run:                 f.run,
		runEnv:              f.runEnv,
		runTTY:              f.run,
		managedGmuxd:        func() string { return "" },
		legacyDaemonRunning: func(context.Context) bool { return false },
		configDir:           func() (string, error) { return cfgDir, nil },
		logsDir:             func() (string, error) { return logsDir, nil },
		username:            func() (string, error) { return systemdTestUser, nil },
		lookPath:            func(string) (string, error) { return "/usr/bin/systemctl", nil },
		booted:              func() bool { return true },
		griddPath:           func() (string, error) { return "/opt/bin/gridd", nil },
		getenv: func(key string) string {
			if key == "HOME" {
				return "/home/sahil"
			}
			return ""
		},
		executable: func(string) bool { return true },
		hasTTY:     func() bool { return false },
	}
	return s, filepath.Join(cfgDir, "systemd", "user", superviseSystemdService), filepath.Join(logsDir, superviseSystemdLogName)
}

func TestSuperviseSystemd_Registered(t *testing.T) {
	b, err := SupervisorFor("linux")
	if err != nil {
		t.Fatalf("SupervisorFor(linux): %v", err)
	}
	if _, ok := b.(*superviseSystemd); !ok {
		t.Fatalf("SupervisorFor(linux) = %T, want *superviseSystemd", b)
	}
}

func TestSuperviseSystemd_RenderUnitGolden(t *testing.T) {
	got, err := superviseSystemdRenderUnit("/usr/bin/zsh", "/opt/bin/gridd", "/tmp/logs/gridd.log")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		SuperviseManagedMarker,
		"Type=simple",
		"KillMode=process",
		"Restart=on-failure",
		"RestartSec=2s",
		"RestartPreventExitStatus=78",
		"TimeoutStopSec=15s",
		"StartLimitIntervalSec=60s",
		"StartLimitBurst=5",
		`Environment="GRID_DAEMON_LOG=/tmp/logs/gridd.log"`,
		`ExecStart=/usr/bin/zsh -lc "exec env -u 'INVOCATION_ID' -u 'JOURNAL_STREAM' -u 'MANAGERPID' -u 'SYSTEMD_EXEC_PID' -u 'MEMORY_PRESSURE_WATCH' -u 'MEMORY_PRESSURE_WRITE' '/opt/bin/gridd'"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit missing %q:\n%s", want, got)
		}
	}
}

func TestSuperviseSystemd_InstallIdempotentAndNow(t *testing.T) {
	f := newSuperviseSystemdFakeRun()
	s, unitPath, _ := newSuperviseSystemdTestBackend(t, f)

	res, err := s.Install(context.Background(), SuperviseInstallOptions{Now: false})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !res.Changed || res.Started || res.Name != superviseSystemdService || res.Path != unitPath {
		t.Fatalf("Install result = %+v", res)
	}

	// Second call with enabled=true is idempotent.
	f.out["systemctl --user is-enabled "+superviseSystemdService] = "enabled\n"
	f.fail["systemctl --user is-enabled "+superviseSystemdService] = false
	f.calls = nil
	res2, err := s.Install(context.Background(), SuperviseInstallOptions{Now: false})
	if err != nil {
		t.Fatalf("Install(2): %v", err)
	}
	if res2.Changed || res2.Started {
		t.Fatalf("Install(2) should be unchanged, got %+v", res2)
	}

	// Install --now starts the unit.
	res3, err := s.Install(context.Background(), SuperviseInstallOptions{Now: true})
	if err != nil {
		t.Fatalf("Install(--now): %v", err)
	}
	if !res3.Started {
		t.Fatalf("Install(--now) Started = false")
	}
}

func TestSuperviseSystemd_PreflightGmuxdAndLingerRollback(t *testing.T) {
	t.Run("fails before writing if gmuxd missing on login shell PATH", func(t *testing.T) {
		f := newSuperviseSystemdFakeRun()
		f.fail["/usr/bin/zsh -lc command -v gmuxd"] = true
		s, unitPath, _ := newSuperviseSystemdTestBackend(t, f)

		_, err := s.Install(context.Background(), SuperviseInstallOptions{})
		if err == nil || !strings.Contains(err.Error(), "cannot find gmuxd") {
			t.Fatalf("expected gmuxd preflight error, got %v", err)
		}
		if _, serr := os.Stat(unitPath); !os.IsNotExist(serr) {
			t.Fatalf("unit file must not be written on preflight failure")
		}
	})

	t.Run("accepts managed shll gmuxd without shell probe", func(t *testing.T) {
		f := newSuperviseSystemdFakeRun()
		f.fail["/usr/bin/zsh -lc command -v gmuxd"] = true
		s, _, _ := newSuperviseSystemdTestBackend(t, f)
		s.managedGmuxd = func() string { return "/home/sahil/.local/share/shll/bin/gmuxd" }

		if _, err := s.Install(context.Background(), SuperviseInstallOptions{}); err != nil {
			t.Fatalf("Install with managed gmuxd failed: %v", err)
		}
	})

	t.Run("rolls back unit when lingering fails", func(t *testing.T) {
		f := newSuperviseSystemdFakeRun()
		f.out["loginctl show-user sahil -p Linger --value"] = "no\n"
		f.fail["loginctl enable-linger sahil"] = true
		f.fail["sudo -n loginctl enable-linger sahil"] = true
		s, unitPath, _ := newSuperviseSystemdTestBackend(t, f)

		_, err := s.Install(context.Background(), SuperviseInstallOptions{NonInteractive: true})
		if err == nil || !strings.Contains(err.Error(), "sudo loginctl enable-linger sahil") {
			t.Fatalf("expected linger error with sudo hint, got %v", err)
		}
		if _, serr := os.Stat(unitPath); !os.IsNotExist(serr) {
			t.Fatalf("unit file should have been rolled back")
		}
		if !strings.Contains(strings.Join(f.mutating(), "\n"), "disable "+superviseSystemdService) {
			t.Errorf("rollback did not disable unit: %v", f.mutating())
		}
	})
}

func TestSuperviseSystemd_ConflictGuardAndForeignProtection(t *testing.T) {
	f := newSuperviseSystemdFakeRun()
	s, unitPath, _ := newSuperviseSystemdTestBackend(t, f)
	s.legacyDaemonRunning = func(context.Context) bool { return true }

	if _, err := s.Install(context.Background(), SuperviseInstallOptions{Now: true}); err == nil || !strings.Contains(err.Error(), "grid daemon stop") {
		t.Fatalf("Install --now with legacy daemon running should fail naming grid daemon stop, got %v", err)
	}

	s.legacyDaemonRunning = func(context.Context) bool { return false }
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unitPath, []byte("[Unit]\nDescription=Foreign\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(context.Background(), SuperviseInstallOptions{}); err == nil || !strings.Contains(err.Error(), "not managed") {
		t.Fatalf("Install must refuse foreign unit, got %v", err)
	}
	if _, err := s.Uninstall(context.Background(), SuperviseUninstallOptions{}); err == nil || !strings.Contains(err.Error(), "not managed") {
		t.Fatalf("Uninstall must refuse foreign unit, got %v", err)
	}
}

func TestSuperviseSystemd_LifecycleStatusAndLogs(t *testing.T) {
	f := newSuperviseSystemdFakeRun()
	s, _, logPath := newSuperviseSystemdTestBackend(t, f)

	if _, err := s.Install(context.Background(), SuperviseInstallOptions{}); err != nil {
		t.Fatal(err)
	}
	f.out["systemctl --user is-enabled "+superviseSystemdService] = "enabled\n"
	f.fail["systemctl --user is-enabled "+superviseSystemdService] = false
	f.out["systemctl --user show "+superviseSystemdService+" -p ActiveState -p SubState -p MainPID -p NRestarts -p Result -p ExecMainStatus -p ExecMainStartTimestampMonotonic"] = strings.Join([]string{
		"ActiveState=active",
		"SubState=running",
		"MainPID=5150",
		"NRestarts=2",
		"Result=success",
		"ExecMainStatus=0",
		"ExecMainStartTimestampMonotonic=123456",
	}, "\n") + "\n"

	st, err := s.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Registered || !st.Enabled || st.Active != SuperviseActiveRunning || st.PID != 5150 || st.RestartCount != 2 || st.Summary() != "running (boot)" {
		t.Fatalf("Status = %+v (summary=%q)", st, st.Summary())
	}

	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := s.Restart(context.Background()); err != nil {
		t.Fatalf("Restart: %v", err)
	}

	// Journalctl returns logs when non-empty.
	f.out["journalctl --user -u gridd.service -n 20 --no-pager"] = "line1\nline2\n"
	logs, err := s.Logs(context.Background(), 20)
	if err != nil || logs != "line1\nline2\n" {
		t.Fatalf("Logs(journalctl) = (%q, %v)", logs, err)
	}

	// Falls back to gridd.log when journalctl fails or reports "-- No entries --".
	f.out["journalctl --user -u gridd.service -n 2 --no-pager"] = "-- No entries --\n"
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fallback, err := s.Logs(context.Background(), 2)
	if err != nil || fallback != "b\nc\n" {
		t.Fatalf("Logs(no-entries fallback) = (%q, %v)", fallback, err)
	}

	f.fail["journalctl --user -u gridd.service -n 2 --no-pager"] = true
	fallbackErr, err := s.Logs(context.Background(), 2)
	if err != nil || fallbackErr != "b\nc\n" {
		t.Fatalf("Logs(err fallback) = (%q, %v)", fallbackErr, err)
	}

	// Uninstall with Stop=true stops and removes without disabling linger.
	f.calls = nil
	ures, err := s.Uninstall(context.Background(), SuperviseUninstallOptions{Stop: true})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !ures.Changed || !ures.Stopped {
		t.Fatalf("Uninstall result = %+v", ures)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "disable-linger") {
			t.Errorf("Uninstall must never disable lingering: %s", c)
		}
	}
}
