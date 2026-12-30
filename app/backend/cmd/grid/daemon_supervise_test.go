package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"grid/internal/daemon/autostart"
	"grid/internal/gridstore"
)

type fakeSupervisor struct {
	installOpts   []autostart.SuperviseInstallOptions
	uninstallOpts []autostart.SuperviseUninstallOptions
	actions       []string
	result        autostart.SuperviseResult
	status        autostart.SuperviseStatus
	logs          string
	err           error
}

func (f *fakeSupervisor) Install(_ context.Context, opts autostart.SuperviseInstallOptions) (autostart.SuperviseResult, error) {
	f.installOpts = append(f.installOpts, opts)
	return f.result, f.err
}
func (f *fakeSupervisor) Uninstall(_ context.Context, opts autostart.SuperviseUninstallOptions) (autostart.SuperviseResult, error) {
	f.uninstallOpts = append(f.uninstallOpts, opts)
	return f.result, f.err
}
func (f *fakeSupervisor) Start(context.Context) error {
	f.actions = append(f.actions, "start")
	return f.err
}
func (f *fakeSupervisor) Stop(context.Context) error {
	f.actions = append(f.actions, "stop")
	return f.err
}
func (f *fakeSupervisor) Restart(context.Context) error {
	f.actions = append(f.actions, "restart")
	return f.err
}
func (f *fakeSupervisor) Status(context.Context) (autostart.SuperviseStatus, error) {
	return f.status, f.err
}
func (f *fakeSupervisor) Logs(_ context.Context, _ int) (string, error) {
	return f.logs, f.err
}

func withFakeSupervisor(t *testing.T, f *fakeSupervisor) {
	t.Helper()
	orig := superviseBackendFn
	superviseBackendFn = func() (autostart.SupervisorBackend, error) { return f, nil }
	t.Cleanup(func() { superviseBackendFn = orig })
}

func runSuperviseCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	buf := new(bytes.Buffer)
	root := newRootCmd()
	root.SetOut(buf)
	root.SetErr(new(bytes.Buffer))
	root.SetArgs(args)
	err := root.Execute()
	return buf.String(), err
}

func TestDaemonSuperviseRegistered(t *testing.T) {
	root := newRootCmd()
	dCmd := findChildCmd(root, "daemon")
	s := findChildCmd(dCmd, "supervise")
	if s == nil {
		t.Fatal("daemon has no 'supervise' subcommand")
	}
	for _, want := range []string{"on", "off", "start", "stop", "restart", "status", "logs", "diagnose"} {
		c := findChildCmd(s, want)
		if c == nil {
			t.Errorf("supervise subcommand %q not registered", want)
			continue
		}
		if c.Flags().Lookup("json") == nil {
			t.Errorf("supervise %s missing --json flag", want)
		}
	}
	if findChildCmd(s, "on").Flags().Lookup("now") == nil {
		t.Error("supervise on missing --now flag")
	}
	if findChildCmd(s, "off").Flags().Lookup("stop") == nil {
		t.Error("supervise off missing --stop flag")
	}
	if findChildCmd(s, "logs").Flags().Lookup("lines") == nil {
		t.Error("supervise logs missing --lines flag")
	}
	if strings.Contains(strings.ToLower(s.Short+s.Long), "opt-in") || strings.Contains(strings.ToLower(dCmd.Short+dCmd.Long), "opt-in") {
		t.Error("daemon/supervise help text must not frame supervised gridd as opt-in")
	}
}

func TestDaemonSuperviseVerbs(t *testing.T) {
	yes := true
	f := &fakeSupervisor{
		result: autostart.SuperviseResult{Name: "gridd.service", Path: "/u/gridd.service", Changed: true, Started: true},
		status: autostart.SuperviseStatus{
			Platform: "linux", Manager: "systemd", Name: "gridd.service", Path: "/u/gridd.service",
			Registered: true, Enabled: true, Active: autostart.SuperviseActiveRunning, StartsAt: autostart.StartsAtBoot, Linger: &yes, PID: 1234,
		},
		logs: "log line 1\nlog line 2\n",
	}
	withFakeSupervisor(t, f)

	out, err := runSuperviseCLI(t, "daemon", "supervise", "on", "--now", "--json")
	if err != nil {
		t.Fatalf("supervise on --now --json: %v", err)
	}
	if len(f.installOpts) != 1 || !f.installOpts[0].Now {
		t.Errorf("installOpts = %+v, want Now=true", f.installOpts)
	}
	var res autostart.SuperviseResult
	unwrapEnvelopeResult(t, out, &res)
	if !res.Changed || !res.Started || res.Name != "gridd.service" {
		t.Errorf("on result = %+v", res)
	}

	f.result.Stopped = true
	if _, err := runSuperviseCLI(t, "daemon", "supervise", "off", "--stop"); err != nil {
		t.Fatalf("supervise off --stop: %v", err)
	}
	if len(f.uninstallOpts) != 1 || !f.uninstallOpts[0].Stop {
		t.Errorf("uninstallOpts = %+v, want Stop=true", f.uninstallOpts)
	}

	for _, verb := range []string{"start", "stop", "restart"} {
		out, err := runSuperviseCLI(t, "daemon", "supervise", verb, "--json")
		if err != nil {
			t.Fatalf("supervise %s --json: %v", verb, err)
		}
		var act superviseActionResult
		unwrapEnvelopeResult(t, out, &act)
		if act.Action != verb {
			t.Errorf("action = %q, want %q", act.Action, verb)
		}
	}

	out, err = runSuperviseCLI(t, "daemon", "supervise", "logs", "--lines", "10", "--json")
	if err != nil {
		t.Fatalf("supervise logs --json: %v", err)
	}
	var lr superviseLogsResult
	unwrapEnvelopeResult(t, out, &lr)
	if lr.Lines != 10 || !strings.Contains(lr.Logs, "log line 2") {
		t.Errorf("logs result = %+v", lr)
	}
}

