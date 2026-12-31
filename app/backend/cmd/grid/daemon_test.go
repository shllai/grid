package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"grid/internal/daemon"
	"grid/internal/daemon/autostart"
	"grid/internal/ports"

	"github.com/spf13/cobra"
)

// withPortOwnerStub swaps findPortOwnerFn to the given stub for the test's
// duration. Tests use this to drive --force paths without spawning lsof/ss.
func withPortOwnerStub(t *testing.T, stub func(ctx context.Context, host string, port int) (*ports.PortOwner, error)) {
	t.Helper()
	orig := findPortOwnerFn
	findPortOwnerFn = stub
	t.Cleanup(func() { findPortOwnerFn = orig })
}

// withOwnerIsDaemon swaps ownerIsDaemonFn to a stub returning the given verdict.
func withOwnerIsDaemon(t *testing.T, isDaemon bool) {
	t.Helper()
	orig := ownerIsDaemonFn
	ownerIsDaemonFn = func(*ports.PortOwner) bool { return isDaemon }
	t.Cleanup(func() { ownerIsDaemonFn = orig })
}

// pinFreePort sets GRID_HOST/GRID_PORT to a known-free port for the duration of
// the test. Mirrors the pattern used in daemon_test.go.
func pinFreePort(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("listener Close: %v", err)
	}
	t.Setenv("GRID_HOST", "127.0.0.1")
	t.Setenv("GRID_PORT", fmt.Sprintf("%d", port))
	return "127.0.0.1", port
}

// findChildCmd returns the immediate child cobra command of parent with the
// given name, or nil when no match is found.
func findChildCmd(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

func TestDaemonCmdRegistered(t *testing.T) {
	dCmd := findChildCmd(newRootCmd(), "daemon")
	if dCmd == nil {
		t.Fatal("rootCmd has no 'daemon' subcommand")
	}
	for _, want := range []string{"start", "stop", "restart", "status"} {
		if findChildCmd(dCmd, want) == nil {
			t.Errorf("daemon subcommand %q not registered", want)
		}
	}
}

func TestDaemonStatus_RejectsForceFlag(t *testing.T) {
	buf := new(bytes.Buffer)
	root := newRootCmd()
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"daemon", "status", "--force"})

	err := root.Execute()
	if err == nil {
		t.Fatal("rk daemon status --force returned nil; expected unknown-flag error")
	}
	if !strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("error = %q, want it to contain 'unknown flag'", err)
	}
}

func TestDaemonStatusJSON_ShapeIsValid(t *testing.T) {
	if daemon.IsRunning() {
		t.Skip("skipping — production daemon is running")
	}
	pinFreePort(t)
	withPortOwnerStub(t, func(ctx context.Context, host string, port int) (*ports.PortOwner, error) {
		return nil, nil
	})

	buf := new(bytes.Buffer)
	root := newRootCmd()
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"daemon", "status", "--json"})

	if err := root.Execute(); err != nil {
		t.Fatalf("rk daemon status --json failed: %v, want exit 0", err)
	}

	var got statusReport
	unwrapEnvelopeResult(t, buf.String(), &got)
	if got.Daemon.Running {
		t.Errorf("expected daemon.running=false (no production daemon), got true")
	}
	if got.Port.State != portStateFree {
		t.Errorf("expected port.state=%q, got %q", portStateFree, got.Port.State)
	}
	if got.Port.Port == 0 {
		t.Error("expected port.port to be populated")
	}
}

