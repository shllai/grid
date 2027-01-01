package autostart

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/ports"

	_ "modernc.org/sqlite"
)

// writeVersionedStore fabricates a state.db whose meta row claims version.
func writeVersionedStore(t *testing.T, gridDir string, version int) string {
	t.Helper()
	if err := os.MkdirAll(gridDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(gridDir, "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta VALUES ('schema_version', ?)`, strconv.Itoa(version)); err != nil {
		t.Fatal(err)
	}
	return path
}

func diagnoseStore(t *testing.T, tmp string, sup SupervisorBackend, healthy bool) DiagnoseReport {
	t.Helper()
	rep, err := DiagnoseHost(context.Background(), DiagnoseOptions{
		GOOS:              "darwin",
		Supervisor:        sup,
		GridDir:           filepath.Join(tmp, "grid"),
		MuxDir:            filepath.Join(tmp, "mux"),
		AgentStateDir:     filepath.Join(tmp, "agent-state"),
		LogsDir:           filepath.Join(tmp, "logs"),
		Host:              "127.0.0.1",
		Port:              21999,
		ProbeHTTP:         func(context.Context, string, int) (string, bool, error) { return "headless", healthy, nil },
		FindPortOwner:     func(context.Context, string, int) (*ports.PortOwner, error) { return nil, nil },
		ProbeLegacyDaemon: func(context.Context) (string, bool) { return "", false },
		ProbeSiblings:     func(context.Context) []SiblingStatus { return nil },
	})
	if err != nil {
		t.Fatalf("DiagnoseHost: %v", err)
	}
	return rep
}

func TestDiagnoseHost_UnusableStore(t *testing.T) {
	exit0, exit78 := 0, GriddExitStoreUnusable
	registered := func(active string, lastExit *int) SuperviseStatus {
		return SuperviseStatus{Registered: true, Enabled: true, Active: active, LastExitCode: lastExit, LastResult: "success"}
	}
	moveAside := []string{"grid daemon supervise stop", "state.db-wal and state.db-shm", "backup folder", "grid daemon supervise start", "empty workspace"}

	tests := []struct {
		name       string
		write      func(t *testing.T, gridDir string)
		status     SuperviseStatus
		healthy    bool
		want       DiagnosticClassification
		summary    string
		hint       []string
		notHint    string
		wantActive string
	}{
		{
			name:       "older store after a launchd exit 0",
			write:      func(t *testing.T, dir string) { writeVersionedStore(t, dir, 2) },
			status:     registered(SuperviseActiveStopped, &exit0),
			want:       DiagStoreIncompatible,
			summary:    "older, incompatible Grid (store schema v2; this version needs v3)",
			hint:       moveAside,
			wantActive: SuperviseActiveFailed,
		},
		{
			name:       "older store while an earlier gridd build is still being respawned",
			write:      func(t *testing.T, dir string) { writeVersionedStore(t, dir, 2) },
			status:     registered(SuperviseActiveRunning, &exit78),
			want:       DiagStoreIncompatible,
			summary:    "cannot start",
			hint:       moveAside,
			wantActive: SuperviseActiveFailed,
		},
		{
			name:       "older store after a deliberate stop",
			write:      func(t *testing.T, dir string) { writeVersionedStore(t, dir, 2) },
			status:     registered(SuperviseActiveStopped, nil),
			want:       DiagStoreIncompatible,
			summary:    "older, incompatible Grid",
			hint:       moveAside,
			wantActive: SuperviseActiveStopped,
		},
		{
			name:       "newer store asks for an upgrade",
			write:      func(t *testing.T, dir string) { writeVersionedStore(t, dir, 99) },
			status:     registered(SuperviseActiveStopped, &exit0),
			want:       DiagStoreIncompatible,
			summary:    "newer Grid (store schema v99; this version supports v3)",
			hint:       []string{"grid update", "grid daemon supervise start"},
			notHint:    "backup folder",
			wantActive: SuperviseActiveFailed,
		},
		{
			name: "damaged store",
			write: func(t *testing.T, dir string) {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "state.db"), bytes.Repeat([]byte("not a database "), 100), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			status:     registered(SuperviseActiveStopped, &exit0),
			want:       DiagStoreCorrupt,
			summary:    "saved workspace is damaged",
			hint:       moveAside,
			wantActive: SuperviseActiveFailed,
		},
		{
			name:       "answering server keeps its verdict",
			write:      func(t *testing.T, dir string) { writeVersionedStore(t, dir, 2) },
			status:     registered(SuperviseActiveRunning, nil),
			healthy:    true,
			want:       DiagHealthy,
			summary:    "healthy",
			wantActive: SuperviseActiveRunning,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			gridDir := filepath.Join(tmp, "grid")
			tt.write(t, gridDir)
			before, err := os.ReadFile(filepath.Join(gridDir, "state.db"))
			if err != nil {
				t.Fatal(err)
			}

			rep := diagnoseStore(t, tmp, &stubDiagSupervisor{status: tt.status}, tt.healthy)
			if rep.Classification != tt.want || !strings.Contains(rep.Summary, tt.summary) {
				t.Fatalf("verdict = %s %q, want %s containing %q", rep.Classification, rep.Summary, tt.want, tt.summary)
			}
			for _, want := range tt.hint {
				if !strings.Contains(rep.RecoveryHint, want) {
					t.Errorf("recovery hint missing %q: %s", want, rep.RecoveryHint)
				}
			}
			if tt.notHint != "" && strings.Contains(rep.RecoveryHint, tt.notHint) {
				t.Errorf("recovery hint must not contain %q: %s", tt.notHint, rep.RecoveryHint)
			}
			for _, banned := range []string{"delete", "remove"} {
				if strings.Contains(rep.RecoveryHint, banned) {
					t.Errorf("recovery hint advises %q: %s", banned, rep.RecoveryHint)
				}
			}
			if rep.Server.Supervisor.Active != tt.wantActive {
				t.Errorf("supervisor active = %s, want %s", rep.Server.Supervisor.Active, tt.wantActive)
			}
			after, err := os.ReadFile(filepath.Join(gridDir, "state.db"))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("diagnose changed state.db (err=%v)", err)
			}
		})
	}
}

