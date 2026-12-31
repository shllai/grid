package gridpages_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridstore"
	"grid/internal/gridv2"
)

func requireGmuxd(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("gmuxd")
	if err != nil {
		t.Skipf("gmuxd binary not on PATH (%v); run via scripts/test-backend-race.sh", err)
	}
	return bin
}

func newDisposableMuxDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gp-mux-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newDisposableMuxManager(t *testing.T, muxDir, bin string) *gridstore.MuxManager {
	t.Helper()
	mgr := gridstore.NewMuxManager(muxDir, bin)
	mgr.SetSpawnMode(gridstore.MuxSpawnDirect)
	t.Cleanup(func() { _ = mgr.Stop() })
	return mgr
}

func waitForCaptureContains(t *testing.T, ctx context.Context, svc *gridpages.Service, tabID, needle string) string {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		capResp, err := svc.CaptureTerminal(ctx, gridpages.CaptureTerminalReq{
			TabID: tabID,
			Lines: 50,
		})
		if err == nil {
			last = capResp.Content
			if strings.Contains(last, needle) {
				return last
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in capture of %s; last capture:\n%s", needle, tabID, last)
	return ""
}

func TestService_ZeroTerminalWorkspaceSpawnsZeroGmuxd(t *testing.T) {
	ctx := context.Background()
	storeDir := t.TempDir()
	muxDir := newDisposableMuxDir(t)
	agentDir := t.TempDir()

	st := gridpages.NewStore(storeDir, gridpages.StoreOptions{DefaultName: "zero-mux"})
	muxMgr := newDisposableMuxManager(t, muxDir, "")
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{AgentStateDir: agentDir})
	defer func() { _ = svc.Close() }()

	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Docs",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/docs"},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage webview: %v", err)
	}
	t2, err := svc.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Plan",
			Plan:  &gridv2.PlanTabSpec{ProjectRef: "shllai:960a9fcf1722"},
		},
	})
	if err != nil {
		t.Fatalf("SplitTab plan: %v", err)
	}
	if _, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: t2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Settings", Settings: &gridv2.SettingsTabSpec{Section: "hosts"}},
	}); err != nil {
		t.Fatalf("CreateTab settings: %v", err)
	}

	if muxMgr.IsSocketPresent() {
		t.Fatal("gmuxd socket must NOT exist for zero-terminal workspace")
	}
	if entries, err := os.ReadDir(muxDir); err == nil && len(entries) != 0 {
		t.Fatalf("muxDir must remain empty for zero-terminal workspace, got %v", entries)
	}

	rec, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace: %v", err)
	}
	if rec.Engine == nil || rec.Engine.Status != gridv2.EngineNotStarted || rec.Engine.Reachable {
		t.Fatalf("expected engine not_started, got %+v", rec.Engine)
	}
	for _, rt := range rec.Tabs {
		if rt.State != gridv2.TabStateReady {
			t.Fatalf("non-terminal tab %s (%s) state = %s, want ready", rt.ID, rt.Kind, rt.State)
		}
	}
}

