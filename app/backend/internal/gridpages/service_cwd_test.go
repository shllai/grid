package gridpages_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func evalTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", dir, err)
	}
	return resolved
}

func assertShellPwd(t *testing.T, ctx context.Context, svc *gridpages.Service, tabID, marker, wantDir string) {
	t.Helper()
	cmd := fmt.Sprintf("echo %s=$(pwd -P)", marker)
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: tabID,
		Text:  cmd,
	}); err != nil {
		t.Fatalf("SendTerminal pwd to %s: %v", tabID, err)
	}
	waitForCaptureContains(t, ctx, svc, tabID, fmt.Sprintf("%s=%s", marker, wantDir))
}

func waitForReconciledCwd(t *testing.T, ctx context.Context, svc *gridpages.Service, tabID, wantDir string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		rt, err := svc.ReconcileTab(ctx, tabID)
		if err == nil && rt.Terminal != nil {
			last = rt.Terminal.Cwd
			if last == wantDir {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for reconciled cwd of %s to become %q (last=%q)", tabID, wantDir, last)
}

func TestService_FreshInstallOpensInHomeNotRoot(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	root := evalTempDir(t)
	fakeHome := filepath.Join(root, "fresh-home")
	if err := os.MkdirAll(fakeHome, 0o755); err != nil {
		t.Fatalf("MkdirAll fakeHome: %v", err)
	}

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "fresh-host",
		// DefaultCwd intentionally empty to simulate a fresh install.
	})
	muxDir := newDisposableMuxDir(t)
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: t.TempDir(),
		UserHomeDir:   func() (string, error) { return fakeHome, nil },
	})
	defer func() { _ = svc.Close() }()

	// Workspace-level CreatePage with nil Terminal spec (matches frontend default) -> home.
	pNilSpec, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "FreshDefault",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "FreshDefault",
		},
	})
	if err != nil {
		t.Fatalf("CreatePage nil terminal spec: %v", err)
	}
	waitForReconciledCwd(t, ctx, svc, pNilSpec.Tab.ID, fakeHome)

	// Workspace-level CreatePage with no requested cwd and no default_cwd -> home.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: pNilSpec.Workspace.Rev,
		Title:       "Fresh",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Fresh",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage fresh: %v", err)
	}
	assertShellPwd(t, ctx, svc, p1.Tab.ID, "FRESH_PAGE", fakeHome)

	// Solo CreateTab with no requested cwd and no default_cwd -> home.
	soloTab, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementSolo, PageTitle: "Solo"},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Solo",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab solo: %v", err)
	}
	assertShellPwd(t, ctx, svc, soloTab.Tab.ID, "FRESH_SOLO", fakeHome)

	// Kill and respawn -> still opens in home, never /.
	if _, err := svc.KillTerminal(ctx, gridpages.KillTerminalReq{
		TabID:             p1.Tab.ID,
		ConfirmActiveWork: true,
	}); err != nil {
		t.Fatalf("KillTerminal: %v", err)
	}
	respawned, err := svc.RespawnTab(ctx, p1.Tab.ID, gridv2.RespawnTabReq{
		ExpectedRev: soloTab.Workspace.Rev,
	})
	if err != nil {
		t.Fatalf("RespawnTab: %v", err)
	}
	assertShellPwd(t, ctx, svc, respawned.Tab.ID, "FRESH_RESPAWN", fakeHome)
}