func TestDaemonStart_ForceRefusesSelfKill(t *testing.T) {
	if daemon.IsRunning() {
		t.Skip("skipping — production daemon is running")
	}

	// Bind to a port we control so daemon.Start()'s port-probe refuses with
	// the substring isPortInUseErr looks for. Keep the listener open across
	// the test so the probe stays true.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	t.Setenv("GRID_HOST", "127.0.0.1")
	t.Setenv("GRID_PORT", fmt.Sprintf("%d", port))

	// Stub the owner lookup to report a holder and the self-recognition
	// predicate to identify it as the daemon itself.
	const fakePID = 42424
	withPortOwnerStub(t, func(ctx context.Context, host string, port int) (*ports.PortOwner, error) {
		return &ports.PortOwner{PID: fakePID, Command: "rk", Source: "test"}, nil
	})
	withOwnerIsDaemon(t, true)

	buf := new(bytes.Buffer)
	root := newRootCmd()
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"daemon", "start", "--force"})

	err = root.Execute()
	if err == nil {
		t.Fatal("expected --force-kill-self refusal, got nil")
	}
	if !strings.Contains(err.Error(), "refusing to --force-kill self") {
		t.Errorf("error = %q; want it to contain 'refusing to --force-kill self'", err)
	}
}

func TestDaemonDefaultSupervisedLifecycle(t *testing.T) {
	origLegacy := daemonIsRunningFn
	origStart := daemonStartFn
	t.Cleanup(func() {
		daemonIsRunningFn = origLegacy
		daemonStartFn = origStart
	})
	daemonIsRunningFn = func() bool { return false }
	daemonStartFn = func() error {
		t.Fatal("legacy daemonStartFn must not run when OS supervision is available and legacy is down")
		return nil
	}

	t.Run("start installs and starts when unregistered", func(t *testing.T) {
		f := &fakeSupervisor{
			status: autostart.SuperviseStatus{Platform: "linux", Manager: "systemd", Name: "gridd.service", Registered: false},
			result: autostart.SuperviseResult{Name: "gridd.service", Path: "/u/gridd.service", Changed: true, Started: true},
		}
		withFakeSupervisor(t, f)

		out, err := runSuperviseCLI(t, "daemon", "start")
		if err != nil {
			t.Fatalf("daemon start: %v", err)
		}
		if len(f.installOpts) != 1 || !f.installOpts[0].Now {
			t.Fatalf("installOpts = %+v, want Now=true", f.installOpts)
		}
		if !strings.Contains(out, "Grid daemon started (gridd.service)") {
			t.Errorf("output = %q", out)
		}
	})

	t.Run("start starts when registered and stopped", func(t *testing.T) {
		f := &fakeSupervisor{
			status: autostart.SuperviseStatus{
				Platform: "linux", Manager: "systemd", Name: "gridd.service",
				Registered: true, Enabled: true, Active: autostart.SuperviseActiveStopped,
			},
		}
		withFakeSupervisor(t, f)

		out, err := runSuperviseCLI(t, "daemon", "start")
		if err != nil {
			t.Fatalf("daemon start: %v", err)
		}
		if len(f.actions) != 1 || f.actions[0] != "start" {
			t.Fatalf("actions = %v, want [start]", f.actions)
		}
		if !strings.Contains(out, "Grid daemon started (gridd.service)") {
			t.Errorf("output = %q", out)
		}
	})

	t.Run("start honors --if-not-running when supervised gridd is already running", func(t *testing.T) {
		f := &fakeSupervisor{
			status: autostart.SuperviseStatus{
				Platform: "linux", Manager: "systemd", Name: "gridd.service",
				Registered: true, Enabled: true, Active: autostart.SuperviseActiveRunning, PID: 4242,
			},
		}
		withFakeSupervisor(t, f)

		if _, err := runSuperviseCLI(t, "daemon", "start"); err == nil || !strings.Contains(err.Error(), daemon.ErrAlreadyRunning.Error()) {
			t.Fatalf("daemon start when running: err=%v, want ErrAlreadyRunning", err)
		}
		out, err := runSuperviseCLI(t, "daemon", "start", "--if-not-running")
		if err != nil {
			t.Fatalf("daemon start --if-not-running: %v", err)
		}
		if !strings.Contains(out, "Grid daemon already running") {
			t.Errorf("output = %q", out)
		}
	})

	t.Run("stop stops supervised gridd without touching live gmuxd engines", func(t *testing.T) {
		f := &fakeSupervisor{
			status: autostart.SuperviseStatus{
				Platform: "linux", Manager: "systemd", Name: "gridd.service",
				Registered: true, Enabled: true, Active: autostart.SuperviseActiveRunning, PID: 4242,
			},
		}
		withFakeSupervisor(t, f)

		out, err := runSuperviseCLI(t, "daemon", "stop")
		if err != nil {
			t.Fatalf("daemon stop: %v", err)
		}
		if len(f.actions) != 1 || f.actions[0] != "stop" {
			t.Fatalf("actions = %v, want [stop]", f.actions)
		}
		if !strings.Contains(out, "live gmuxd engines untouched") {
			t.Errorf("output = %q", out)
		}
	})

	t.Run("stop reports not running when supervised gridd is stopped", func(t *testing.T) {
		f := &fakeSupervisor{
			status: autostart.SuperviseStatus{
				Platform: "linux", Manager: "systemd", Name: "gridd.service",
				Registered: true, Enabled: true, Active: autostart.SuperviseActiveStopped,
			},
		}
		withFakeSupervisor(t, f)

		out, err := runSuperviseCLI(t, "daemon", "stop")
		if err != nil {
			t.Fatalf("daemon stop: %v", err)
		}
		if len(f.actions) != 0 {
			t.Fatalf("actions = %v, want none", f.actions)
		}
		if !strings.Contains(out, "Grid daemon not running") {
			t.Errorf("output = %q", out)
		}
	})

	t.Run("status --json reports supervised gridd and port ownership", func(t *testing.T) {
		pinFreePort(t)
		withPortOwnerStub(t, func(context.Context, string, int) (*ports.PortOwner, error) {
			return &ports.PortOwner{PID: 5511, Command: "gridd", Source: "test"}, nil
		})
		f := &fakeSupervisor{
			status: autostart.SuperviseStatus{
				Platform: "linux", Manager: "systemd", Name: "gridd.service",
				Registered: true, Enabled: true, Active: autostart.SuperviseActiveRunning, PID: 5511,
			},
		}
		withFakeSupervisor(t, f)

		out, err := runSuperviseCLI(t, "daemon", "status", "--json")
		if err != nil {
			t.Fatalf("daemon status --json: %v", err)
		}
		var got statusReport
		unwrapEnvelopeResult(t, out, &got)
		if !got.Daemon.Running || got.Daemon.Mode != "supervised" || got.Daemon.Service != "gridd.service" || got.Daemon.PID != 5511 {
			t.Fatalf("daemon status JSON = %+v", got.Daemon)
		}
		if got.Port.State != portStateHeldByDaemon || got.Port.HolderPID != 5511 {
			t.Fatalf("port status JSON = %+v", got.Port)
		}
	})

	t.Run("falls back to legacy when legacy daemon is already running", func(t *testing.T) {
		daemonIsRunningFn = func() bool { return true }
		defer func() { daemonIsRunningFn = func() bool { return false } }()
		legacyCalled := false
		daemonStartFn = func() error {
			legacyCalled = true
			return daemon.ErrAlreadyRunning
		}
		f := &fakeSupervisor{}
		withFakeSupervisor(t, f)

		out, err := runSuperviseCLI(t, "daemon", "start", "--if-not-running")
		if err != nil {
			t.Fatalf("daemon start --if-not-running with legacy running: %v", err)
		}
		if legacyCalled {
			t.Error("expected --if-not-running short-circuit before legacy daemonStartFn")
		}
		if len(f.installOpts) != 0 || len(f.actions) != 0 {
			t.Errorf("supervisor should not run when legacy is active: install=%+v actions=%v", f.installOpts, f.actions)
		}
		if !strings.Contains(out, "Grid daemon already running") {
			t.Errorf("output = %q", out)
		}
	})
}