func TestService_MoveAndRestartRetainLiveSessionIDsAndAssociations(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	storeDir := t.TempDir()
	muxDir := newDisposableMuxDir(t)
	agentDir := t.TempDir()
	ps := &testPlanStore{}

	st := gridpages.NewStore(storeDir, gridpages.StoreOptions{
		DefaultName:        "aws-01",
		CanonicalOrigin:    "https://hk-aws-01.bat-ordinal.ts.net",
		DefaultCwd:         "/tmp",
		BindingCleaner:     ps,
		SchemaInitializers: []gridv2.SchemaInitializer{ps},
		PlanBindingsReader: ps,
	})
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{AgentStateDir: agentDir})

	// Create Page 1 with Operator terminal Tab A.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		OpID:        "op_gmux_p1",
		Title:       "Release",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "Operator",
			Role:      "operator",
			PlanKey:   "shllai:960a9fcf1722",
			PlanIssue: "SHL-204",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  "/tmp",
					Argv: []string{"/bin/sh"},
					Cols: 100,
					Rows: 30,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}
	ps.seedBindingAndLink(t, st, "shllai:960a9fcf1722", p1.Tab.ID, "SHL-204", p1.Tab.ID)

	// Create Page 2 with sibling terminal Tab B.
	p2, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: p1.Workspace.Rev,
		OpID:        "op_gmux_p2",
		Title:       "Logs",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Logs",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  "/tmp",
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 2: %v", err)
	}

	// Send marker command into Tab A and verify output.
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  "echo GRID_MOVE_SURVIVED_1",
	}); err != nil {
		t.Fatalf("SendTerminal before move: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, p1.Tab.ID, "GRID_MOVE_SURVIVED_1")

	recBefore, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace before move: %v", err)
	}
	gmuxPIDBefore := recBefore.Engine.PID
	shellPIDABefore := recBefore.Tabs[p1.Tab.ID].Terminal.ShellPID
	shellPIDBBefore := recBefore.Tabs[p2.Tab.ID].Terminal.ShellPID
	if gmuxPIDBefore <= 0 || shellPIDABefore <= 0 || shellPIDBBefore <= 0 {
		t.Fatalf("expected positive live PIDs: gmux=%d shellA=%d shellB=%d", gmuxPIDBefore, shellPIDABefore, shellPIDBBefore)
	}
	bindingABefore, _, err := st.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Move Tab A from Page 1 onto Page 2 via split_tab (same host).
	mv, err := svc.MoveTab(ctx, p1.Tab.ID, gridv2.MoveTabReq{
		ExpectedRev:  p2.Workspace.Rev,
		OpID:         "op_gmux_move_a",
		TargetHostID: p2.Workspace.HostID,
		Target: gridv2.TabMoveTarget{
			Mode:        gridv2.MoveSplitTab,
			TargetTabID: p2.Tab.ID,
			Dir:         gridv2.SplitHorizontal,
			Side:        gridv2.SplitBefore,
			Ratio:       floatPtr(0.5),
		},
	})
	if err != nil {
		t.Fatalf("MoveTab: %v", err)
	}
	if !mv.SourcePageRemoved || mv.Tab.ID != p1.Tab.ID || mv.TargetPageID != p2.Page.ID {
		t.Fatalf("unexpected move result: %+v", mv)
	}

	// Verify live PIDs, private binding, associations, and scrollback survived the move unchanged.
	recAfterMove, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace after move: %v", err)
	}
	if recAfterMove.Engine.PID != gmuxPIDBefore {
		t.Fatalf("gmuxd PID changed across move: %d -> %d", gmuxPIDBefore, recAfterMove.Engine.PID)
	}
	if recAfterMove.Tabs[p1.Tab.ID].Terminal.ShellPID != shellPIDABefore {
		t.Fatalf("Tab A shell PID changed across move: %d -> %d", shellPIDABefore, recAfterMove.Tabs[p1.Tab.ID].Terminal.ShellPID)
	}
	bindingAAfterMove, _, err := st.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil || bindingAAfterMove != bindingABefore {
		t.Fatalf("private terminal binding changed on move: %+v -> %+v (err=%v)", bindingABefore, bindingAAfterMove, err)
	}
	if recAfterMove.Workspace.PlanBindings[0].OperatorTabID != p1.Tab.ID {
		t.Fatalf("plan operator association lost on move: %+v", recAfterMove.Workspace.PlanBindings)
	}
	waitForCaptureContains(t, ctx, svc, p1.Tab.ID, "GRID_MOVE_SURVIVED_1")

	// Simulate normal gridd restart: close Store/Service (WITHOUT stopping gmuxd) and open fresh instances.
	if err := svc.Close(); err != nil {
		t.Fatalf("Close svc before restart: %v", err)
	}

	st2 := gridpages.NewStore(storeDir, gridpages.StoreOptions{
		BindingCleaner:     ps,
		PlanBindingsReader: ps,
	})
	muxMgr2 := gridstore.NewMuxManager(muxDir, bin)
	muxMgr2.SetSpawnMode(gridstore.MuxSpawnDirect)
	svc2 := gridpages.NewService(st2, muxMgr2, gridpages.ServiceOptions{AgentStateDir: agentDir})
	defer func() { _ = svc2.Close() }()

	recRestart, err := svc2.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace after restart: %v", err)
	}
	if recRestart.Workspace.HostID != p1.Workspace.HostID {
		t.Fatalf("host_id changed across restart: %s -> %s", p1.Workspace.HostID, recRestart.Workspace.HostID)
	}
	if recRestart.Engine.PID != gmuxPIDBefore || !recRestart.Engine.Reachable {
		t.Fatalf("gmuxd did not survive gridd restart: before=%d after=%+v", gmuxPIDBefore, recRestart.Engine)
	}
	if recRestart.Tabs[p1.Tab.ID].Terminal.ShellPID != shellPIDABefore ||
		recRestart.Tabs[p2.Tab.ID].Terminal.ShellPID != shellPIDBBefore {
		t.Fatalf("shell PIDs did not survive restart: A=%d(want %d) B=%d(want %d)",
			recRestart.Tabs[p1.Tab.ID].Terminal.ShellPID, shellPIDABefore,
			recRestart.Tabs[p2.Tab.ID].Terminal.ShellPID, shellPIDBBefore)
	}
	if recRestart.Workspace.PlanBindings[0].OperatorTabID != p1.Tab.ID {
		t.Fatalf("plan operator association did not survive restart: %+v", recRestart.Workspace.PlanBindings)
	}

	// Verify Tab A is still live and interactive after restart.
	if _, err := svc2.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  "echo GRID_RESTART_SURVIVED_2",
	}); err != nil {
		t.Fatalf("SendTerminal after restart: %v", err)
	}
	waitForCaptureContains(t, ctx, svc2, p1.Tab.ID, "GRID_RESTART_SURVIVED_2")
}

