package gridstore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func newShortMuxDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gs-mux-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func killHostDaemon(t *testing.T, muxDir string) {
	t.Helper()
	pidPath := filepath.Join(muxDir, "gmuxd.pid")
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func TestIntegration_EmptyWorkspaceAndWebviewOnlyTabZeroDaemons(t *testing.T) {
	store := NewStore(t.TempDir())
	muxDir := newShortMuxDir(t)
	muxMgr := NewMuxManager(muxDir, "")
	svc := NewService(store, muxMgr, ServiceOptions{
		Probes: ServiceProbes{
			CodeServerAvailable: func(context.Context) bool { return true },
			GUIAvailable:        func(context.Context) bool { return false },
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Create two empty workspaces -> 0 gmuxd processes.
	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "empty-ws",
		Name:        "Empty Workspace",
	})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	_, _, _, err = svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 1,
		Slug:        "empty-ws-2",
		Name:        "Empty Workspace 2",
	})
	if err != nil {
		t.Fatalf("CreateWorkspace 2: %v", err)
	}
	if muxMgr.IsSocketPresent() {
		t.Fatal("gmuxd socket must not exist for empty workspaces")
	}

	// Create webview-only tab + add vscode/gui surfaces -> still 0 gmuxd processes.
	ws, tab, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "web-only",
		Surface: &SurfaceSpec{
			Kind:    SurfaceWebview,
			Webview: &WebviewResource{URL: "https://shll.ai"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab webview: %v", err)
	}
	ws, _, _, err = svc.AddSurface(ctx, ws.ID, AddSurfaceReq{
		ExpectedRev: ws.Rev,
		TabID:       tab.ID,
		Surface:     SurfaceSpec{Kind: SurfaceVSCode, VSCode: &VSCodeResource{Folder: "/tmp"}},
	})
	if err != nil {
		t.Fatalf("AddSurface vscode: %v", err)
	}
	ws, _, _, err = svc.AddSurface(ctx, ws.ID, AddSurfaceReq{
		ExpectedRev: ws.Rev,
		TabID:       tab.ID,
		Surface:     SurfaceSpec{Kind: SurfaceGUI, GUI: &GuiResource{App: "Preview"}},
	})
	if err != nil {
		t.Fatalf("AddSurface gui: %v", err)
	}

	if entries, rerr := os.ReadDir(muxDir); rerr == nil && len(entries) != 0 {
		t.Fatalf("muxDir must remain empty for zero-terminal workspace, got %v", entries)
	}

	hostRec, err := svc.ReconcileHost(ctx)
	if err != nil {
		t.Fatalf("ReconcileHost: %v", err)
	}
	for _, hw := range hostRec.Workspaces {
		if hw.MuxRunning {
			t.Fatalf("expected MuxRunning=false before any terminal exists: %+v", hw)
		}
	}

	rec, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatalf("ReconcileWorkspace: %v", err)
	}
	if rec.StoreState != StoreOK || len(rec.Surfaces) != 3 || rec.Engine != nil {
		t.Fatalf("unexpected reconciled workspace: %+v", rec)
	}
	for _, s := range rec.Surfaces {
		//exhaustive:enforce
		switch s.Kind {
		case SurfaceWebview, SurfaceVSCode:
			if s.State != SurfaceReady {
				t.Errorf("surface %s (%s) state = %s, want ready", s.ID, s.Kind, s.State)
			}
		case SurfaceGUI:
			if s.State != SurfaceGUIUnavailable {
				t.Errorf("gui surface state = %s, want gui_unavailable", s.State)
			}
		case SurfaceTerminal:
			t.Errorf("unexpected terminal surface %s", s.ID)
		}
	}
}

