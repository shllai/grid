package riff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func setupGridRiffTest(t *testing.T, canonicalOrigin string) (*gridpages.Store, *gridpages.MuxManager, *gridpages.Service) {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "HexoKit",
		CanonicalOrigin: canonicalOrigin,
	})
	t.Cleanup(func() { _ = store.Close() })

	// Set workspace agent preset.
	wsDoc, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wsPreset := "ws-preset"
	if _, err := store.UpdateWorkspace(context.Background(), gridv2.UpdateWorkspaceReq{
		ExpectedRev: wsDoc.Rev,
		AgentPreset: &wsPreset,
	}); err != nil {
		t.Fatal(err)
	}

	muxDir, err := os.MkdirTemp("", "rf-mux-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{})
	return store, muxMgr, svc
}

func TestSpawnGridMultiTerminalSplitPage(t *testing.T) {
	store, muxMgr, svc := setupGridRiffTest(t, "https://hk.example.test")

	wtDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := SpawnGrid(ctx, GridOptions{
		Service:   svc,
		Store:     store,
		Mux:       muxMgr,
		Group:     "plan-grid",
		RepoRoot:  t.TempDir(),
		PlanIssue: "SHL-128",
		Owner:     "operator",
		Marker:    "auto",
		Note:      "spawned for SHL-128",
		Origin:    "https://hk.example.test",
		EffectiveSpec: EffectiveSpec{
			Panes: []PaneSpec{
				{Kind: PaneKindCmd, Value: "sleep 30"},
				{Kind: PaneKindCmd, Value: "sleep 30"},
			},
			Layout: "auto",
		},
		WtCreateFn: func(_ context.Context, _ GridOptions) (string, string, error) {
			return wtDir, "feat/grid-riff", nil
		},
	})
	if err != nil {
		t.Fatalf("SpawnGrid: %v", err)
	}

	if err := gridv2.ValidateHostID(res.HostID); err != nil {
		t.Fatalf("invalid host_id: %q (%v)", res.HostID, err)
	}
	if err := gridv2.ValidatePageID(res.PageID); err != nil {
		t.Fatalf("invalid page_id: %q (%v)", res.PageID, err)
	}
	if len(res.TabIDs) != 2 || res.Branch != "feat/grid-riff" {
		t.Fatalf("unexpected GridResult: %+v", res)
	}
	wantURL := "https://hk.example.test/" + res.TabID
	if res.URL != wantURL {
		t.Fatalf("res.URL = %q, want %q", res.URL, wantURL)
	}

	doc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tab := doc.Tabs[res.TabID]
	if len(tab.Tags) != 1 || tab.Tags[0] != "plan-grid" ||
		tab.PlanIssue != "SHL-128" || tab.Owner != "operator" || tab.Marker != "auto" || tab.Note == nil || tab.Note.Text != "spawned for SHL-128" {
		t.Fatalf("unexpected tab metadata: %+v", tab)
	}
	if doc.Tabs[res.TabIDs[1]].PlanIssue != "" {
		t.Fatalf("secondary tab should not inherit plan_issue: %q", doc.Tabs[res.TabIDs[1]].PlanIssue)
	}
	pg := doc.Pages[res.PageID]
	if pg.Layout == nil || pg.Layout.Type != gridv2.LayoutSplit || pg.Layout.Dir != gridv2.SplitHorizontal || len(pg.Layout.Children) != 2 {
		t.Fatalf("expected 2-child horizontal SplitNode, got %+v", pg.Layout)
	}
}

func TestSpawnGridCheckoutModeWithTaskAndTopLeftPlacement(t *testing.T) {
	store, muxMgr, svc := setupGridRiffTest(t, "")

	repoDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Seed a split Page with right Pane focused so we verify single-pane riff
	// launches land deterministically in the TOP-LEFT Pane.
	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Main",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Left",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/left"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Right",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/right"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var capturedPane PaneSpec
	var capturedWorktree string
	var capturedPreset string
	res, err := SpawnGrid(ctx, GridOptions{
		Service:   svc,
		Store:     store,
		Mux:       muxMgr,
		RepoRoot:  repoDir,
		Where:     whereCheckout,
		Task:      "# Chart: SHL-128\nInspect status",
		PlanIssue: "SHL-128",
		WtCreateFn: func(_ context.Context, _ GridOptions) (string, string, error) {
			t.Fatal("WtCreateFn must not run in checkout mode")
			return "", "", nil
		},
		ResolveArgvFn: func(_ context.Context, pane PaneSpec, preset string, worktree string) ([]string, error) {
			capturedPane = pane
			capturedPreset = preset
			capturedWorktree = worktree
			return []string{"/bin/sh", "-c", "sleep 30"}, nil
		},
	})
	if err != nil {
		t.Fatalf("SpawnGrid checkout: %v", err)
	}
	if capturedPreset != "ws-preset" {
		t.Fatalf("expected workspace preset fallback 'ws-preset', got %q", capturedPreset)
	}
	if capturedWorktree != repoDir || capturedPane.Kind != PaneKindSkill || !strings.HasPrefix(capturedPane.Value, "# Chart: SHL-128") {
		t.Fatalf("unexpected captured task resolution: wt=%q pane=%+v", capturedWorktree, capturedPane)
	}
	// With no registered HTTPS origin, URL falls back to bare tab_<12>.
	if res.URL != res.TabID {
		t.Fatalf("res.URL = %q, want bare tab id %q", res.URL, res.TabID)
	}
	if res.PageID != p1.Page.ID {
		t.Fatalf("expected riff to land on existing page %s, got %s", p1.Page.ID, res.PageID)
	}
	afterDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tlPane := gridv2.TopLeftPane(afterDoc.Pages[p1.Page.ID].Layout)
	if tlPane == nil || !slices.Contains(tlPane.TabIDs, res.TabID) {
		t.Fatalf("single-pane riff did not land in top-left pane: tlPane=%+v tabID=%s", tlPane, res.TabID)
	}
}

func TestSpawnGridIdempotentReplayAndValidation(t *testing.T) {
	_, _, svc := setupGridRiffTest(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Invalid where fails validation.
	_, err := SpawnGrid(ctx, GridOptions{Service: svc, Where: "invalid"})
	var ece *ExitCodeError
	if !errors.As(err, &ece) || ece.Code != ExitValidation {
		t.Fatalf("expected ExitValidation, got %v", err)
	}

	opID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	wtCalls := 0
	opts := GridOptions{
		Service:  svc,
		OpID:     opID,
		RepoRoot: t.TempDir(),
		Where:    whereWorktree,
		EffectiveSpec: EffectiveSpec{
			Panes: []PaneSpec{{Kind: PaneKindCmd, Value: "sleep 30"}},
		},
		WtCreateFn: func(_ context.Context, _ GridOptions) (string, string, error) {
			wtCalls++
			return t.TempDir(), "feat/idem", nil
		},
	}
	r1, err := SpawnGrid(ctx, opts)
	if err != nil {
		t.Fatalf("first SpawnGrid: %v", err)
	}
	r2, err := SpawnGrid(ctx, opts)
	if err != nil {
		t.Fatalf("replay SpawnGrid: %v", err)
	}
	if wtCalls != 1 || r1.TabID != r2.TabID {
		t.Fatalf("expected idempotent replay without second wt create: wtCalls=%d r1=%+v r2=%+v", wtCalls, r1, r2)
	}
}
