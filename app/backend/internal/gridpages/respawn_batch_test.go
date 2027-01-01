package gridpages_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func killGmuxdSIGKILL(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		t.Fatalf("invalid gmuxd pid %d", pid)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("SIGKILL gmuxd pid %d: %v", pid, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for gmuxd pid %d to exit after SIGKILL", pid)
}

func TestService_GmuxLossReconcileMetadataBatchRespawnAndIdempotency(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	root := evalTempDir(t)
	dirA := filepath.Join(root, "repo-alpha")
	dirB := filepath.Join(root, "repo-beta")
	dirC := filepath.Join(root, "repo-gamma")
	for _, d := range []string{dirA, dirB, dirC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	storeDir := t.TempDir()
	muxDir := newDisposableMuxDir(t)
	agentDir := t.TempDir()
	ps := &testPlanStore{}

	st := gridpages.NewStore(storeDir, gridpages.StoreOptions{
		DefaultName:        "restore-host",
		CanonicalOrigin:    "https://restore-host.example.ts.net",
		DefaultCwd:         root,
		BindingCleaner:     ps,
		SchemaInitializers: []gridv2.SchemaInitializer{ps},
		PlanBindingsReader: ps,
	})
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: agentDir,
		CanResumeCLI: func(cli string) bool {
			return cli == "claude" || cli == "codex"
		},
	})
	defer func() { _ = svc.Close() }()

	// Page 1: split with Tab A (dirA, Operator), Tab B (dirB), plus non-terminal Webview Tab W.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Main",
		Tab: gridv2.NewTabSpec{
			Kind:      gridv2.TabTerminal,
			Title:     "Operator",
			Role:      "operator",
			PlanKey:   "shllai:cfa2cbd44d6b",
			PlanIssue: "SHL-247",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  dirA,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}
	tabB, err := svc.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "WorkerB",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  dirB,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("SplitTab B: %v", err)
	}
	tabW, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tabB.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/docs"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab W: %v", err)
	}

	// Page 2: Tab C (dirC).
	p2, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: tabW.Workspace.Rev,
		Title:       "Ops",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "WorkerC",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  dirC,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage 2: %v", err)
	}

	// Bind Host Operator and Plan Operator + issue link to Tab A.
	hostOp, err := svc.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   p2.Workspace.Rev,
		OperatorTabID: p1.Tab.ID,
	})
	if err != nil {
		t.Fatalf("SetHostOperator: %v", err)
	}
	ps.seedBindingAndLink(t, st, "shllai:cfa2cbd44d6b", p1.Tab.ID, "SHL-247", p1.Tab.ID)

	// Seed agent-state sidecars: Tab A (claude, resumable), Tab B (codex, resumable), Tab C (copilot, non-resumable).
	bindA, _, err := st.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	bindB, _, err := st.ReadTabTerminalBinding(ctx, tabB.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	bindC, _, err := st.ReadTabTerminalBinding(ctx, p2.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, bindA.TerminalID, bindA.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "claude:sess-alpha",
	}); err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, bindB.TerminalID, bindB.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "waiting",
		AgentSession: "codex:sess-beta",
	}); err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, bindC.TerminalID, bindC.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "copilot:sess-gamma",
	}); err != nil {
		t.Fatal(err)
	}

	// While live: lost_terminal_count == 0, restorable == false, last_cwd populated, resumable_agent nil.
	recLive, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace live: %v", err)
	}
	if recLive.LostTerminalCount != 0 {
		t.Fatalf("live LostTerminalCount = %d, want 0", recLive.LostTerminalCount)
	}
	for _, tc := range []struct {
		id  string
		cwd string
	}{
		{p1.Tab.ID, dirA},
		{tabB.Tab.ID, dirB},
		{p2.Tab.ID, dirC},
	} {
		term := recLive.Tabs[tc.id].Terminal
		if term == nil || term.Restorable || term.LastCwd != tc.cwd || term.ResumableAgent != nil {
			t.Fatalf("live terminal %s unexpected: %+v", tc.id, term)
		}
	}

	// Simulate sudden gmuxd death via SIGKILL!
	killGmuxdSIGKILL(t, recLive.Engine.PID)

	// Reconcile after SIGKILL: engine lost, lost_terminal_count == 3, restorable + last_cwd + resumable_agent populated.
	recLost, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace after SIGKILL: %v", err)
	}
	if recLost.Engine == nil || recLost.Engine.Reachable || recLost.Engine.Status != gridv2.EngineLost {
		t.Fatalf("expected EngineLost after SIGKILL, got %+v", recLost.Engine)
	}
	if recLost.LostTerminalCount != 3 {
		t.Fatalf("LostTerminalCount after SIGKILL = %d, want 3", recLost.LostTerminalCount)
	}

	termA := recLost.Tabs[p1.Tab.ID].Terminal
	if termA == nil || !termA.Restorable || termA.LastCwd != dirA {
		t.Fatalf("lost Tab A unexpected: %+v", termA)
	}
	if termA.ResumableAgent == nil || termA.ResumableAgent.Agent != "claude" ||
		termA.ResumableAgent.SessionID != "sess-alpha" || termA.ResumableAgent.SessionRef != "claude:sess-alpha" {
		t.Fatalf("lost Tab A ResumableAgent = %+v, want claude:sess-alpha", termA.ResumableAgent)
	}

	termB := recLost.Tabs[tabB.Tab.ID].Terminal
	if termB == nil || !termB.Restorable || termB.LastCwd != dirB {
		t.Fatalf("lost Tab B unexpected: %+v", termB)
	}
	if termB.ResumableAgent == nil || termB.ResumableAgent.Agent != "codex" ||
		termB.ResumableAgent.SessionID != "sess-beta" || termB.ResumableAgent.SessionRef != "codex:sess-beta" {
		t.Fatalf("lost Tab B ResumableAgent = %+v, want codex:sess-beta", termB.ResumableAgent)
	}

	termC := recLost.Tabs[p2.Tab.ID].Terminal
	if termC == nil || !termC.Restorable || termC.LastCwd != dirC {
		t.Fatalf("lost Tab C unexpected: %+v", termC)
	}
	if termC.ResumableAgent != nil {
		t.Fatalf("non-resumable CLI copilot must have nil ResumableAgent, got %+v", termC.ResumableAgent)
	}

	// Batch respawn all 3 terminals (resume_agents: false).
	batchReq := gridv2.RespawnTabsBatchReq{
		ExpectedRev:  hostOp.Workspace.Rev,
		OpID:         "op_batch_restore_all",
		TabIDs:       []string{p1.Tab.ID, tabB.Tab.ID, p2.Tab.ID},
		ResumeAgents: false,
	}
	batchResp, err := svc.RespawnTabsBatch(ctx, batchReq)
	if err != nil {
		t.Fatalf("RespawnTabsBatch: %v", err)
	}
	if batchResp.IdempotentReplay {
		t.Fatal("first RespawnTabsBatch must not be an idempotent replay")
	}
	if batchResp.Workspace.Rev != hostOp.Workspace.Rev+1 {
		t.Fatalf("Workspace.Rev = %d, want %d", batchResp.Workspace.Rev, hostOp.Workspace.Rev+1)
	}
	if len(batchResp.Results) != 3 {
		t.Fatalf("len(Results) = %d, want 3", len(batchResp.Results))
	}
	for i, want := range []struct {
		id  string
		cwd string
	}{
		{p1.Tab.ID, dirA},
		{tabB.Tab.ID, dirB},
		{p2.Tab.ID, dirC},
	} {
		r := batchResp.Results[i]
		if r.TabID != want.id || r.Status != gridv2.BatchRespawnRespawned || r.Cwd != want.cwd || r.ResumedAgent != nil {
			t.Fatalf("Results[%d] = %+v, want respawned %s cwd=%s", i, r, want.id, want.cwd)
		}
	}

	// Verify IDs, Page/Pane layout, Host Operator, Plan Operator, and live cwds are all preserved!
	if batchResp.Workspace.HostOperatorTabID != p1.Tab.ID {
		t.Fatalf("HostOperatorTabID = %q, want %q", batchResp.Workspace.HostOperatorTabID, p1.Tab.ID)
	}
	if len(batchResp.Workspace.PlanBindings) != 1 || batchResp.Workspace.PlanBindings[0].OperatorTabID != p1.Tab.ID {
		t.Fatalf("PlanBindings operator lost: %+v", batchResp.Workspace.PlanBindings)
	}
	if batchResp.Workspace.Pages[p1.Page.ID].Layout.Type != gridv2.LayoutSplit {
		t.Fatalf("Page 1 split layout lost: %+v", batchResp.Workspace.Pages[p1.Page.ID].Layout)
	}

	recRestored, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace restored: %v", err)
	}
	if recRestored.LostTerminalCount != 0 {
		t.Fatalf("restored LostTerminalCount = %d, want 0", recRestored.LostTerminalCount)
	}
	pidA := recRestored.Tabs[p1.Tab.ID].Terminal.ShellPID
	pidB := recRestored.Tabs[tabB.Tab.ID].Terminal.ShellPID
	pidC := recRestored.Tabs[p2.Tab.ID].Terminal.ShellPID
	if pidA <= 0 || pidB <= 0 || pidC <= 0 {
		t.Fatalf("expected positive live shell PIDs after batch respawn: A=%d B=%d C=%d", pidA, pidB, pidC)
	}

	assertShellPwd(t, ctx, svc, p1.Tab.ID, "RESTORE_A", dirA)
	assertShellPwd(t, ctx, svc, tabB.Tab.ID, "RESTORE_B", dirB)
	assertShellPwd(t, ctx, svc, p2.Tab.ID, "RESTORE_C", dirC)

	// Idempotent op_id replay MUST return exact receipt without bumping rev or respawning again.
	replayResp, err := svc.RespawnTabsBatch(ctx, batchReq)
	if err != nil {
		t.Fatalf("RespawnTabsBatch replay: %v", err)
	}
	if !replayResp.IdempotentReplay {
		t.Fatal("expected IdempotentReplay == true on replay")
	}
	if replayResp.Workspace.Rev != batchResp.Workspace.Rev || len(replayResp.Results) != 3 {
		t.Fatalf("unexpected replay response: %+v", replayResp)
	}
	recAfterReplay, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recAfterReplay.Tabs[p1.Tab.ID].Terminal.ShellPID != pidA ||
		recAfterReplay.Tabs[tabB.Tab.ID].Terminal.ShellPID != pidB ||
		recAfterReplay.Tabs[p2.Tab.ID].Terminal.ShellPID != pidC {
		t.Fatalf("idempotent replay disturbed live shell PIDs!")
	}

	// Reusing the same op_id with a different payload MUST fail with IdempotencyConflictError.
	conflictReq := batchReq
	conflictReq.ResumeAgents = true
	_, err = svc.RespawnTabsBatch(ctx, conflictReq)
	var idemErr *gridpages.IdempotencyConflictError
	if !errors.As(err, &idemErr) {
		t.Fatalf("expected IdempotencyConflictError, got %v", err)
	}
}