func TestClassifyUnusableStore_ReportsOnlyDetectedTerminals(t *testing.T) {
	err := &gridpages.IncompatibleSchemaError{StoredVersion: 2, SupportedVersion: 3}
	srv := DiagnoseServerReport{}

	_, without, hint := classifyUnusableStore(err, "/state/grid", srv, DiagnoseEngineReport{Status: gridv2.EngineNotStarted})
	if strings.Contains(without, "terminal") {
		t.Errorf("summary mentions terminals with no engine: %s", without)
	}
	if !strings.Contains(hint, "`grid daemon stop`") || strings.Contains(hint, "supervise") {
		t.Errorf("unregistered server needs the plain daemon commands: %s", hint)
	}
	_, with, _ := classifyUnusableStore(err, "/state/grid", srv, DiagnoseEngineReport{Status: gridv2.EngineRunning, Terminals: make([]DiagnoseTerminalReport, 2)})
	if !strings.Contains(with, "2 terminal(s) remain alive") {
		t.Errorf("summary omits live terminals: %s", with)
	}
	_, unversioned, _ := classifyUnusableStore(&gridpages.IncompatibleSchemaError{SupportedVersion: 3}, "/state/grid", srv, DiagnoseEngineReport{})
	if strings.Contains(unversioned, "v0") || !strings.Contains(unversioned, "no store schema version") {
		t.Errorf("unversioned store summary = %s", unversioned)
	}
}