func TestService_ExplicitCloseActiveWorkGuardSiblingSurvivalAndRespawn(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	storeDir := t.TempDir()
	muxDir := newDisposableMuxDir(t)
	agentDir := t.TempDir()
	ps := &testPlanStore{}

	st := gridpages.NewStore(storeDir, gridpages.StoreOptions{
		DefaultName:        "aws-01",
		BindingCleaner:     ps,
		SchemaInitializers: []gridv2.SchemaInitializer{ps},
		PlanBindingsReader: ps,
	})
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{AgentStateDir: agentDir})
	defer func() { _ = svc.Close() }()

	// Page 1 with Terminal A + Sibling Terminal B; Page 2 with Terminal C.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "TabA",
			Terminal: &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tabB, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "TabB",
			Terminal: &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: tabB.Workspace.Rev,
		Title:       "SiblingPage",
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "TabC",
			Terminal: &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ps.seedBindingAndLink(t, st, "shllai:960a9fcf1722", p1.Tab.ID, "SHL-204", p1.Tab.ID)
	ps.seedBindingAndLink(t, st, "shllai:960a9fcf1722", p1.Tab.ID, "SHL-205", tabB.Tab.ID)

	rec0, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gmuxPID := rec0.Engine.PID
	shellPIDB := rec0.Tabs[tabB.Tab.ID].Terminal.ShellPID
	shellPIDC := rec0.Tabs[p2.Tab.ID].Terminal.ShellPID

	// Mark Tab A active via agent-state sidecar -> unconfirmed close MUST return 409 active_work_confirmation_required!
	bindingA, _, err := st.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, bindingA.TerminalID, bindingA.LastIncarnation, gridv2.AgentStateSidecar{
		State: "active",
	}); err != nil {
		t.Fatal(err)
	}

	_, err = svc.CloseTab(ctx, p1.Tab.ID, gridv2.CloseTabReq{
		ExpectedRev:       p2.Workspace.Rev,
		ConfirmActiveWork: false,
	})
	var awErr *gridpages.ActiveWorkConfirmationError
	if !errors.As(err, &awErr) || awErr.TabID != p1.Tab.ID {
		t.Fatalf("expected ActiveWorkConfirmationError for %s, got %v", p1.Tab.ID, err)
	}

	// Confirm close -> atomically cleans up Tab A's bindings, retires Tab A, kills ONLY Tab A's PTY.
	closedA, err := svc.CloseTab(ctx, p1.Tab.ID, gridv2.CloseTabReq{
		ExpectedRev:       p2.Workspace.Rev,
		OpID:              "op_close_tab_a",
		ConfirmActiveWork: true,
	})
	if err != nil {
		t.Fatalf("CloseTab confirmed: %v", err)
	}
	if len(closedA.BindingCleanup.ClearedOperatorPlanKeys) != 1 || closedA.BindingCleanup.DeletedIssueLinks != 1 {
		t.Fatalf("unexpected cleanup on CloseTab A: %+v", closedA.BindingCleanup)
	}

	// Verify Tab A's terminal is GONE in gmuxd, while siblings B, C and host gmuxd are still alive!
	client, err := muxMgr.DialExisting(ctx)
	if err != nil {
		t.Fatalf("DialExisting after CloseTab A: %v", err)
	}
	terms, err := client.ListTerminals(ctx)
	_ = client.Close()
	if err != nil {
		t.Fatalf("ListTerminals: %v", err)
	}
	if len(terms) != 2 {
		t.Fatalf("expected 2 surviving terminals (B and C), got %d", len(terms))
	}
	for _, tm := range terms {
		if tm.Ref.TerminalID == bindingA.TerminalID {
			t.Fatalf("closed terminal %d still alive in gmuxd!", bindingA.TerminalID)
		}
	}

	recAfterA, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recAfterA.Engine.PID != gmuxPID ||
		recAfterA.Tabs[tabB.Tab.ID].Terminal.ShellPID != shellPIDB ||
		recAfterA.Tabs[p2.Tab.ID].Terminal.ShellPID != shellPIDC {
		t.Fatalf("siblings or gmuxd disturbed by CloseTab A: engine=%+v B=%+v C=%+v",
			recAfterA.Engine, recAfterA.Tabs[tabB.Tab.ID].Terminal, recAfterA.Tabs[p2.Tab.ID].Terminal)
	}

	// Close Page 1 (containing Tab B) -> kills ONLY Tab B, clears Tab B's issue link, leaves Page 2's Tab C & gmuxd alive!
	closedP1, err := svc.ClosePage(ctx, p1.Page.ID, gridv2.ClosePageReq{
		ExpectedRev:       closedA.Workspace.Rev,
		OpID:              "op_close_page_1",
		ConfirmActiveWork: true,
	})
	if err != nil {
		t.Fatalf("ClosePage 1: %v", err)
	}
	if closedP1.ClosedPageID != p1.Page.ID || len(closedP1.ClosedTabIDs) != 1 || closedP1.ClosedTabIDs[0] != tabB.Tab.ID {
		t.Fatalf("unexpected ClosePage resp: %+v", closedP1)
	}
	if closedP1.BindingCleanup.DeletedIssueLinks != 1 {
		t.Fatalf("expected Tab B issue link deleted on ClosePage, got %+v", closedP1.BindingCleanup)
	}

	recAfterP1, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recAfterP1.Engine.PID != gmuxPID || recAfterP1.Tabs[p2.Tab.ID].Terminal.ShellPID != shellPIDC {
		t.Fatalf("sibling Page 2 terminal or gmuxd disturbed by ClosePage 1: engine=%+v C=%+v",
			recAfterP1.Engine, recAfterP1.Tabs[p2.Tab.ID].Terminal)
	}

	// Kill Tab C's PTY directly, then RespawnTab -> keeps exact same tab_<12> ID & placement!
	if _, err := svc.KillTerminal(ctx, gridpages.KillTerminalReq{
		TabID: p2.Tab.ID,
		Force: true,
	}); err != nil {
		t.Fatalf("KillTerminal C: %v", err)
	}
	rtDead, err := svc.ReconcileTab(ctx, p2.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rtDead.Terminal.State == gridv2.TerminalLive {
		t.Fatalf("expected killed Tab C not to be live, got %+v", rtDead.Terminal)
	}

	respawned, err := svc.RespawnTab(ctx, p2.Tab.ID, gridv2.RespawnTabReq{
		ExpectedRev: closedP1.Workspace.Rev,
		OpID:        "op_respawn_c",
		Cols:        132,
		Rows:        40,
	})
	if err != nil {
		t.Fatalf("RespawnTab C: %v", err)
	}
	if respawned.Tab.ID != p2.Tab.ID || respawned.Page.ID != p2.Page.ID {
		t.Fatalf("RespawnTab changed ID or page: %+v", respawned)
	}
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p2.Tab.ID,
		Text:  "echo RESPAWNED_OK",
	}); err != nil {
		t.Fatalf("SendTerminal after respawn: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, p2.Tab.ID, "RESPAWNED_OK")
}

func TestService_TwoPhaseCreateRollbackCleansUpOrphanedPTY(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Seed a store with a fixed IDGenerator that will exhaust collisions on the 2nd tab!
	const (
		hostID = "host_y8m4k2qx7n3p"
		pg1    = "pg_3mx8k4qp9w2d"
		tab1   = "tab_7kf3m9x2qp4d"
	)
	var step int
	gen := func(kind gridv2.PublicIDKind) (string, error) {
		switch kind {
		case gridv2.PublicIDHost:
			return hostID, nil
		case gridv2.PublicIDPage:
			return pg1, nil
		case gridv2.PublicIDTab:
			step++
			// First tab gets tab1; every subsequent call collides on tab1 -> exhaustion!
			return tab1, nil
		}
		return "", errors.New("unexpected kind")
	}

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		IDGenerator:              gen,
		MaxIDReservationAttempts: 2,
	})
	muxDir := newDisposableMuxDir(t)
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{AgentStateDir: t.TempDir()})
	defer func() { _ = svc.Close() }()

	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "First",
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "First",
			Terminal: &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}}},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}

	// Second terminal creation passes preflight, spawns a PTY, then fails commit due to ID exhaustion -> PTY MUST be cleaned up!
	_, err = svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabTerminal,
			Title:    "ShouldRollback",
			Terminal: &gridv2.TerminalTabSpec{Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp", Argv: []string{"/bin/sh"}}},
		},
	})
	if !errors.Is(err, gridv2.ErrIDReservationExhausted) {
		t.Fatalf("expected ErrIDReservationExhausted, got %v", err)
	}

	client, err := muxMgr.DialExisting(ctx)
	if err != nil {
		t.Fatalf("DialExisting: %v", err)
	}
	defer func() { _ = client.Close() }()
	terms, err := client.ListTerminals(ctx)
	if err != nil {
		t.Fatalf("ListTerminals: %v", err)
	}
	if len(terms) != 1 {
		t.Fatalf("orphaned PTY leaked on two-phase commit failure! gmuxd has %d terminals, want 1", len(terms))
	}
}
