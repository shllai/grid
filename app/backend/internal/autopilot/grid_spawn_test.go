package autopilot

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
)

type fakeGridRunner struct {
	worktree string
	branch   string
}

func (f fakeGridRunner) Run(_ context.Context, _ string, argv ...string) (string, error) {
	if len(argv) >= 2 && argv[0] == "wt" && argv[1] == "create" {
		b, _ := json.Marshal(map[string]string{
			"path":   f.worktree,
			"branch": f.branch,
		})
		return string(b), nil
	}
	if len(argv) >= 2 && argv[0] == "git" && argv[1] == "rev-parse" {
		return f.branch + "\n", nil
	}
	return "", nil
}

func TestGridSpawnerPreservesGroupPlanDoneAndTopLeftPlacement(t *testing.T) {
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH")
	}

	store := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{DefaultName: "hexokit"})
	t.Cleanup(func() { _ = store.Close() })
	muxDir, err := os.MkdirTemp("", "ap-mux-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Seed a Page with a horizontal split where the RIGHT pane is focused so
	// we can verify plan launch lands deterministically in the TOP-LEFT pane.
	wsDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := svc.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsDoc.Rev,
		Title:       "Work",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Left",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/left"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	splitResp, err := svc.SplitTab(ctx, p1.Tab.ID, gridv2.SplitTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Right",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/right"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Ensure the right tab is focused.
	if splitResp.Page.FocusedTabID != splitResp.Tab.ID {
		t.Fatalf("expected right tab focused after split, got %q want %q", splitResp.Page.FocusedTabID, splitResp.Tab.ID)
	}

	wtDir := t.TempDir()
	spawner := GridSpawner{
		Service:   svc,
		PageID:    p1.Page.ID,
		PlanKey:   "shllai:grid-pages",
		Run:       fakeGridRunner{worktree: wtDir, branch: "261227-ccfm-grid"},
		Argv:      []string{"/bin/sh", "-c", "sleep 30"},
		PlanIssue: "SHL-98",
	}

	var openedRes SpawnResult
	res, err := spawner.Spawn(ctx, SpawnRequest{
		Repo:         t.TempDir(),
		Session:      "plan-grid",
		WorktreeName: "ccfm-apply",
		Note:         "spawned by autopilot",
		Opened: func(sr SpawnResult) error {
			openedRes = sr
			return nil
		},
	})
	if err != nil {
		t.Fatalf("GridSpawner.Spawn: %v", err)
	}

	if err := gridv2.ValidateTabID(res.WindowID); err != nil {
		t.Fatalf("expected public tab_<12>, got %q (%v)", res.WindowID, err)
	}
	if res.PaneID != res.WindowID {
		t.Fatalf("PaneID = %q, want TabID %q", res.PaneID, res.WindowID)
	}
	if openedRes.WindowID != res.WindowID || res.Session != "plan-grid" || res.WorktreePath != wtDir || res.Branch != "261227-ccfm-grid" {
		t.Fatalf("unexpected SpawnResult: %+v", res)
	}

	// Verify top-left placement: the spawned plan Tab MUST live in TopLeftPane(layout),
	// NOT in the focused right-hand pane.
	afterDoc, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tlPane := gridv2.TopLeftPane(afterDoc.Pages[p1.Page.ID].Layout)
	if tlPane == nil || !slices.Contains(tlPane.TabIDs, res.WindowID) {
		t.Fatalf("plan launch did not land in top-left pane: tlPane=%+v tabID=%s", tlPane, res.WindowID)
	}

	// Verify Attempt.Group & planCompletion remain intact in operator state model.
	doneAt := time.Now().UTC().Format(time.RFC3339)
	items := []operator.Attempt{
		{ID: "a1", Repo: wtDir, Group: "plan-grid", Pane: res.PaneID, DoneAt: &doneAt},
	}
	at, newest := planCompletion(items)
	if at == "" || newest.IsZero() {
		t.Fatalf("planCompletion = (%q, %v), want non-empty", at, newest)
	}
	_ = filepath.Join(wtDir, "unused")
}