func TestService_RespawnTabsBatchPartialFailuresSkipsCASAndNoCommandReplay(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	root := evalTempDir(t)
	markerFile := filepath.Join(root, "must-never-be-replayed.txt")

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "partial-host",
		DefaultCwd:  root,
	})
	muxMgr := newDisposableMuxManager(t, newDisposableMuxDir(t), bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{AgentStateDir: t.TempDir()})
	defer func() { _ = svc.Close() }()

	// Live terminal.
	pLive, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Live",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Live",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: root, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Terminal with a one-shot non-shell command (creates marker once, exits immediately).
	// Batch restore MUST NOT replay that non-shell command!
	tabDead1, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: pLive.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pLive.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "OneShot",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  root,
					Argv: []string{"/bin/sh", "-c", "touch " + markerFile + "; exit 0"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Second terminal we will kill.
	tabDead2, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tabDead1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pLive.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Dead2",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: root, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Non-terminal webview tab.
	tabWeb, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tabDead2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pLive.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Web",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Retired tab (create then close).
	tabToRetire, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tabWeb.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: pLive.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Gone",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/gone"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	closedRet, err := svc.CloseTab(ctx, tabToRetire.Tab.ID, gridv2.CloseTabReq{
		ExpectedRev: tabToRetire.Workspace.Rev,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for Dead1's one-shot command to finish & exit, then delete markerFile.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rt, err := svc.ReconcileTab(ctx, tabDead1.Tab.ID)
		if err == nil && rt.Terminal != nil && rt.Terminal.State == gridv2.TerminalExited {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = os.Remove(markerFile)

	// Kill Dead2's PTY.
	if _, err := svc.KillTerminal(ctx, gridpages.KillTerminalReq{
		TabID:             tabDead2.Tab.ID,
		ConfirmActiveWork: true,
	}); err != nil {
		t.Fatalf("KillTerminal Dead2: %v", err)
	}

	recBefore, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	livePIDBefore := recBefore.Tabs[pLive.Tab.ID].Terminal.ShellPID
	if recBefore.LostTerminalCount != 2 {
		t.Fatalf("LostTerminalCount = %d, want 2", recBefore.LostTerminalCount)
	}

	// CAS conflict must fail cleanly without spawning anything.
	_, err = svc.RespawnTabsBatch(ctx, gridv2.RespawnTabsBatchReq{
		ExpectedRev: closedRet.Workspace.Rev - 1,
		TabIDs:      []string{tabDead1.Tab.ID},
	})
	var revErr *gridpages.RevConflictError
	if !errors.As(err, &revErr) {
		t.Fatalf("expected RevConflictError on stale expected_rev, got %v", err)
	}

	// Partial batch with live, dead1, web, retired, unknown, duplicate dead1, dead2.
	unknownID := "tab_222222222222"
	resp, err := svc.RespawnTabsBatch(ctx, gridv2.RespawnTabsBatchReq{
		ExpectedRev: closedRet.Workspace.Rev,
		OpID:        "op_partial_batch",
		TabIDs: []string{
			pLive.Tab.ID,
			tabDead1.Tab.ID,
			tabWeb.Tab.ID,
			tabToRetire.Tab.ID,
			unknownID,
			tabDead1.Tab.ID,
			tabDead2.Tab.ID,
		},
	})
	if err != nil {
		t.Fatalf("RespawnTabsBatch partial: %v", err)
	}
	if len(resp.Results) != 7 {
		t.Fatalf("len(Results) = %d, want 7", len(resp.Results))
	}

	check := func(idx int, wantID string, wantStatus gridv2.BatchRespawnStatus, substr string) {
		t.Helper()
		r := resp.Results[idx]
		if r.TabID != wantID || r.Status != wantStatus {
			t.Fatalf("Results[%d] = %+v, want (%s, %s)", idx, r, wantID, wantStatus)
		}
		if substr != "" && !strings.Contains(r.Reason+r.Error, substr) {
			t.Fatalf("Results[%d] detail (%q / %q) missing %q", idx, r.Reason, r.Error, substr)
		}
	}
	check(0, pLive.Tab.ID, gridv2.BatchRespawnSkipped, "already live")
	check(1, tabDead1.Tab.ID, gridv2.BatchRespawnRespawned, "")
	check(2, tabWeb.Tab.ID, gridv2.BatchRespawnSkipped, "non-terminal")
	check(3, tabToRetire.Tab.ID, gridv2.BatchRespawnError, "retired")
	check(4, unknownID, gridv2.BatchRespawnError, "not found")
	check(5, tabDead1.Tab.ID, gridv2.BatchRespawnSkipped, "duplicate")
	check(6, tabDead2.Tab.ID, gridv2.BatchRespawnRespawned, "")

	// Live tab was untouched; Dead1 and Dead2 are both live; one-shot command was NEVER replayed!
	recAfter, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recAfter.LostTerminalCount != 0 {
		t.Fatalf("LostTerminalCount after partial batch = %d, want 0", recAfter.LostTerminalCount)
	}
	if recAfter.Tabs[pLive.Tab.ID].Terminal.ShellPID != livePIDBefore {
		t.Fatalf("live tab shell PID changed: %d -> %d", livePIDBefore, recAfter.Tabs[pLive.Tab.ID].Terminal.ShellPID)
	}
	// Send a command to Dead1 to verify it's a fresh interactive shell, and verify markerFile was NOT recreated.
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: tabDead1.Tab.ID,
		Text:  "echo DEAD1_FRESH_SHELL",
	}); err != nil {
		t.Fatalf("SendTerminal Dead1: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, tabDead1.Tab.ID, "DEAD1_FRESH_SHELL")
	if _, statErr := os.Stat(markerFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("non-shell Spawn.Argv was unexpectedly replayed! marker file stat err = %v", statErr)
	}
}

func TestService_RespawnTabsBatchResumeAgentsWithoutAutoSendAndFreshGmuxCollisionClear(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	root := evalTempDir(t)
	fakeBinDir := filepath.Join(root, "fakebin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gigArgsLog := filepath.Join(root, "gig-args.log")
	gigScript := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + gigArgsLog + "\n" +
		"echo GIG_RESUMED_AT_COMPOSER\n" +
		"exit 0\n"
	fakeGigPath := filepath.Join(fakeBinDir, "gig")
	if err := os.WriteFile(fakeGigPath, []byte(gigScript), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	envWithFakeGig := map[string]string{
		"PATH":  fakeBinDir + ":" + origPath,
		"SHELL": "/bin/sh",
	}

	storeDir := t.TempDir()
	muxDir := newDisposableMuxDir(t)
	agentDir := t.TempDir()

	st := gridpages.NewStore(storeDir, gridpages.StoreOptions{
		DefaultName: "resume-host",
		DefaultCwd:  root,
	})
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: agentDir,
		CanResumeCLI:  func(cli string) bool { return cli == "claude" },
		LookPath: func(file string) (string, error) {
			if file == "gig" {
				return fakeGigPath, nil
			}
			return exec.LookPath(file)
		},
	})
	defer func() { _ = svc.Close() }()

	// Create 3 terminals: Tab 1 (resumable claude), Tab 2 (non-resumable copilot), Tab 3 (unselected to verify terminal_id collision clear).
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Agents",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "ClaudeTab",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  root,
					Argv: []string{"/bin/sh"},
					Env:  envWithFakeGig,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tab2, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "CopilotTab",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  root,
					Argv: []string{"/bin/sh"},
					Env:  envWithFakeGig,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tab3, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tab2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "UnselectedTab",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  root,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	b1, _, err := st.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	b2, _, err := st.ReadTabTerminalBinding(ctx, tab2.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, b1.TerminalID, b1.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "claude:sess-resume-42",
	}); err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, b2.TerminalID, b2.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "copilot:sess-no-resume",
	}); err != nil {
		t.Fatal(err)
	}

	recLive, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// SIGKILL gmuxd AND wipe manifest.json to simulate a full host reboot where fresh gmuxd restarts terminal IDs from 1!
	killGmuxdSIGKILL(t, recLive.Engine.PID)
	_ = os.Remove(filepath.Join(muxDir, "manifest.json"))

	// Restore ONLY Tab 2 and Tab 1 (leaving Tab 3 unselected, even though fresh gmuxd reuses terminal_id 1 & 2!).
	resp, err := svc.RespawnTabsBatch(ctx, gridv2.RespawnTabsBatchReq{
		ExpectedRev:  tab3.Workspace.Rev,
		OpID:         "op_resume_batch_1",
		TabIDs:       []string{tab2.Tab.ID, p1.Tab.ID},
		ResumeAgents: true,
	})
	if err != nil {
		t.Fatalf("RespawnTabsBatch resume: %v", err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("len(Results) = %d, want 2", len(resp.Results))
	}

	// Tab 2 (copilot): respawned as fresh shell with resume_skipped.
	if resp.Results[0].TabID != tab2.Tab.ID || resp.Results[0].Status != gridv2.BatchRespawnRespawned ||
		resp.Results[0].ResumedAgent != nil || !strings.Contains(resp.Results[0].ResumeSkipped, "copilot") {
		t.Fatalf("Tab 2 result unexpected: %+v", resp.Results[0])
	}

	// Tab 1 (claude): respawned via gig start session --resume claude:sess-resume-42 -- (NO prompt).
	if resp.Results[1].TabID != p1.Tab.ID || resp.Results[1].Status != gridv2.BatchRespawnRespawned ||
		resp.Results[1].ResumedAgent == nil || resp.Results[1].ResumedAgent.SessionRef != "claude:sess-resume-42" {
		t.Fatalf("Tab 1 result unexpected: %+v", resp.Results[1])
	}

	// Wait for fake gig to write its exact argv log.
	deadline := time.Now().Add(8 * time.Second)
	var rawArgs []byte
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(gigArgsLog); rerr == nil && len(data) > 0 {
			rawArgs = data
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(rawArgs) == 0 {
		t.Fatal("fake gig was not invoked during resume_agents=true batch respawn")
	}
	gotArgs := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
	wantArgs := []string{"start", "session", "--resume", "claude:sess-resume-42", "--"}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("gig argv = %q, want exact idle-at-composer %q (no prompt auto-send!)", gotArgs, wantArgs)
	}

	// Verify Tab 1 fell back to an interactive shell after fake gig exited.
	waitForCaptureContains(t, ctx, svc, p1.Tab.ID, "GIG_RESUMED_AT_COMPOSER")
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  "echo SHELL_FALLBACK_ALIVE",
	}); err != nil {
		t.Fatalf("SendTerminal after gig exit: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, p1.Tab.ID, "SHELL_FALLBACK_ALIVE")

	// Verify unselected Tab 3 stayed restorable (and was NOT falsely attached to Tab 1/2's reused terminal_id!).
	recAfter, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if recAfter.LostTerminalCount != 1 {
		t.Fatalf("LostTerminalCount = %d, want 1 (unselected Tab 3)", recAfter.LostTerminalCount)
	}
	if !recAfter.Tabs[tab3.Tab.ID].Terminal.Restorable {
		t.Fatalf("unselected Tab 3 should remain restorable, got %+v", recAfter.Tabs[tab3.Tab.ID].Terminal)
	}
	if recAfter.Tabs[p1.Tab.ID].Terminal.Restorable || recAfter.Tabs[tab2.Tab.ID].Terminal.Restorable {
		t.Fatalf("restored tabs should no longer be restorable: T1=%+v T2=%+v",
			recAfter.Tabs[p1.Tab.ID].Terminal, recAfter.Tabs[tab2.Tab.ID].Terminal)
	}
}

func TestService_RespawnTabsBatchMissingGigDegradesToFreshShell(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	root := evalTempDir(t)
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "nogig-host",
		DefaultCwd:  root,
	})
	muxMgr := newDisposableMuxManager(t, newDisposableMuxDir(t), bin)
	agentDir := t.TempDir()
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: agentDir,
		CanResumeCLI:  func(cli string) bool { return cli == "claude" },
		LookPath:      func(string) (string, error) { return "", exec.ErrNotFound },
	})
	defer func() { _ = svc.Close() }()

	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Shell",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: root, Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	b1, _, err := st.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := gridpages.WriteAgentState(agentDir, b1.TerminalID, b1.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "claude:sess-missing-gig",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.KillTerminal(ctx, gridpages.KillTerminalReq{
		TabID:             p1.Tab.ID,
		ConfirmActiveWork: true,
	}); err != nil {
		t.Fatal(err)
	}
	// Re-seed agent-state because KillTerminal removes it (simulates reboot where sidecar survives).
	if err := gridpages.WriteAgentState(agentDir, b1.TerminalID, b1.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "idle",
		AgentSession: "claude:sess-missing-gig",
	}); err != nil {
		t.Fatal(err)
	}

	resp, err := svc.RespawnTabsBatch(ctx, gridv2.RespawnTabsBatchReq{
		ExpectedRev:  p1.Workspace.Rev,
		TabIDs:       []string{p1.Tab.ID},
		ResumeAgents: true,
	})
	if err != nil {
		t.Fatalf("RespawnTabsBatch without gig: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].Status != gridv2.BatchRespawnRespawned ||
		resp.Results[0].ResumedAgent != nil || !strings.Contains(resp.Results[0].ResumeSkipped, "gig not found") {
		t.Fatalf("unexpected result when gig missing: %+v", resp.Results)
	}
}
