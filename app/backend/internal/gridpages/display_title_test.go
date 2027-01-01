package gridpages_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func waitForReconciledTabTitle(t *testing.T, ctx context.Context, svc *gridpages.Service, tabID, want string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		rt, err := svc.ReconcileTab(ctx, tabID)
		if err == nil {
			last = rt.Title
			if last == want {
				return
			}
		}
		time.Sleep(60 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for reconciled title of %s to become %q (last=%q)", tabID, want, last)
}

func TestStore_AutomaticVsManualTitlesAndRestartPersistence(t *testing.T) {
	ctx := context.Background()
	storeDir := t.TempDir()

	st := gridpages.NewStore(storeDir, gridpages.StoreOptions{DefaultName: "dev-host"})
	ws0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}

	// 1. Untitled terminal CreatePage stores empty titles (automatic).
	p1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Tab: gridv2.NewTabSpec{
			Kind: gridv2.TabTerminal,
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/home/ubuntu/code/alpha"},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage automatic: %v", err)
	}
	if p1.Page.Title != "" || p1.Tab.Title != "" {
		t.Fatalf("expected automatic empty titles, got page=%q tab=%q", p1.Page.Title, p1.Tab.Title)
	}

	// 2. Untitled SplitTab stores empty tab title; explicit non-terminal and explicit terminal titles preserved.
	sp1, err := st.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Tab: gridv2.NewTabSpec{
			Kind: gridv2.TabTerminal,
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/home/ubuntu/code/beta"},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("SplitTab automatic: %v", err)
	}
	if sp1.Tab.Title != "" {
		t.Fatalf("SplitTab automatic stored title = %q, want empty", sp1.Tab.Title)
	}

	// Focused pane is sp1 -> automatic Page resolves to "beta".
	if got := gridv2.ResolvePageDisplayTitle(sp1.Page, sp1.Workspace, nil); got != "beta" {
		t.Fatalf("auto page title with right split focused = %q, want beta", got)
	}

	// Focus left pane (p1.Tab.ID) -> automatic Page resolves to "alpha".
	selLeft, err := st.Select(ctx, gridv2.SelectReq{
		ExpectedRev: sp1.Workspace.Rev,
		TabID:       p1.Tab.ID,
	})
	if err != nil {
		t.Fatalf("Select left tab: %v", err)
	}
	if got := gridv2.ResolvePageDisplayTitle(selLeft.Workspace.Pages[p1.Page.ID], selLeft.Workspace, nil); got != "alpha" {
		t.Fatalf("auto page title after focusing left = %q, want alpha", got)
	}

	// 3. Create a second automatic Page; verify Page 1 (now inactive) remembers its own focus ("alpha").
	p2, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: selLeft.Workspace.Rev,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabSettings,
			Title: "Settings",
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage settings: %v", err)
	}
	if p2.Page.Title != "" || p2.Tab.Title != "Settings" {
		t.Fatalf("p2 titles: page=%q tab=%q, want page='' tab='Settings'", p2.Page.Title, p2.Tab.Title)
	}
	if got := gridv2.ResolvePageDisplayTitle(p2.Workspace.Pages[p1.Page.ID], p2.Workspace, nil); got != "alpha" {
		t.Fatalf("inactive page 1 title = %q, want alpha", got)
	}
	if got := gridv2.ResolvePageDisplayTitle(p2.Page, p2.Workspace, nil); got != "Settings" {
		t.Fatalf("auto page 2 with settings tab = %q, want Settings", got)
	}

	// 4. Move selected Tab from Page 1 (p1.Tab.ID) to a new Page without PageTitle:
	//    - New Page is automatic (follows moved Tab -> "alpha")
	//    - Source Page 1 recomputes its selection to sp1.Tab.ID -> "beta".
	mv, err := st.MoveTab(ctx, p1.Tab.ID, gridv2.MoveTabReq{
		ExpectedRev: p2.Workspace.Rev,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MoveNewPage},
	})
	if err != nil {
		t.Fatalf("MoveTab new_page: %v", err)
	}
	newPage := mv.Workspace.Pages[mv.TargetPageID]
	if newPage.Title != "" {
		t.Fatalf("moved new_page stored title = %q, want empty (automatic)", newPage.Title)
	}
	if got := gridv2.ResolvePageDisplayTitle(newPage, mv.Workspace, nil); got != "alpha" {
		t.Fatalf("moved new_page display title = %q, want alpha", got)
	}
	if got := gridv2.ResolvePageDisplayTitle(mv.Workspace.Pages[p1.Page.ID], mv.Workspace, nil); got != "beta" {
		t.Fatalf("source page 1 display title after moving selected tab = %q, want beta", got)
	}

	// 5. Independent renames, including manual name matching former default ("Terminal") and fixed Page name.
	manualDefault := "Terminal"
	updTab, err := st.UpdateTab(ctx, p1.Tab.ID, gridv2.UpdateTabReq{
		ExpectedRev: mv.Workspace.Rev,
		Title:       &manualDefault,
	})
	if err != nil {
		t.Fatalf("UpdateTab manual default name: %v", err)
	}
	// Manually renamed Tab supplies its name to its automatic Page.
	if got := gridv2.ResolvePageDisplayTitle(updTab.Workspace.Pages[mv.TargetPageID], updTab.Workspace, nil); got != "Terminal" {
		t.Fatalf("auto page following manually renamed tab = %q, want Terminal", got)
	}

	fixedPageName := "New Solo"
	updPage, err := st.UpdatePage(ctx, p1.Page.ID, gridv2.UpdatePageReq{
		ExpectedRev: updTab.Workspace.Rev,
		Title:       &fixedPageName,
	})
	if err != nil {
		t.Fatalf("UpdatePage fixed name: %v", err)
	}
	if updPage.Page.Title != "New Solo" {
		t.Fatalf("manual page title = %q, want New Solo", updPage.Page.Title)
	}

	// 6. Close and reopen Store (simulating gridd restart) -> manual names and automatic markers survive durably.
	if err := st.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
	st2 := gridpages.NewStore(storeDir, gridpages.StoreOptions{DefaultName: "dev-host"})
	defer func() { _ = st2.Close() }()

	docAfter, err := st2.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace after restart: %v", err)
	}
	if docAfter.Tabs[p1.Tab.ID].Title != "Terminal" {
		t.Fatalf("tab manual title after restart = %q, want Terminal", docAfter.Tabs[p1.Tab.ID].Title)
	}
	if docAfter.Tabs[sp1.Tab.ID].Title != "" {
		t.Fatalf("auto tab stored title after restart = %q, want empty", docAfter.Tabs[sp1.Tab.ID].Title)
	}
	if docAfter.Pages[p1.Page.ID].Title != "New Solo" {
		t.Fatalf("manual page title after restart = %q, want New Solo", docAfter.Pages[p1.Page.ID].Title)
	}
	if docAfter.Pages[mv.TargetPageID].Title != "" {
		t.Fatalf("auto page stored title after restart = %q, want empty", docAfter.Pages[mv.TargetPageID].Title)
	}
	// Even with live terminal metadata, manual "Terminal" stays fixed!
	liveTerm := &gridv2.ReconciledTerminal{
		State:          gridv2.TerminalLive,
		ForegroundComm: "vim",
		Cwd:            "/home/ubuntu/code/alpha",
	}
	if got := gridv2.ResolveTabDisplayTitle(docAfter.Tabs[p1.Tab.ID], liveTerm); got != "Terminal" {
		t.Fatalf("manual title matching default overwritten by live comm: got %q", got)
	}
}

