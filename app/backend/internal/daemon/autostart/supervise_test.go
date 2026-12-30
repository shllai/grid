package autostart

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSupervisorBackend struct{}

func (fakeSupervisorBackend) Install(context.Context, SuperviseInstallOptions) (SuperviseResult, error) {
	return SuperviseResult{}, nil
}
func (fakeSupervisorBackend) Uninstall(context.Context, SuperviseUninstallOptions) (SuperviseResult, error) {
	return SuperviseResult{}, nil
}
func (fakeSupervisorBackend) Start(context.Context) error   { return nil }
func (fakeSupervisorBackend) Stop(context.Context) error    { return nil }
func (fakeSupervisorBackend) Restart(context.Context) error { return nil }
func (fakeSupervisorBackend) Status(context.Context) (SuperviseStatus, error) {
	return SuperviseStatus{}, nil
}
func (fakeSupervisorBackend) Logs(context.Context, int) (string, error) { return "", nil }

func withSuperviseRegistry(t *testing.T, r map[string]func() SupervisorBackend) {
	t.Helper()
	orig := superviseRegistry
	superviseRegistry = r
	t.Cleanup(func() { superviseRegistry = orig })
}

func TestSupervisorFor_Registry(t *testing.T) {
	withSuperviseRegistry(t, map[string]func() SupervisorBackend{})
	RegisterSupervisor("plan9", func() SupervisorBackend { return fakeSupervisorBackend{} })

	b, err := SupervisorFor("plan9")
	if err != nil {
		t.Fatalf("SupervisorFor(plan9) error = %v", err)
	}
	if _, ok := b.(fakeSupervisorBackend); !ok {
		t.Fatalf("SupervisorFor(plan9) = %T, want fakeSupervisorBackend", b)
	}

	_, err = SupervisorFor("windows")
	if err == nil || !strings.Contains(err.Error(), "not supported on windows") {
		t.Fatalf("SupervisorFor(windows) error = %v, want unsupported-platform error", err)
	}
}

func TestRegisterSupervisor_DuplicatePanics(t *testing.T) {
	withSuperviseRegistry(t, map[string]func() SupervisorBackend{})
	RegisterSupervisor("plan9", func() SupervisorBackend { return fakeSupervisorBackend{} })
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate RegisterSupervisor did not panic")
		}
	}()
	RegisterSupervisor("plan9", func() SupervisorBackend { return fakeSupervisorBackend{} })
}

func TestStartServerScript(t *testing.T) {
	got := StartServerScript("/opt/bin/gridd", []string{"INVOCATION_ID", "JOURNAL_STREAM"})
	want := `exec env -u 'INVOCATION_ID' -u 'JOURNAL_STREAM' '/opt/bin/gridd'`
	if got != want {
		t.Errorf("StartServerScript() = %q, want %q", got, want)
	}

	gotNoUnset := StartServerScript("/Users/o'neil/my bin/gridd", nil)
	wantNoUnset := `exec '/Users/o'\''neil/my bin/gridd'`
	if gotNoUnset != wantNoUnset {
		t.Errorf("StartServerScript(no unset) = %q, want %q", gotNoUnset, wantNoUnset)
	}
}

func TestSuperviseStatus_Summary(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name string
		s    SuperviseStatus
		want string
	}{
		{"unregistered", SuperviseStatus{}, SummaryOff},
		{"registered disabled", SuperviseStatus{Registered: true}, SummaryDisabled},
		{"linux running boot", SuperviseStatus{Platform: "linux", Registered: true, Enabled: true, Active: SuperviseActiveRunning, StartsAt: StartsAtBoot, Linger: &yes}, "running (boot)"},
		{"linux stopped boot", SuperviseStatus{Platform: "linux", Registered: true, Enabled: true, Active: SuperviseActiveStopped, StartsAt: StartsAtBoot, Linger: &yes}, "stopped (boot)"},
		{"linux failed boot", SuperviseStatus{Platform: "linux", Registered: true, Enabled: true, Active: SuperviseActiveFailed, StartsAt: StartsAtBoot, Linger: &yes}, "failed (boot)"},
		{"linux running linger off", SuperviseStatus{Platform: "linux", Registered: true, Enabled: true, Active: SuperviseActiveRunning, StartsAt: StartsAtLogin, Linger: &no}, "running (lingering is off)"},
		{"linux stopped linger unknown", SuperviseStatus{Platform: "linux", Registered: true, Enabled: true, Active: SuperviseActiveStopped, StartsAt: StartsAtLogin}, "stopped (lingering unknown)"},
		{"darwin running login", SuperviseStatus{Platform: "darwin", Registered: true, Enabled: true, Active: SuperviseActiveRunning, StartsAt: StartsAtLogin}, "running (login only)"},
		{"darwin stopped login", SuperviseStatus{Platform: "darwin", Registered: true, Enabled: true, Active: SuperviseActiveStopped, StartsAt: StartsAtLogin}, "stopped (login only)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.Summary(); got != tc.want {
				t.Errorf("Summary() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTailLogFile(t *testing.T) {
	missing, err := tailLogFile(filepath.Join(t.TempDir(), "absent.log"), 10)
	if err != nil || missing != "" {
		t.Fatalf("missing tail = (%q, %v), want empty nil", missing, err)
	}
	p := filepath.Join(t.TempDir(), "gridd.log")
	if err := os.WriteFile(p, []byte("l1\nl2\nl3\nl4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := tailLogFile(p, 2)
	if err != nil {
		t.Fatalf("tailLogFile: %v", err)
	}
	if got != "l3\nl4\n" {
		t.Errorf("tailLogFile(2) = %q, want %q", got, "l3\nl4\n")
	}
}