func TestGriddExitCode(t *testing.T) {
	schema := fmt.Errorf("opening grid store: %w", &gridpages.IncompatibleSchemaError{StoredVersion: 2, SupportedVersion: 3})
	corrupt := &gridpages.CorruptError{Err: errors.New("schema v3 missing required table")}
	slowRead := &gridpages.CorruptError{Err: fmt.Errorf("missing singleton workspace row: %w", context.DeadlineExceeded)}
	tests := []struct {
		name   string
		err    error
		goos   string
		parent int
		want   int
	}{
		{"clean shutdown", nil, "darwin", 1, 0},
		{"held lock keeps retrying under launchd", errors.New("server.lock is held"), "darwin", 1, 1},
		{"held lock keeps retrying under systemd", errors.New("server.lock is held"), "linux", 1, 1},
		{"timed out read keeps retrying", slowRead, "darwin", 1, 1},
		{"schema under launchd stops KeepAlive", schema, "darwin", 1, 0},
		{"damage under launchd stops KeepAlive", corrupt, "darwin", 1, 0},
		{"schema from a macOS shell", schema, "darwin", 4242, GriddExitStoreUnusable},
		{"schema under systemd", schema, "linux", 1, GriddExitStoreUnusable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GriddExitCode(tt.err, tt.goos, tt.parent); got != tt.want {
				t.Errorf("GriddExitCode = %d, want %d", got, tt.want)
			}
		})
	}
}

// The plist is unchanged on purpose: exit 0 stops KeepAlive for jobs launchd
// already loaded, and the status that leaves behind must still read as failed.
func TestSuperviseLaunchd_GaveUpOnStoreReadsAsFailed(t *testing.T) {
	f := &superviseFakeLaunchd{pid: 888}
	l, _, _ := newSuperviseLaunchdTestBackend(t, f)
	if _, err := l.Install(context.Background(), SuperviseInstallOptions{Now: true}); err != nil {
		t.Fatal(err)
	}
	f.running = false
	f.lastExit = "0"
	tmp := t.TempDir()
	path := writeVersionedStore(t, filepath.Join(tmp, "grid"), 2)

	rep := diagnoseStore(t, tmp, l, false)
	if got := rep.Server.Supervisor.Summary(); got != "failed (login only)" {
		t.Fatalf("supervisor summary = %q", got)
	}

	if err := os.Rename(path, path+".backup"); err != nil {
		t.Fatal(err)
	}
	if rep := diagnoseStore(t, tmp, l, false); rep.Classification != DiagIdle {
		t.Fatalf("after moving the store aside: %s", rep.Classification)
	}
	f.calls = nil
	if err := l.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !f.running {
		t.Fatalf("Start must kickstart the loaded job: %v", f.calls)
	}
}

func TestSuperviseSystemd_StoreFailureStaysFailed(t *testing.T) {
	f := newSuperviseSystemdFakeRun()
	s, _, _ := newSuperviseSystemdTestBackend(t, f)
	if _, err := s.Install(context.Background(), SuperviseInstallOptions{Now: true}); err != nil {
		t.Fatal(err)
	}
	f.out["systemctl --user show "+superviseSystemdService+" -p ActiveState -p SubState -p MainPID -p NRestarts -p Result -p ExecMainStatus -p ExecMainStartTimestampMonotonic"] =
		"ActiveState=failed\nSubState=failed\nMainPID=0\nNRestarts=0\nResult=exit-code\nExecMainStatus=78\nExecMainStartTimestampMonotonic=5\n"
	st, err := s.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Active != SuperviseActiveFailed || st.RestartCount != 0 || st.LastExitCode == nil || *st.LastExitCode != GriddExitStoreUnusable {
		t.Fatalf("status = %+v", st)
	}
}

func TestCorrectStoppedStatus(t *testing.T) {
	exit0 := 0
	stopped := SuperviseStatus{Registered: true, Active: SuperviseActiveStopped, LastExitCode: &exit0}
	bad := filepath.Join(t.TempDir(), "grid")
	writeVersionedStore(t, bad, 2)
	running, neverRan := stopped, stopped
	running.Active = SuperviseActiveRunning
	neverRan.LastExitCode = nil

	tests := []struct {
		name string
		st   SuperviseStatus
		dir  string
		want string
	}{
		{"gave up on the store", stopped, bad, SuperviseActiveFailed},
		{"no store yet", stopped, t.TempDir(), SuperviseActiveStopped},
		{"running", running, bad, SuperviseActiveRunning},
		{"not run since loading", neverRan, bad, SuperviseActiveStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := tt.st
			CorrectStoppedStatus(context.Background(), tt.dir, &st)
			if st.Active != tt.want {
				t.Errorf("Active = %s, want %s", st.Active, tt.want)
			}
		})
	}
}