func TestService_NewTabAndSplitInheritLiveCwdAfterCd(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	root := evalTempDir(t)
	fakeHome := filepath.Join(root, "home")
	wsDefault := filepath.Join(root, "ws-default")
	startDir := filepath.Join(root, "start")
	movedDir := filepath.Join(root, "moved-after-cd")
	pane2Dir := filepath.Join(root, "pane2-cd")
	explicitDir := filepath.Join(root, "explicit")
	for _, d := range []string{fakeHome, wsDefault, startDir, movedDir, pane2Dir, explicitDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	missingDir := filepath.Join(root, "missing")
	regFile := filepath.Join(root, "file.txt")
	if err := os.WriteFile(regFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "cd-host",
		DefaultCwd:  wsDefault,
	})
	muxDir := newDisposableMuxDir(t)
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: t.TempDir(),
		UserHomeDir:   func() (string, error) { return fakeHome, nil },
	})
	defer func() { _ = svc.Close() }()

	// 1. Start Tab A in startDir, then cd into movedDir.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Shell A",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  startDir,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage A: %v", err)
	}
	rev := p1.Workspace.Rev
	assertShellPwd(t, ctx, svc, p1.Tab.ID, "START_A", startDir)

	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  fmt.Sprintf("cd %q && echo CD_DONE_A=$(pwd -P)", movedDir),
	}); err != nil {
		t.Fatalf("SendTerminal cd A: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, p1.Tab.ID, "CD_DONE_A="+movedDir)
	waitForReconciledCwd(t, ctx, svc, p1.Tab.ID, movedDir)

	// 2. Pane + (PlacementTabPane) from Tab A -> opens in movedDir, not startDir!
	panePlusTab, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: p1.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Pane Plus",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab tab_pane: %v", err)
	}
	rev = panePlusTab.Workspace.Rev
	assertShellPwd(t, ctx, svc, panePlusTab.Tab.ID, "PANE_PLUS", movedDir)

	// 3. SplitTab from Tab A -> opens in movedDir, not startDir!
	splitTab, err := svc.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: rev,
		Dir:         gridv2.SplitHorizontal,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Split B",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SplitTab: %v", err)
	}
	rev = splitTab.Workspace.Rev
	assertShellPwd(t, ctx, svc, splitTab.Tab.ID, "SPLIT_B", movedDir)

	// Move splitTab into pane2Dir so Pane 2 has a distinct live cwd from Pane 1.
	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: splitTab.Tab.ID,
		Text:  fmt.Sprintf("cd %q && echo CD_DONE_B=$(pwd -P)", pane2Dir),
	}); err != nil {
		t.Fatalf("SendTerminal cd B: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, splitTab.Tab.ID, "CD_DONE_B="+pane2Dir)
	waitForReconciledCwd(t, ctx, svc, splitTab.Tab.ID, pane2Dir)

	// 4. Cmd+T (PlacementFocused) with splitTab focused -> opens in pane2Dir!
	cmdTTab, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementFocused, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "CmdT",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab focused: %v", err)
	}
	rev = cmdTTab.Workspace.Rev
	assertShellPwd(t, ctx, svc, cmdTTab.Tab.ID, "CMDT_FOCUSED", pane2Dir)

	// 5. Page-row + (PlacementTopLeft) -> uses top-left pane's active tab (panePlusTab in movedDir).
	topLeftTab, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "TopLeft",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab top_left: %v", err)
	}
	rev = topLeftTab.Workspace.Rev
	assertShellPwd(t, ctx, svc, topLeftTab.Tab.ID, "TOP_LEFT", movedDir)

	// 6. Workspace-level + (CreatePage) has NO source tab -> falls through to Workspace default_cwd!
	wsPage, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: rev,
		Title:       "New Solo",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "New Solo",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage workspace-level: %v", err)
	}
	rev = wsPage.Workspace.Rev
	assertShellPwd(t, ctx, svc, wsPage.Tab.ID, "WS_DEFAULT", wsDefault)

	// 7. Explicit request wins over source tab (including intentional "/").
	explicitSplit, err := svc.SplitTab(ctx, splitTab.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: rev,
		Dir:         gridv2.SplitVertical,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Explicit",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  explicitDir,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("SplitTab explicit: %v", err)
	}
	rev = explicitSplit.Workspace.Rev
	assertShellPwd(t, ctx, svc, explicitSplit.Tab.ID, "EXPLICIT_DIR", explicitDir)

	rootExplicit, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: splitTab.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Root",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  "/",
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab explicit root: %v", err)
	}
	rev = rootExplicit.Workspace.Rev
	assertShellPwd(t, ctx, svc, rootExplicit.Tab.ID, "EXPLICIT_ROOT", "/")

	// 8. Missing or regular-file explicit request falls through to source tab's live cwd.
	missingExplicit, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: splitTab.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "MissingExplicit",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  missingDir,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab missing explicit: %v", err)
	}
	rev = missingExplicit.Workspace.Rev
	assertShellPwd(t, ctx, svc, missingExplicit.Tab.ID, "MISSING_EXPLICIT", pane2Dir)

	fileExplicit, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: splitTab.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "FileExplicit",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  regFile,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab file explicit: %v", err)
	}
	assertShellPwd(t, ctx, svc, fileExplicit.Tab.ID, "FILE_EXPLICIT", pane2Dir)
}

