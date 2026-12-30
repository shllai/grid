package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/gridstore"
)

func sha256File(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(b)
}

func seedOfflineSchemaV2GridStore(t *testing.T, gridDir string) (wsID, tabID, sfcID string) {
	t.Helper()
	store := gridstore.NewStore(gridDir)
	wsID = gridstore.NewWorkspaceID()
	tabID = gridstore.NewTabID()
	stkID := gridstore.NewStackID()
	sfcID = gridstore.NewSurfaceID()
	resID := gridstore.NewResourceID()

	doc := gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		Rev:           1,
		UpdatedAt:     time.Now().UTC(),
		ID:            wsID,
		Slug:          "offline-ws",
		Name:          "Offline WS",
		MuxID:         wsID,
		AgentPreset:   "ws-preset",
		TabOrder:      []string{tabID},
		Tabs: map[string]gridstore.Tab{
			tabID: {
				ID:             tabID,
				Title:          "tab-main",
				AgentPreset:    "tab-preset",
				FocusedStackID: stkID,
				Layout: &gridstore.LayoutNode{
					Type:            gridstore.LayoutStack,
					ID:              stkID,
					ActiveSurfaceID: sfcID,
					SurfaceIDs:      []string{sfcID},
				},
			},
		},
		Surfaces: map[string]gridstore.Surface{
			sfcID: {ID: sfcID, Kind: gridstore.SurfaceTerminal, ResourceID: resID},
		},
		Resources: map[string]gridstore.Resource{
			resID: {
				ID:   resID,
				Kind: gridstore.SurfaceTerminal,
				Terminal: &gridstore.TerminalResource{
					MuxID:           wsID,
					TerminalID:      2002,
					LastIncarnation: 1,
				},
			},
		},
	}
	if _, _, _, err := store.CreateWorkspace(doc, 0, gridstore.OpSpec{}); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close seed store: %v", err)
	}
	return wsID, tabID, sfcID
}

func TestOfflinePathsDoNotMutateSchemaV2StateDB(t *testing.T) {
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TMUX_PANE", "")

	gridDir := filepath.Join(stateHome, "grid", "grid")
	wsID, tabID, sfcID := seedOfflineSchemaV2GridStore(t, gridDir)
	dbPath := filepath.Join(gridDir, "state.db")

	// Checkpoint WAL & remove -wal/-shm, then make state.db read-only (0444) so
	// any accidental write attempt would fail loudly.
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
		return "2002", "/tmp/state/mux/" + wsID + "/gmux.sock"
	}
	t.Cleanup(func() { gigCtxGmuxEnvFn = origGigEnv })

	if p, src := answer(t, execGigContext(t)); p != "tab-preset" || src != "tab tab-main" {
		t.Fatalf("gig-context = (%q, %q), want (tab-preset, tab tab-main)", p, src)
	}

	// 2. tab url uses OpenDefaultReadOnlyStore offline.
	origTabEnv := tabURLGmuxEnvFn
	tabURLGmuxEnvFn = func() (string, string) {
		return "2002", "/tmp/state/mux/" + wsID + "/gmux.sock"
	}
	t.Cleanup(func() { tabURLGmuxEnvFn = origTabEnv })

	stdout, _, err := runTargetCmd(t, "", "tab", "url", "--pane")
	if err != nil {
		t.Fatalf("offline tab url: %v", err)
	}
	if !strings.Contains(stdout, "/workspace/offline-ws/"+tabID+"#"+sfcID) {
		t.Fatalf("offline tab url = %q, want workspace/offline-ws/%s#%s", stdout, tabID, sfcID)
	}

	// 3. agent hook writes sidecar offline without touching state.db.
	t.Setenv("GMUX_TERMINAL_ID", "2002")
	t.Setenv("GMUX_SOCKET", "/tmp/state/mux/"+wsID+"/gmux.sock")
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
	sc, err := gridstore.ReadAgentState(agentStateDir, wsID, 2002)
	if err != nil || sc == nil {
		t.Fatalf("ReadAgentState = (%+v, %v)", sc, err)
	}
	if sc.State != "active" || sc.AgentSession != "claude:sess-offline-1" {
		t.Fatalf("unexpected sidecar: %+v", sc)
	}

	// 4. context save/load/list work offline without touching state.db.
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
		report   gridstore.WriterPreflightReport
		wantOK   bool
		wantWarn bool
		wantText string
	}{
		{
			name: "clean",
			report: gridstore.WriterPreflightReport{
				Status:                 gridstore.WriterPreflightClean,
				SchemaVersion:          2,
				SupportedSchemaVersion: 2,
				SoleWriterActive:       true,
				Findings:               []gridstore.ObsoleteWriterFinding{},
			},
			wantOK:   true,
			wantWarn: false,
			wantText: "[ OK ] sole-writer preflight",
		},
		{
			name: "upgrade_ready",
			report: gridstore.WriterPreflightReport{
				Status:                 gridstore.WriterPreflightUpgradeReady,
				SchemaVersion:          1,
				SupportedSchemaVersion: 2,
				Findings:               []gridstore.ObsoleteWriterFinding{},
			},
			wantOK:   true,
			wantWarn: true,
			wantText: "[WARN] sole-writer preflight — upgrade_ready",
		},
		{
			name: "obsolete_writers_detected",
			report: gridstore.WriterPreflightReport{
				Status:                 gridstore.WriterPreflightObsoleteWriters,
				SchemaVersion:          1,
				SupportedSchemaVersion: 2,
				Findings: []gridstore.ObsoleteWriterFinding{
					{
						Kind:   gridstore.ObsoleteWriterLegacyCronLoop,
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
			report: gridstore.WriterPreflightReport{
				Status:                 gridstore.WriterPreflightIncompatibleSchema,
				SchemaVersion:          99,
				SupportedSchemaVersion: 2,
				Findings:               []gridstore.ObsoleteWriterFinding{},
			},
			wantOK:   false,
			wantText: "[FAIL] sole-writer preflight (incompatible_schema)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			soleWriterPreflightFn = func(context.Context) gridstore.WriterPreflightReport {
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

			// Verify human rendering.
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

			// Verify --json envelope preserves structured preflight report.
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
	seedOfflineSchemaV2GridStore(t, gridDir)

	lock, err := gridstore.AcquireWriterLock(gridDir, gridstore.WriterLockOwner{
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

	rep := gridstore.EvaluateWriterPreflight(context.Background(), gridstore.WriterPreflightOptions{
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