func TestIntegration_AtomicCrossTabMoveExplicitCloseIsolationAndDaemonRestart(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	gridDir := t.TempDir()
	muxDir := newShortMuxDir(t)
	agentDir := t.TempDir()

	store1 := NewStore(gridDir)
	mux1 := NewMuxManager(muxDir, "")
	svc1 := NewService(store1, mux1, ServiceOptions{AgentStateDir: agentDir})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	host, wsA, _, err := svc1.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "grid-int-a",
		Name:        "Grid Integration A",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killHostDaemon(t, muxDir) })

	_, wsB, _, err := svc1.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: host.Rev,
		Slug:        "grid-int-b",
		Name:        "Grid Integration B",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create Tab A with terminal 1 + split terminal 2, Tab B with a webview, and a terminal in wsB.
	wsA, tabA, _, err := svc1.CreateTab(ctx, wsA.ID, CreateTabReq{
		ExpectedRev: wsA.Rev,
		Title:       "Tab A",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 60"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab A: %v", err)
	}
	sfcKeepA := DFSSurfaces(tabA.Layout)[0]

	wsA, sfcMove, _, err := svc1.AddSurface(ctx, wsA.ID, AddSurfaceReq{
		ExpectedRev: wsA.Rev,
		TabID:       tabA.ID,
		SplitDir:    "h",
		SplitAfter:  true,
		Surface: SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 60"}},
		},
	})
	if err != nil {
		t.Fatalf("AddSurface split: %v", err)
	}
	wsA, tabB, _, err := svc1.CreateTab(ctx, wsA.ID, CreateTabReq{
		ExpectedRev: wsA.Rev,
		Title:       "Tab B",
		Surface: &SurfaceSpec{
			Kind:    SurfaceWebview,
			Webview: &WebviewResource{URL: "https://example.com"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab B: %v", err)
	}
	wsB, tabWSB, _, err := svc1.CreateTab(ctx, wsB.ID, CreateTabReq{
		ExpectedRev: wsB.Rev,
		Title:       "Tab WSB",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 60"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab WSB: %v", err)
	}
	sfcWSB := DFSSurfaces(tabWSB.Layout)[0]

	// Capture live private terminal_id/incarnation and shell_pid before cross-tab move.
	recBefore, err := svc1.ReconcileWorkspace(ctx, wsA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recBefore.Engine == nil || !recBefore.Engine.Reachable || recBefore.Engine.PID <= 0 {
		t.Fatalf("expected live single host engine, got %+v", recBefore.Engine)
	}
	hostEnginePID := recBefore.Engine.PID

	beforeKeep := recBefore.Surfaces[sfcKeepA].Terminal
	beforeMove := recBefore.Surfaces[sfcMove.ID].Terminal
	if beforeKeep == nil || beforeKeep.ShellPID == nil || beforeMove == nil || beforeMove.State != TerminalLive || beforeMove.ShellPID == nil {
		t.Fatalf("expected live terminals with ShellPID before move, keep=%+v move=%+v", beforeKeep, beforeMove)
	}
	origTID := wsA.Resources[sfcMove.ResourceID].Terminal.TerminalID
	origInc := wsA.Resources[sfcMove.ResourceID].Terminal.LastIncarnation
	origMovePID := *beforeMove.ShellPID
	origKeepPID := *beforeKeep.ShellPID

	recWSB, err := svc1.ReconcileWorkspace(ctx, wsB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recWSB.Engine == nil || recWSB.Engine.PID != hostEnginePID {
		t.Fatalf("expected shared host gmuxd PID %d across workspaces, got %+v", hostEnginePID, recWSB.Engine)
	}
	origWSBPID := *recWSB.Surfaces[sfcWSB].Terminal.ShellPID
	preMoveRev := wsA.Rev

	// Atomic cross-tab move from Tab A -> Tab B: increments rev by 1, collapses Tab A split, zero PTY restart.
	wsA, _, err = svc1.MoveSurface(ctx, wsA.ID, MoveSurfaceReq{
		ExpectedRev: preMoveRev,
		SurfaceID:   sfcMove.ID,
		TargetTabID: tabB.ID,
	})
	if err != nil {
		t.Fatalf("MoveSurface: %v", err)
	}
	if wsA.Rev != preMoveRev+1 {
		t.Fatalf("rev = %d, want %d (single atomic write)", wsA.Rev, preMoveRev+1)
	}
	if wsA.Tabs[tabA.ID].Layout == nil || wsA.Tabs[tabA.ID].Layout.Type != LayoutStack {
		t.Fatalf("Tab A should collapse to single stack after move, got %+v", wsA.Tabs[tabA.ID].Layout)
	}

	// Simulate Go daemon restart: brand-new Store/MuxManager/Service on the same dirs!
	store2 := NewStore(gridDir)
	mux2 := NewMuxManager(muxDir, "")
	svc2 := NewService(store2, mux2, ServiceOptions{AgentStateDir: agentDir})

	recAfterRestart, err := svc2.ReconcileWorkspace(ctx, wsA.ID)
	if err != nil {
		t.Fatalf("ReconcileWorkspace after Go restart: %v", err)
	}
	afterTerm := recAfterRestart.Surfaces[sfcMove.ID].Terminal
	if afterTerm == nil || afterTerm.State != TerminalLive || afterTerm.ShellPID == nil {
		t.Fatalf("expected live terminal after Go restart, got %+v", afterTerm)
	}
	wsAReloaded, err := store2.ReadWorkspace(wsA.ID)
	if err != nil {
		t.Fatal(err)
	}
	reloadedTR := wsAReloaded.Resources[sfcMove.ResourceID].Terminal
	if reloadedTR.TerminalID != origTID || reloadedTR.LastIncarnation != origInc || *afterTerm.ShellPID != origMovePID {
		t.Fatalf("terminal restarted across move/Go-restart: before=(%d,%d,%d) after=(%d,%d,%d)",
			origTID, origInc, origMovePID, reloadedTR.TerminalID, reloadedTR.LastIncarnation, *afterTerm.ShellPID)
	}

	// Public ReconciledWorkspace JSON must contain zero private engine/terminal IDs.
	pubBytes, err := json.Marshal(recAfterRestart)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"mux_id", "muxId", "terminal_id", "terminalId", "last_incarnation", "incarnation"} {
		if strings.Contains(string(pubBytes), forbidden) {
			t.Fatalf("ReconciledWorkspace public JSON leaked %q: %s", forbidden, string(pubBytes))
		}
	}

	// Explicit CloseSurface closes ONLY sfcMove on gmuxd and records undo entry;
	// sibling sfcKeepA, wsB terminal sfcWSB, and host gmuxd PID remain alive!
	wsA, _, err = svc2.CloseSurface(ctx, wsA.ID, sfcMove.ID, CloseReq{
		ExpectedRev: wsA.Rev,
	})
	if err != nil {
		t.Fatalf("CloseSurface: %v", err)
	}
	closedList, err := svc2.ListClosed(ctx, wsA.ID)
	if err != nil || len(closedList) != 1 || closedList[0].Kind != ClosedSurface {
		t.Fatalf("expected 1 closed surface entry, got (%+v, %v)", closedList, err)
	}

	recAfterCloseA, err := svc2.ReconcileWorkspace(ctx, wsA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recAfterCloseA.Engine == nil || recAfterCloseA.Engine.PID != hostEnginePID || !recAfterCloseA.Engine.Reachable {
		t.Fatalf("host gmuxd drifted after CloseSurface: got %+v, want pid=%d", recAfterCloseA.Engine, hostEnginePID)
	}
	if keep := recAfterCloseA.Surfaces[sfcKeepA].Terminal; keep == nil || keep.State != TerminalLive || keep.ShellPID == nil || *keep.ShellPID != origKeepPID {
		t.Fatalf("sibling terminal sfcKeepA disturbed on CloseSurface: got %+v, want shell_pid=%d", keep, origKeepPID)
	}
	recAfterCloseB, err := svc2.ReconcileWorkspace(ctx, wsB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if other := recAfterCloseB.Surfaces[sfcWSB].Terminal; other == nil || other.State != TerminalLive || other.ShellPID == nil || *other.ShellPID != origWSBPID {
		t.Fatalf("sibling workspace terminal sfcWSB disturbed on CloseSurface: got %+v, want shell_pid=%d", other, origWSBPID)
	}

	c, err := mux2.DialExisting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	terms, err := c.ListTerminals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tm := range terms {
		if tm.Ref.TerminalID == origTID {
			t.Fatalf("closed terminal %d still present on host gmuxd", origTID)
		}
	}
}

func TestIntegration_GmuxdRestartManifestRestorableAndRespawn(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	store := NewStore(t.TempDir())
	muxDir := newShortMuxDir(t)
	muxMgr := NewMuxManager(muxDir, "")
	svc := NewService(store, muxMgr, ServiceOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Persistent (non-ephemeral) workspace -> host gmuxd always runs with manifest.json enabled.
	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "persist-ws",
		Name:        "Persistent Workspace",
		Ephemeral:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killHostDaemon(t, muxDir) })

	termCwd := t.TempDir()
	ws, tab, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "restorable-tab",
		Surface: &SurfaceSpec{
			Kind: SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{
				Cwd:  termCwd,
				Argv: []string{"/bin/sh", "-c", "sleep 60"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sfcID := DFSSurfaces(tab.Layout)[0]
	resID := ws.Surfaces[sfcID].ResourceID
	origTermID := ws.Resources[resID].Terminal.TerminalID
	origInc := ws.Resources[resID].Terminal.LastIncarnation

	// Wait briefly for gmuxd to flush manifest.json.
	manifestPath := filepath.Join(muxDir, "manifest.json")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(manifestPath); rerr == nil && strings.Contains(string(data), strconv.FormatUint(origTermID, 10)) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Kill gmuxd -> offline reconciliation reports daemon_unavailable + manifest metadata.
	killHostDaemon(t, muxDir)
	_ = os.Remove(filepath.Join(muxDir, "gmux.sock"))

	recOffline, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	offTerm := recOffline.Surfaces[sfcID].Terminal
	if offTerm == nil || offTerm.State != TerminalDaemonUnavailable || offTerm.ManifestCwd != termCwd {
		t.Fatalf("expected daemon_unavailable with manifest cwd %q, got %+v", termCwd, offTerm)
	}

	// Restart gmuxd on the same state dir -> loads manifest.json -> terminal is restorable (never auto-launched).
	c, err := muxMgr.EnsureRunning(ctx)
	if err != nil {
		t.Fatalf("restart gmuxd: %v", err)
	}
	_ = c.Close()

	recRestorable, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	restTerm := recRestorable.Surfaces[sfcID].Terminal
	if restTerm == nil || restTerm.State != TerminalRestorable || restTerm.Cwd != termCwd {
		t.Fatalf("expected restorable terminal with cwd %q, got %+v", termCwd, restTerm)
	}

	// Respawn preserves terminal_id, increments incarnation, and updates WorkspaceDoc atomically.
	wsAfter, respTerm, _, err := svc.RespawnResource(ctx, ws.ID, resID, RespawnResourceReq{
		ExpectedRev: ws.Rev,
	})
	if err != nil {
		t.Fatalf("RespawnResource: %v", err)
	}
	if respTerm.State != TerminalLive {
		t.Fatalf("expected TerminalLive on respawn, got %+v", respTerm)
	}
	if gotTR := wsAfter.Resources[resID].Terminal; gotTR.TerminalID != origTermID || gotTR.LastIncarnation != origInc+1 {
		t.Fatalf("WorkspaceDoc terminal = (%d, %d), want (%d, %d)", gotTR.TerminalID, gotTR.LastIncarnation, origTermID, origInc+1)
	}

	recLive, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := recLive.Surfaces[sfcID].Terminal; got == nil || got.State != TerminalLive {
		t.Fatalf("expected live after respawn, got %+v", got)
	}
}

func TestIntegration_CorruptJSONPreserved(t *testing.T) {
	store := NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	muxMgr := NewMuxManager(newShortMuxDir(t), "")
	svc := NewService(store, muxMgr, ServiceOptions{})
	ctx := context.Background()

	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{ExpectedRev: 0, Slug: "corrupt-ws", Name: "Corrupt"})
	if err != nil {
		t.Fatal(err)
	}
	dbPath := store.DBPath()
	bad := "{not-json"
	db, err := store.ensureOpen()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE workspaces SET doc_json = ? WHERE id = ?`, bad, ws.ID); err != nil {
		t.Fatal(err)
	}

	rec, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatalf("ReconcileWorkspace corrupt should return StoreCorrupt, got err=%v", err)
	}
	if rec.StoreState != StoreCorrupt || rec.Path != dbPath {
		t.Fatalf("expected StoreCorrupt for %s, got %+v", dbPath, rec)
	}
	var gotRaw string
	if err := db.QueryRow(`SELECT doc_json FROM workspaces WHERE id = ?`, ws.ID).Scan(&gotRaw); err != nil || gotRaw != bad {
		t.Fatalf("corrupt workspace row was altered: %q (err=%v)", gotRaw, err)
	}

	// ReconcileHost also surfaces corrupt workspace honestly without overwriting.
	hostRec, err := svc.ReconcileHost(ctx)
	if err != nil || len(hostRec.Workspaces) != 1 || hostRec.Workspaces[0].StoreState != StoreCorrupt {
		t.Fatalf("ReconcileHost = (%+v, %v)", hostRec, err)
	}

	// Ensure MutateWorkspace returns *CorruptError
	if _, _, _, merr := store.MutateWorkspace(ws.ID, 1, OpSpec{}, func(d *WorkspaceDoc) ([]byte, error) { return nil, nil }); merr == nil {
		t.Fatal("expected error on MutateWorkspace of corrupt row")
	} else {
		var ce *CorruptError
		if !errors.As(merr, &ce) {
			t.Fatalf("expected *CorruptError, got %T", merr)
		}
	}
	_ = json.Valid([]byte(bad))
}

func TestIntegration_ReopenClosedIdempotentAndResourceLabel(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	store := NewStore(t.TempDir())
	muxDir := newShortMuxDir(t)
	muxMgr := NewMuxManager(muxDir, "")
	svc := NewService(store, muxMgr, ServiceOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "reopen-ws",
		Name:        "Reopen",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { muxMgr.StopForTest() })

	ws, tab, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "t1",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ws, _, err = svc.CloseTab(ctx, ws.ID, tab.ID, CloseReq{ExpectedRev: ws.Rev})
	if err != nil {
		t.Fatal(err)
	}

	entries, err := svc.ListClosed(ctx, ws.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListClosed = (%+v, %v)", entries, err)
	}
	closedID := entries[0].ID

	reopenReq := ReopenClosedReq{ExpectedRev: ws.Rev, OpID: "reopen-1"}
	wsAfter, wasReplay, err := svc.ReopenClosed(ctx, ws.ID, closedID, reopenReq)
	if err != nil || wasReplay || len(wsAfter.TabOrder) != 1 {
		t.Fatalf("ReopenClosed = (replay=%v, tabs=%v, err=%v)", wasReplay, wsAfter.TabOrder, err)
	}

	// Verify gmuxd label matches persisted Resource.ID.
	reopenedTab := wsAfter.Tabs[wsAfter.TabOrder[0]]
	reopenedSfc := wsAfter.Surfaces[DFSSurfaces(reopenedTab.Layout)[0]]
	reopenedRes := wsAfter.Resources[reopenedSfc.ResourceID]
	rec, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotLabel := rec.Surfaces[reopenedSfc.ID].Terminal.Labels["resource"]; gotLabel != reopenedRes.ID {
		t.Fatalf("gmuxd resource label = %q, want %q", gotLabel, reopenedRes.ID)
	}

	// Idempotent retry after DeleteClosed replays cleanly without spawning a duplicate terminal.
	wsReplay, wasReplay2, err := svc.ReopenClosed(ctx, ws.ID, closedID, reopenReq)
	if err != nil || !wasReplay2 || wsReplay.Rev != wsAfter.Rev {
		t.Fatalf("ReopenClosed replay = (replay=%v, rev=%d, err=%v)", wasReplay2, wsReplay.Rev, err)
	}
	c, derr := muxMgr.DialExisting(ctx)
	if derr != nil {
		t.Fatal(derr)
	}
	defer c.Close()
	terms, lerr := c.ListTerminals(ctx)
	if lerr != nil || len(terms) != 1 {
		t.Fatalf("expected exactly 1 terminal after idempotent retry, got %d (err=%v)", len(terms), lerr)
	}

	// Reusing op_id with mismatched payload returns *IdempotencyConflictError.
	_, _, err = svc.ReopenClosed(ctx, ws.ID, closedID, ReopenClosedReq{
		ExpectedRev: ws.Rev,
		OpID:        "reopen-1",
		TargetTabID: tab.ID,
	})
	var icErr *IdempotencyConflictError
	if !errors.As(err, &icErr) {
		t.Fatalf("expected *IdempotencyConflictError, got %v", err)
	}
}

func TestIntegration_UpdateWorkspaceSlugCollisionAtomicity(t *testing.T) {
	store := NewStore(t.TempDir())
	svc := NewService(store, NewMuxManager(newShortMuxDir(t), ""), ServiceOptions{})
	ctx := context.Background()

	host, ws1, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{ExpectedRev: 0, Slug: "alpha", Name: "Alpha"})
	if err != nil {
		t.Fatal(err)
	}
	host, ws2, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{ExpectedRev: host.Rev, Slug: "beta", Name: "Beta"})
	if err != nil {
		t.Fatal(err)
	}

	// Attempt to rename beta -> alpha must fail with ErrDuplicateSlug and leave both files consistent.
	dupSlug := "alpha"
	if _, _, err := svc.UpdateWorkspace(ctx, ws2.ID, UpdateWorkspaceReq{
		ExpectedRev: ws2.Rev,
		Slug:        &dupSlug,
	}); !errors.Is(err, ErrDuplicateSlug) {
		t.Fatalf("expected ErrDuplicateSlug, got %v", err)
	}

	ws2Disk, err := store.ReadWorkspace(ws2.ID)
	if err != nil || ws2Disk.Slug != "beta" || ws2Disk.Rev != ws2.Rev {
		t.Fatalf("ws2 mutated on failed slug collision: %+v, err=%v", ws2Disk, err)
	}
	hostDisk, err := store.ReadHost()
	if err != nil || hostDisk.Workspaces[ws2.ID].Slug != "beta" || hostDisk.Rev != host.Rev {
		t.Fatalf("host.json diverged on failed slug collision: %+v, err=%v", hostDisk, err)
	}
	_ = ws1
}

func TestIntegration_CASRollbackClosesLeakedPTY(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	store := NewStore(t.TempDir())
	muxDir := newShortMuxDir(t)
	muxMgr := NewMuxManager(muxDir, "")
	svc := NewService(store, muxMgr, ServiceOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "rollback-ws",
		Name:        "Rollback",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { muxMgr.StopForTest() })

	// Create one initial terminal tab (rev=2).
	ws, tab, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "t1",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Stale expected_rev on CreateTab & AddSurface must roll back the spawned PTY on gmuxd.
	if _, _, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: 1, // stale!
		Title:       "leaked",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}},
		},
	}); err == nil {
		t.Fatal("expected RevConflictError on CreateTab")
	}

	if _, _, _, err := svc.AddSurface(ctx, ws.ID, AddSurfaceReq{
		ExpectedRev: 1, // stale!
		TabID:       tab.ID,
		Surface: SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}},
		},
	}); err == nil {
		t.Fatal("expected RevConflictError on AddSurface")
	}

	c, err := muxMgr.DialExisting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	terms, err := c.ListTerminals(ctx)
	if err != nil || len(terms) != 1 {
		t.Fatalf("expected exactly 1 terminal after CAS rollbacks, got %d (err=%v)", len(terms), err)
	}
}

func TestIntegration_MoveSurfaceSelfStackNoOpAndIndexZero(t *testing.T) {
	store := NewStore(t.TempDir())
	svc := NewService(store, NewMuxManager(newShortMuxDir(t), ""), ServiceOptions{})
	ctx := context.Background()

	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{ExpectedRev: 0, Slug: "stack-ws", Name: "Stack"})
	if err != nil {
		t.Fatal(err)
	}
	ws, tab, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "t1",
		Surface:     &SurfaceSpec{Kind: SurfaceWebview, Webview: &WebviewResource{URL: "/a"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sfcA := DFSSurfaces(tab.Layout)[0]

	// Moving sole surface back onto its own stack must succeed cleanly as a no-op.
	ws, _, err = svc.MoveSurface(ctx, ws.ID, MoveSurfaceReq{
		ExpectedRev:   ws.Rev,
		SurfaceID:     sfcA,
		TargetTabID:   tab.ID,
		TargetStackID: tab.FocusedStackID,
	})
	if err != nil {
		t.Fatalf("MoveSurface self-stack no-op failed: %v", err)
	}

	// AddSurface with Index: ptr(0) inserts at index 0 (front of stack).
	zero := 0
	ws, sfcB, _, err := svc.AddSurface(ctx, ws.ID, AddSurfaceReq{
		ExpectedRev: ws.Rev,
		TabID:       tab.ID,
		Index:       &zero,
		Surface:     SurfaceSpec{Kind: SurfaceWebview, Webview: &WebviewResource{URL: "/b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	gotOrder := DFSSurfaces(ws.Tabs[tab.ID].Layout)
	if len(gotOrder) != 2 || gotOrder[0] != sfcB.ID || gotOrder[1] != sfcA {
		t.Fatalf("expected [%s, %s] after Index=0 insert, got %v", sfcB.ID, sfcA, gotOrder)
	}
}

func TestIntegration_AtomicSplitOnMovePreservesLivePTY(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	store := NewStore(t.TempDir())
	muxDir := newShortMuxDir(t)
	muxMgr := NewMuxManager(muxDir, "")
	svc := NewService(store, muxMgr, ServiceOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, ws, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "split-move-ws",
		Name:        "Split Move",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killHostDaemon(t, muxDir) })

	ws, tabA, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "Tab A",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 60"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sfcTerm := DFSSurfaces(tabA.Layout)[0]
	resID := ws.Surfaces[sfcTerm].ResourceID
	origTID := ws.Resources[resID].Terminal.TerminalID
	origInc := ws.Resources[resID].Terminal.LastIncarnation

	ws, tabB, _, err := svc.CreateTab(ctx, ws.ID, CreateTabReq{
		ExpectedRev: ws.Rev,
		Title:       "Tab B",
		Surface: &SurfaceSpec{
			Kind:    SurfaceWebview,
			Webview: &WebviewResource{URL: "https://example.com"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stkB := tabB.FocusedStackID

	recBefore, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeTerm := recBefore.Surfaces[sfcTerm].Terminal
	if beforeTerm == nil || beforeTerm.State != TerminalLive || beforeTerm.ShellPID == nil {
		t.Fatalf("expected live terminal before split-move, got %+v", beforeTerm)
	}

	preRev := ws.Rev
	ws, _, err = svc.MoveSurface(ctx, ws.ID, MoveSurfaceReq{
		ExpectedRev:   preRev,
		OpID:          "split-move-1",
		SurfaceID:     sfcTerm,
		TargetTabID:   tabB.ID,
		TargetStackID: stkB,
		SplitDir:      "h",
		SplitAfter:    true,
		SplitRatio:    0.5,
	})
	if err != nil {
		t.Fatalf("MoveSurface split-on-move: %v", err)
	}
	if ws.Rev != preRev+1 {
		t.Fatalf("rev = %d, want %d", ws.Rev, preRev+1)
	}
	if ws.Tabs[tabA.ID].Layout != nil {
		t.Fatalf("Tab A should have nil layout after sole surface split-moved out, got %+v", ws.Tabs[tabA.ID].Layout)
	}
	if ws.Tabs[tabB.ID].Layout == nil || ws.Tabs[tabB.ID].Layout.Type != LayoutSplit {
		t.Fatalf("Tab B should be a split layout, got %+v", ws.Tabs[tabB.ID].Layout)
	}

	recAfter, err := svc.ReconcileWorkspace(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	afterTerm := recAfter.Surfaces[sfcTerm].Terminal
	if afterTerm == nil || afterTerm.State != TerminalLive || afterTerm.ShellPID == nil {
		t.Fatalf("expected live terminal after split-move, got %+v", afterTerm)
	}
	afterTR := ws.Resources[resID].Terminal
	if afterTR.TerminalID != origTID ||
		afterTR.LastIncarnation != origInc ||
		*afterTerm.ShellPID != *beforeTerm.ShellPID {
		t.Fatalf("terminal restarted on split-move: before=(%d,%d,%d) after=(%d,%d,%d)",
			origTID, origInc, *beforeTerm.ShellPID,
			afterTR.TerminalID, afterTR.LastIncarnation, *afterTerm.ShellPID)
	}
}

func TestIntegration_DeleteWorkspacePreservesHostGmuxdAndSiblingWorkspace(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}

	store := NewStore(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	muxDir := newShortMuxDir(t)
	muxMgr := NewMuxManager(muxDir, "")
	svc := NewService(store, muxMgr, ServiceOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	host, wsA, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: 0,
		Slug:        "del-ws-a",
		Name:        "Delete A",
		Ephemeral:   true,
		Protected:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { muxMgr.StopForTest() })

	wsA, tabA, _, err := svc.CreateTab(ctx, wsA.ID, CreateTabReq{
		ExpectedRev: wsA.Rev,
		Title:       "shell-a",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 60"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tidA := wsA.Resources[wsA.Surfaces[DFSSurfaces(tabA.Layout)[0]].ResourceID].Terminal.TerminalID

	host, wsB, _, err := svc.CreateWorkspace(ctx, CreateWorkspaceReq{
		ExpectedRev: host.Rev,
		Slug:        "del-ws-b",
		Name:        "Delete B",
		Ephemeral:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wsB, tabB, _, err := svc.CreateTab(ctx, wsB.ID, CreateTabReq{
		ExpectedRev: wsB.Rev,
		Title:       "shell-b",
		Surface: &SurfaceSpec{
			Kind:     SurfaceTerminal,
			Terminal: &TerminalSpawnSpec{Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 60"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sfcB := DFSSurfaces(tabB.Layout)[0]

	pidPath := filepath.Join(muxDir, "gmuxd.pid")
	pidBytes, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatalf("expected host gmuxd.pid: %v", err)
	}
	hostPID, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil || hostPID <= 0 || syscall.Kill(hostPID, 0) != nil {
		t.Fatalf("expected alive host gmuxd pid, got %q", string(pidBytes))
	}

	// Delete wsA: closes wsA's terminal while keeping host gmuxd and wsB's terminal alive!
	host, _, err = svc.DeleteWorkspace(ctx, wsA.ID, DeleteWorkspaceReq{
		ExpectedRev: host.Rev,
		Force:       true,
	})
	if err != nil {
		t.Fatalf("DeleteWorkspace(force=true) wsA: %v", err)
	}
	if syscall.Kill(hostPID, 0) != nil {
		t.Fatalf("host gmuxd pid %d must survive DeleteWorkspace", hostPID)
	}

	recB, err := svc.ReconcileWorkspace(ctx, wsB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recB.Engine == nil || recB.Engine.PID != hostPID || !recB.Engine.Reachable {
		t.Fatalf("host engine drifted after DeleteWorkspace: %+v", recB.Engine)
	}
	if got := recB.Surfaces[sfcB].Terminal; got == nil || got.State != TerminalLive {
		t.Fatalf("sibling workspace terminal should remain live, got %+v", got)
	}

	c, err := muxMgr.DialExisting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	terms, err := c.ListTerminals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tm := range terms {
		if tm.Ref.TerminalID == tidA {
			t.Fatalf("deleted workspace terminal %d still present on host gmuxd", tidA)
		}
	}
	_ = host
}