func TestDaemonSuperviseStatusAndDiagnose_JSONAndText(t *testing.T) {
	f := &fakeSupervisor{}
	withFakeSupervisor(t, f)

	origDiag := superviseDiagnoseFn
	t.Cleanup(func() { superviseDiagnoseFn = origDiag })
	shPID := uint32(222)
	fgPID := uint32(333)
	fgComm := "sleep"
	superviseDiagnoseFn = func(_ context.Context, _ autostart.DiagnoseOptions) (autostart.DiagnoseReport, error) {
		return autostart.DiagnoseReport{
			Classification: autostart.DiagServerDownEnginesAlive,
			Summary:        "server loss only: Grid server is down, while 1 gmuxd engine(s) and 1 terminal(s) remain alive",
			RecoveryHint:   "live terminals are unaffected — reconnect by running `grid daemon supervise start`",
			StoreState:     "ok",
			HostID:         "host_01JTEST",
			Server: autostart.DiagnoseServerReport{
				Running: false,
				Host:    "127.0.0.1",
				Port:    6133,
				Supervisor: &autostart.SuperviseStatus{
					Platform: "linux", Manager: "systemd", Name: "gridd.service", Path: "/u/gridd.service",
					Registered: true, Enabled: true, Active: autostart.SuperviseActiveStopped, StartsAt: autostart.StartsAtBoot,
				},
				LogPath: "/state/logs/gridd.log",
				LogTail: "clean shutdown\n",
			},
			Engines: []autostart.DiagnoseEngineReport{{
				MuxID:         "ws_01J",
				WorkspaceSlug: "alpha",
				Status:        gridstore.EngineRunning,
				Reachable:     true,
				PID:           999,
				SpawnMode:     gridstore.MuxSpawnSystemd,
				Unit:          "grid-mux-ws_01J.service",
				SocketPresent: true,
				Terminals: []autostart.DiagnoseTerminalReport{{
					TerminalID:     1,
					Incarnation:    2,
					State:          gridstore.TerminalLive,
					ShellPID:       &shPID,
					ForegroundPID:  &fgPID,
					ForegroundComm: &fgComm,
					Cwd:            "/tmp/alpha",
				}},
			}},
			Siblings: []autostart.SiblingStatus{{Name: "grid-jobs", Present: true}},
		}, nil
	}

	out, err := runSuperviseCLI(t, "daemon", "supervise", "diagnose", "--json")
	if err != nil {
		t.Fatalf("diagnose --json: %v", err)
	}
	var got autostart.DiagnoseReport
	unwrapEnvelopeResult(t, out, &got)
	if got.Classification != autostart.DiagServerDownEnginesAlive || len(got.Engines) != 1 || got.Engines[0].PID != 999 {
		t.Fatalf("diagnose JSON = %+v", got)
	}

	text, err := runSuperviseCLI(t, "daemon", "supervise", "diagnose")
	if err != nil {
		t.Fatalf("diagnose text: %v", err)
	}
	for _, want := range []string{
		"Classification: server_down_engines_alive",
		"ws_01J (ws=alpha): status=running pid=999",
		"terminal 1#2: state=live shell_pid=222 fg_pid=333",
		"grid-jobs: running",
		"clean shutdown",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnose text missing %q:\n%s", want, text)
		}
	}

	stText, err := runSuperviseCLI(t, "daemon", "supervise", "status")
	if err != nil {
		t.Fatalf("status text: %v", err)
	}
	if !strings.Contains(stText, "Verdict:     server_down_engines_alive") {
		t.Errorf("status text missing verdict:\n%s", stText)
	}
}

func TestDaemonSupervise_PositionalArgExits2(t *testing.T) {
	_, err := runSuperviseCLI(t, "daemon", "supervise", "status", "unexpected")
	if err == nil {
		t.Fatal("expected usage error for positional arg")
	}
	if code := exitCode(err); code != 2 {
		t.Errorf("exitCode = %d, want 2", code)
	}
}