func TestService_DeletedSourceUnavailableTerminalAndNonTerminalFallThrough(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	root := evalTempDir(t)
	fakeHome := filepath.Join(root, "home")
	wsDefault := filepath.Join(root, "ws-default")
	doomedDir := filepath.Join(root, "doomed")
	startDir := filepath.Join(root, "start")
	for _, d := range []string{fakeHome, wsDefault, doomedDir, startDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName: "fallback-host",
		DefaultCwd:  wsDefault,
	})
	muxDir := newDisposableMuxDir(t)
	muxMgr := newDisposableMuxManager(t, muxDir, bin)
	svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: t.TempDir(),
		UserHomeDir:   func() (string, error) { return fakeHome, nil },
	})
	defer func() { _ = svc.Close() }()

	// 1. Source terminal cds into doomedDir, then doomedDir is deleted -> falls through to wsDefault.
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Doomed",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Doomed",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  startDir,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage doomed: %v", err)
	}
	rev := p1.Workspace.Rev

	if _, err := svc.SendTerminal(ctx, gridpages.SendTerminalReq{
		TabID: p1.Tab.ID,
		Text:  fmt.Sprintf("cd %q && echo DOOMED_READY=$(pwd -P)", doomedDir),
	}); err != nil {
		t.Fatalf("SendTerminal cd doomed: %v", err)
	}
	waitForCaptureContains(t, ctx, svc, p1.Tab.ID, "DOOMED_READY="+doomedDir)
	waitForReconciledCwd(t, ctx, svc, p1.Tab.ID, doomedDir)

	if err := os.Remove(doomedDir); err != nil {
		t.Fatalf("Remove doomedDir: %v", err)
	}

	fromDeleted, err := svc.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: rev,
		Dir:         gridv2.SplitHorizontal,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "AfterDeleted",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SplitTab from deleted dir: %v", err)
	}
	rev = fromDeleted.Workspace.Rev
	assertShellPwd(t, ctx, svc, fromDeleted.Tab.ID, "AFTER_DELETED", wsDefault)

	// 2. Non-terminal source tab (webview) -> falls through to wsDefault.
	webPage, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: rev,
		Title:       "Docs",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Docs",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	})
	if err != nil {
		t.Fatalf("CreatePage webview: %v", err)
	}
	rev = webPage.Workspace.Rev

	fromWebview, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementFocused, PageID: webPage.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "FromWebview",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab from webview: %v", err)
	}
	rev = fromWebview.Workspace.Rev
	assertShellPwd(t, ctx, svc, fromWebview.Tab.ID, "FROM_WEBVIEW", wsDefault)

	// 3. Unavailable/killed source terminal (with startDir recorded on Spawn.Cwd) ->
	// must NOT reuse stale Spawn.Cwd; falls through to wsDefault, then home when wsDefault is deleted.
	if _, err := svc.KillTerminal(ctx, gridpages.KillTerminalReq{
		TabID:             p1.Tab.ID,
		ConfirmActiveWork: true,
	}); err != nil {
		t.Fatalf("KillTerminal p1: %v", err)
	}
	if err := os.Remove(wsDefault); err != nil {
		t.Fatalf("Remove wsDefault: %v", err)
	}

	fromKilled, err := svc.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: p1.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "FromKilled",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTab from killed: %v", err)
	}
	assertShellPwd(t, ctx, svc, fromKilled.Tab.ID, "FROM_KILLED_HOME", fakeHome)
}