func TestService_LiveProcessAgentCwdDisplayTitleWithoutRevBump(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	root := evalTempDir(t)
	dirOne := filepath.Join(root, "alpha-repo")
	dirTwo := filepath.Join(root, "beta-repo")
	for _, d := range []string{dirOne, dirTwo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", d, err)
		}
	}

	storeDir := filepath.Join(root, "store")
	agentDir := filepath.Join(root, "agents")

	store := gridpages.NewStore(storeDir, gridpages.StoreOptions{
		DefaultName: "live-naming-host",
		DefaultCwd:  dirOne,
	})
	muxDir := newDisposableMuxDir(t)
	mux := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(store, mux, gridpages.ServiceOptions{
		AgentStateDir: agentDir,
	})
	defer func() { _ = svc.Close() }()

	ws0, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}

	// Create automatic terminal Page in dirOne.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Tab: gridv2.NewTabSpec{
			Kind: gridv2.TabTerminal,
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  dirOne,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	revAfterCreate := p1.Workspace.Rev
	if p1.Page.Title != "" || p1.Tab.Title != "" {
		t.Fatalf("expected empty automatic stored titles, got page=%q tab=%q", p1.Page.Title, p1.Tab.Title)
	}

	// Shell idle in dirOne -> resolves to "alpha-repo".
	waitForReconciledTabTitle(t, ctx, svc, p1.Tab.ID, "alpha-repo")

	// ResolveTarget also returns the resolved display title.
	resolved, err := svc.ResolveTarget(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if resolved.Title != "alpha-repo" {
		t.Fatalf("ResolveTarget.Title = %q, want alpha-repo", resolved.Title)
	}

	// Change directory -> display title follows new folder without rev bump.
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  "cd " + dirTwo,
	}); err != nil {
		t.Fatalf("SendTerminal cd: %v", err)
	}
	waitForReconciledTabTitle(t, ctx, svc, p1.Tab.ID, "beta-repo")

	// Run a foreground command (sleep 5) -> display title becomes "sleep" (no args!).
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  "sleep 5",
	}); err != nil {
		t.Fatalf("SendTerminal sleep: %v", err)
	}
	waitForReconciledTabTitle(t, ctx, svc, p1.Tab.ID, "sleep")

	// Active agent sidecar overrides foreground comm -> "Claude".
	binding, _, err := store.ReadTabTerminalBinding(ctx, p1.Tab.ID)
	if err != nil {
		t.Fatalf("ReadTabTerminalBinding: %v", err)
	}
	if err := gridpages.WriteAgentState(agentDir, binding.TerminalID, binding.LastIncarnation, gridv2.AgentStateSidecar{
		State:        "active",
		AgentSession: "claude:sess-live",
	}); err != nil {
		t.Fatalf("WriteAgentState: %v", err)
	}
	recAgent, err := svc.ReconcileWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReconcileWorkspace with agent: %v", err)
	}
	if got := recAgent.Tabs[p1.Tab.ID].Title; got != "Claude" {
		t.Fatalf("reconciled tab title with agent = %q, want Claude", got)
	}
	if got := gridv2.ResolvePageDisplayTitle(recAgent.Workspace.Pages[p1.Page.ID], *recAgent.Workspace, recAgent.Tabs); got != "Claude" {
		t.Fatalf("auto page title with agent = %q, want Claude", got)
	}
	// Stored titles and workspace rev MUST remain unchanged across process/cwd/agent updates!
	if recAgent.Workspace.Rev != revAfterCreate {
		t.Fatalf("workspace rev changed on process update: got %d, want %d", recAgent.Workspace.Rev, revAfterCreate)
	}
	if recAgent.Workspace.Tabs[p1.Tab.ID].Title != "" || recAgent.Workspace.Pages[p1.Page.ID].Title != "" {
		t.Fatalf("stored titles were rewritten: tab=%q page=%q",
			recAgent.Workspace.Tabs[p1.Tab.ID].Title, recAgent.Workspace.Pages[p1.Page.ID].Title)
	}
}
