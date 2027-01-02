package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func sha256File(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(b)
}

func seedOfflineSchemaV3GridStore(t *testing.T, gridDir string) (hostID, pageID, tabID string) {
	t.Helper()
	ctx := context.Background()
	store := gridpages.NewIntegratedStore(gridDir, gridpages.StoreOptions{
		DefaultName:     "offline-ws",
		CanonicalOrigin: "https://offline.example.org",
	})
	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	wsPreset := "ws-preset"
	upd, err := store.UpdateWorkspace(ctx, gridv2.UpdateWorkspaceReq{
		ExpectedRev: wsDoc.Rev,
		AgentPreset: &wsPreset,
	})
	if err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	created, err := store.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: upd.Workspace.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:        gridv2.TabTerminal,
			Title:       "tab-main",
			AgentPreset: "tab-preset",
			Terminal:    &gridv2.TerminalTabSpec{},
		},
	}, gridpages.TerminalBinding{TerminalID: 2002, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close seed store: %v", err)
	}
	return wsDoc.HostID, created.Page.ID, created.Tab.ID
}

func TestOfflinePathsDoNotMutateSchemaV3StateDB(t *testing.T) {
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TMUX_PANE", "")

	gridDir := filepath.Join(stateHome, "grid", "grid")
	_, _, tabID := seedOfflineSchemaV3GridStore(t, gridDir)
	dbPath := filepath.Join(gridDir, "state.db")

	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Chmod(dbPath, 0o444); err != nil {
		t.Fatalf("chmod 0444 state.db: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dbPath, 0o600) })

	beforeSum := sha256File(t, dbPath)

	// 1. gig-context uses OpenDefaultReadOnlyStore offline.
	origGigEnv := gigCtxGmuxEnvFn
	gigCtxGmuxEnvFn = func() (string, string) {
		return "2002", "/tmp/state/mux/gmux.sock"
	}
	t.Cleanup(func() { gigCtxGmuxEnvFn = origGigEnv })

	if p, src := answer(t, execGigContext(t)); p != "tab-preset" || src != "tab tab-main" {
		t.Fatalf("gig-context = (%q, %q), want (tab-preset, tab tab-main)", p, src)
	}

	// 2. tab url uses OpenDefaultReadOnlyStore offline when local gmux.sock is live.
	muxDir := filepath.Join(stateHome, "grid", "mux")
	if err := os.MkdirAll(muxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(muxDir, "gmux.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	t.Setenv("GRID_PORT", "1")
	t.Setenv("GRID_HOST", "127.0.0.1")

	origTabEnv := callerGmuxEnvFn
	callerGmuxEnvFn = func() (string, string) {
		return "2002", sockPath
	}
	t.Cleanup(func() { callerGmuxEnvFn = origTabEnv })

	stdout, _, err := runTargetCmd(t, "", "tab", "url")
	if err != nil {
		t.Fatalf("offline tab url: %v", err)
	}
	if !strings.Contains(stdout, "https://offline.example.org/"+tabID) {
		t.Fatalf("offline tab url = %q, want https://offline.example.org/%s", stdout, tabID)
	}

	// 3. agent hook writes sidecar offline without touching state.db.
	t.Setenv("GMUX_TERMINAL_ID", "2002")
	t.Setenv("GMUX_SOCKET", "/tmp/state/mux/gmux.sock")
	t.Setenv("GMUX_INCARNATION", "3")
	origHookStdin := hookStdinFn
	hookStdinFn = func() io.Reader {
		return strings.NewReader(`{"session_id":"sess-offline-1","source":"startup"}`)
	}
	t.Cleanup(func() { hookStdinFn = origHookStdin })
	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"agent", "hook", "--agent", "claude", "active"})
	if err := root.Execute(); err != nil {
		t.Fatalf("offline agent hook: %v", err)
	}
	agentStateDir := filepath.Join(stateHome, "grid", "agent-state")
	sc, err := gridpages.ReadAgentState(agentStateDir, 2002)
	if err != nil || sc == nil {
		t.Fatalf("ReadAgentState = (%+v, %v)", sc, err)
	}
	if sc.State != "active" || sc.AgentSession != "claude:sess-offline-1" {
		t.Fatalf("unexpected sidecar: %+v", sc)
	}

	// 4. context save works offline without touching state.db.
	ctxRoot := newRootCmd()
	ctxOut := &bytes.Buffer{}
	ctxErr := &bytes.Buffer{}
	ctxRoot.SetIn(strings.NewReader("offline handoff note body"))
	ctxRoot.SetOut(ctxOut)
	ctxRoot.SetErr(ctxErr)
	ctxRoot.SetArgs([]string{"context", "save", "--name", "offline-handoff", "--json"})
	if err := ctxRoot.Execute(); err != nil {
		t.Fatalf("offline context save: %v (stderr=%s)", err, ctxErr.String())
	}

	afterSum := sha256File(t, dbPath)
	if beforeSum != afterSum {
		t.Fatalf("state.db was mutated during offline commands")
	}
	if info, err := os.Stat(dbPath + "-wal"); err == nil && info.Size() != 0 {
		t.Fatalf("read-only offline commands wrote WAL frames: size=%d", info.Size())
	}
}

func TestDoctorSoleWriterPreflightMatrixAndJSON(t *testing.T) {
	orig := soleWriterPreflightFn
	t.Cleanup(func() { soleWriterPreflightFn = orig })

	cases := []struct {
		name     string
		report   gridpages.WriterPreflightReport
		wantOK   bool
		wantWarn bool
		wantText string
	}{
		{
			name: "clean",
			report: gridpages.WriterPreflightReport{
				Status:                 gridpages.WriterPreflightClean,
				SchemaVersion:          3,
				SupportedSchemaVersion: 3,
				SoleWriterActive:       true,
				Findings:               []gridpages.ObsoleteWriterFinding{},
			},
			wantOK:   true,
			wantWarn: false,
			wantText: "[ OK ] sole-writer preflight",
		},
		{
			name: "upgrade_ready",
			report: gridpages.WriterPreflightReport{
				Status:                 gridpages.WriterPreflightUpgradeReady,
				SchemaVersion:          0,
				SupportedSchemaVersion: 3,
				Findings:               []gridpages.ObsoleteWriterFinding{},
			},
			wantOK:   true,
			wantWarn: true,
			wantText: "[WARN] sole-writer preflight — upgrade_ready",
		},
		{
			name: "obsolete_writers_detected",
			report: gridpages.WriterPreflightReport{
				Status:                 gridpages.WriterPreflightObsoleteWriters,
				SchemaVersion:          3,
				SupportedSchemaVersion: 3,
				Findings: []gridpages.ObsoleteWriterFinding{
					{
						Kind:   gridpages.ObsoleteWriterLegacyCronLoop,
						Target: "cron/default.yaml",
						Detail: "entry abc runs operator-loop",
						Remedy: "remove legacy operator-loop entry",
					},
				},
			},
			wantOK:   false,
			wantText: "[FAIL] sole-writer preflight (obsolete_writers_detected)",
		},
		{
			name: "incompatible_schema",
			report: gridpages.WriterPreflightReport{
				Status:                 gridpages.WriterPreflightIncompatibleSchema,
				SchemaVersion:          2,
				SupportedSchemaVersion: 3,
				Findings: []gridpages.ObsoleteWriterFinding{{
					Kind:   gridpages.ObsoleteWriterIncompatibleSchema,
					Detail: "the saved workspace is from an older Grid",
					Remedy: "move state.db to a backup folder",
				}},
			},
			wantOK:   false,
			wantText: "[FAIL] sole-writer preflight (incompatible_schema) — the saved workspace is from an older Grid — move state.db to a backup folder",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			soleWriterPreflightFn = func(context.Context) gridpages.WriterPreflightReport {
				return tc.report
			}
			rep := runDoctorChecks()
			var row *doctorCheck
			for i := range rep.Checks {
				if rep.Checks[i].Name == "sole-writer preflight" {
					row = &rep.Checks[i]
					break
				}
			}
			if row == nil {
				t.Fatalf("missing sole-writer preflight row")
			}
			if row.OK != tc.wantOK || row.Warn != tc.wantWarn {
				t.Fatalf("row = %+v, want OK=%v Warn=%v", *row, tc.wantOK, tc.wantWarn)
			}

			cmd := newDoctorCmd()
			var out, errBuf bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			origColor := doctorWarnColorFn
			doctorWarnColorFn = func(_ io.Writer) bool { return false }
			renderErr := renderDoctorReport(cmd, rep, false)
			doctorWarnColorFn = origColor
			if tc.wantOK && renderErr != nil {
				t.Fatalf("human render unexpected err: %v", renderErr)
			}
			if !tc.wantOK && renderErr == nil {
				t.Fatalf("human render expected failure err")
			}
			if !strings.Contains(errBuf.String(), tc.wantText) {
				t.Fatalf("human stderr = %q, want %q", errBuf.String(), tc.wantText)
			}

			jsonCmd := newDoctorCmd()
			out.Reset()
			errBuf.Reset()
			jsonCmd.SetOut(&out)
			jsonCmd.SetErr(&errBuf)
			_ = renderDoctorReport(jsonCmd, rep, true)
			var env struct {
				OK     bool         `json:"ok"`
				Result doctorReport `json:"result"`
			}
			if err := json.Unmarshal(out.Bytes(), &env); err != nil {
				t.Fatalf("decode doctor json: %v (%s)", err, out.String())
			}
			var jsonRow *doctorCheck
			for i := range env.Result.Checks {
				if env.Result.Checks[i].Name == "sole-writer preflight" {
					jsonRow = &env.Result.Checks[i]
					break
				}
			}
			if jsonRow == nil || jsonRow.Preflight == nil || jsonRow.Preflight.Status != tc.report.Status {
				t.Fatalf("json row = %+v, want status %s", jsonRow, tc.report.Status)
			}
		})
	}
}

func TestDoctorSoleWriterPreflightLiveEvaluation(t *testing.T) {
	stateHome := t.TempDir()
	gridDir := filepath.Join(stateHome, "grid", "grid")
	seedOfflineSchemaV3GridStore(t, gridDir)

	lock, err := gridpages.AcquireWriterLock(gridDir, gridpages.WriterLockOwner{
		PID:        os.Getpid(),
		ServerMode: "headless",
		BindAddr:   "127.0.0.1:16133",
		StartedAt:  time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("AcquireWriterLock: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"v0.2.0","serverMode":"headless","capabilities":{"soleWriter":true}}`))
	}))
	defer srv.Close()

	rep := gridpages.EvaluateWriterPreflight(context.Background(), gridpages.WriterPreflightOptions{
		GridDir:          gridDir,
		OperatorStateDir: filepath.Join(stateHome, "grid", "operator"),
		CronDir:          filepath.Join(stateHome, "grid", "cron"),
		HealthURL:        srv.URL + "/api/health",
	})
	row := soleWriterPreflightCheckFrom(rep)
	if !row.OK || row.Warn {
		t.Fatalf("live clean row = %+v, want OK=true Warn=false", row)
	}
}