func TestService_FailsClosedWhenNoValidFallbackExists(t *testing.T) {
	ctx := context.Background()
	root := evalTempDir(t)
	missingDir := filepath.Join(root, "does-not-exist")
	regFile := filepath.Join(root, "regular-file")
	if err := os.WriteFile(regFile, []byte("file"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cases := []struct {
		name   string
		homeFn func() (string, error)
	}{
		{
			name:   "missing home",
			homeFn: func() (string, error) { return missingDir, nil },
		},
		{
			name:   "regular file home",
			homeFn: func() (string, error) { return regFile, nil },
		},
		{
			name:   "home error",
			homeFn: func() (string, error) { return "", errors.New("HOME unset") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
				DefaultName: "broken-home",
				DefaultCwd:  missingDir,
			})
			muxDir := newDisposableMuxDir(t)
			muxMgr := newDisposableMuxManager(t, muxDir, "")
			svc := gridpages.NewService(st, muxMgr, gridpages.ServiceOptions{
				AgentStateDir: t.TempDir(),
				UserHomeDir:   tc.homeFn,
			})
			defer func() { _ = svc.Close() }()

			_, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
				ExpectedRev: 1,
				Title:       "ShouldFail",
				Tab: gridv2.NewTabSpec{
					Kind:  gridv2.TabTerminal,
					Title: "ShouldFail",
				},
			})
			if !errors.Is(err, gridpages.ErrValidation) {
				t.Fatalf("expected ErrValidation, got %v", err)
			}
			// Must fail closed before lazily starting gmuxd.
			if muxMgr.IsSocketPresent() {
				t.Fatal("gmuxd must not be started when no valid fallback directory exists")
			}
		})
	}
}

func TestService_MultiHostIsolationDoesNotLeakOtherHostSelection(t *testing.T) {
	bin := requireGmuxd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	root := evalTempDir(t)
	homeA := filepath.Join(root, "home-a")
	homeB := filepath.Join(root, "home-b")
	dirA := filepath.Join(root, "dir-a")
	for _, d := range []string{homeA, homeB, dirA} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	svcA := gridpages.NewService(
		gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "host-a"}),
		newDisposableMuxManager(t, newDisposableMuxDir(t), bin),
		gridpages.ServiceOptions{
			AgentStateDir: t.TempDir(),
			UserHomeDir:   func() (string, error) { return homeA, nil },
		},
	)
	defer func() { _ = svcA.Close() }()

	svcB := gridpages.NewService(
		gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "host-b"}),
		newDisposableMuxManager(t, newDisposableMuxDir(t), bin),
		gridpages.ServiceOptions{
			AgentStateDir: t.TempDir(),
			UserHomeDir:   func() (string, error) { return homeB, nil },
		},
	)
	defer func() { _ = svcB.Close() }()

	// Host A has a selected terminal in dirA.
	pA, err := svcA.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "HostA",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "HostA",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{
					Cwd:  dirA,
					Argv: []string{"/bin/sh"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Host A CreatePage: %v", err)
	}
	assertShellPwd(t, ctx, svcA, pA.Tab.ID, "HOST_A", dirA)

	// Host B creates a new Page with no default_cwd -> uses Host B's home, never Host A's dirA.
	pB, err := svcB.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "HostB",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "HostB",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Argv: []string{"/bin/sh"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Host B CreatePage: %v", err)
	}
	assertShellPwd(t, ctx, svcB, pB.Tab.ID, "HOST_B", homeB)
}
