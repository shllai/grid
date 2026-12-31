package gridpages_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	_ "modernc.org/sqlite"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

func TestHostOperator_BackfillLifecycleCloseAndRace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	st := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{
		DefaultName:     "host-op-test",
		CanonicalOrigin: "https://host-op.example.org",
	})
	t.Cleanup(func() { _ = st.Close() })

	ws0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Create 2 terminal Tabs and 1 webview Tab + 1 plan Tab.
	p1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Main",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Op 1"},
	}, gridpages.TerminalBinding{TerminalID: 501, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	op1 := p1.Tab.ID

	t2, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Op 2"},
	}, gridpages.TerminalBinding{TerminalID: 502, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	op2 := t2.Tab.ID

	webTab, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: t2.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Web",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}

	planTab, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: webTab.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Plan View",
			Plan:  &gridv2.PlanTabSpec{ProjectRef: "shllai:demo"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatal(err)
	}

	p2, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: planTab.Workspace.Rev,
		Title:       "Page 2",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Scratch"},
	}, gridpages.TerminalBinding{TerminalID: 503, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}

	rev := p2.Workspace.Rev

	// 1. Non-terminal Tabs must be rejected with 400 invalid_request.
	for _, bad := range []string{webTab.Tab.ID, planTab.Tab.ID} {
		_, err := st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
			ExpectedRev:   rev,
			OperatorTabID: bad,
		})
		if !errors.Is(err, gridpages.ErrValidation) {
			t.Fatalf("SetHostOperator non-terminal %s err = %v, want ErrValidation", bad, err)
		}
		status, ae := gridpages.ToAPIError(err)
		if status != 400 || ae.Code != gridv2.ErrCodeInvalidRequest {
			t.Fatalf("ToAPIError = (%d, %+v)", status, ae)
		}
	}

	// 2. Foreign target_host_id -> 422 foreign_tab.
	_, err = st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   rev,
		OperatorTabID: op1,
		TargetHostID:  "host_9p3n7xq2k4m8",
	})
	if !errors.Is(err, gridpages.ErrForeignTab) {
		t.Fatalf("foreign target_host_id err = %v, want ErrForeignTab", err)
	}

	// 3. Assign op1 as Host Operator with idempotent op_id.
	assigned, err := st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   rev,
		OpID:          "op_host_assign_1",
		OperatorTabID: op1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if assigned.Workspace.HostOperatorTabID != op1 || assigned.PreviousOperatorTabID != "" {
		t.Fatalf("unexpected assign resp: %+v", assigned)
	}
	// Replay succeeds idempotently.
	replay, err := st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   rev,
		OpID:          "op_host_assign_1",
		OperatorTabID: op1,
	})
	if err != nil || !replay.IdempotentReplay || replay.Workspace.Rev != assigned.Workspace.Rev {
		t.Fatalf("unexpected replay: (%+v, %v)", replay, err)
	}

	// 4. Move op1 to Page 2 -> HostOperatorTabID must survive move.
	moved, err := st.MoveTab(ctx, op1, gridv2.MoveTabReq{
		ExpectedRev: assigned.Workspace.Rev,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MovePageTopLeft, TargetPageID: p2.Page.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Workspace.HostOperatorTabID != op1 {
		t.Fatalf("HostOperatorTabID lost on move: %+v", moved.Workspace)
	}

	// 5. Concurrent takeover race from op1 -> op2 vs p2.Tab.ID under -race.
	const racers = 5
	targets := []string{op2, p2.Tab.ID}
	var wins atomic.Int32
	var conflicts atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			res, rerr := st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
				ExpectedRev:           moved.Workspace.Rev,
				OperatorTabID:         targets[idx%len(targets)],
				ExpectedOperatorTabID: &op1,
			})
			if rerr == nil {
				wins.Add(1)
				if res.PreviousOperatorTabID != op1 {
					t.Errorf("PreviousOperatorTabID = %q, want %q", res.PreviousOperatorTabID, op1)
				}
				return
			}
			if errors.Is(rerr, gridpages.ErrRevConflict) {
				conflicts.Add(1)
				return
			}
			t.Errorf("unexpected race error: %v", rerr)
		}(i)
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != racers-1 {
		t.Fatalf("race wins=%d conflicts=%d, want 1 and %d", wins.Load(), conflicts.Load(), racers-1)
	}

	// 6. Close the winning Host Operator Tab -> ClearedHostOperator=true atomically, and TabCloseHook fires.
	wsCur, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	winnerID := wsCur.HostOperatorTabID
	var hookCalls []string
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{
		TabCloseHook: func(_ context.Context, closedTabID string, cleanup gridv2.TabBindingCleanupResult) {
			hookCalls = append(hookCalls, closedTabID)
			if closedTabID == winnerID && !cleanup.ClearedHostOperator {
				t.Errorf("expected ClearedHostOperator=true for %s", winnerID)
			}
		},
	})

	// Closing planTab MUST NOT fire TabCloseHook!
	if _, err := svc.CloseTab(ctx, planTab.Tab.ID, gridv2.CloseTabReq{ExpectedRev: wsCur.Rev}); err != nil {
		t.Fatal(err)
	}
	if len(hookCalls) != 0 {
		t.Fatalf("closing plan view tab must not fire TabCloseHook, got %v", hookCalls)
	}

	wsCur, _ = st.ReadWorkspace(ctx)
	closedWin, err := svc.CloseTab(ctx, winnerID, gridv2.CloseTabReq{
		ExpectedRev:       wsCur.Rev,
		ConfirmActiveWork: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !closedWin.BindingCleanup.ClearedHostOperator || closedWin.Workspace.HostOperatorTabID != "" {
		t.Fatalf("expected ClearedHostOperator=true and empty host_operator_tab_id, got %+v", closedWin.BindingCleanup)
	}
	if len(hookCalls) != 1 || hookCalls[0] != winnerID {
		t.Fatalf("hookCalls = %v, want [%s]", hookCalls, winnerID)
	}

	// Retired winnerID cannot be assigned as Host Operator (404 retired: true).
	_, err = st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   closedWin.Workspace.Rev,
		OperatorTabID: winnerID,
	})
	var nf *gridpages.NotFoundError
	if !errors.As(err, &nf) || !nf.Retired {
		t.Fatalf("retired tab SetHostOperator err = %v, want NotFoundError{Retired: true}", err)
	}
}

func TestSchemaV3_AdditiveHostOperatorColumnBackfill(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")

	// Seed a schema v3 state.db BEFORE host_operator_tab_id existed.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	legacyV3 := []string{
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`,
		`CREATE TABLE id_registry (id TEXT PRIMARY KEY, kind TEXT NOT NULL, state TEXT NOT NULL, created_at TEXT NOT NULL, retired_at TEXT NOT NULL DEFAULT '');`,
		`CREATE TABLE workspace (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			host_id TEXT NOT NULL UNIQUE REFERENCES id_registry(id),
			schema_version INTEGER NOT NULL DEFAULT 3,
			rev INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			canonical_origin TEXT NOT NULL DEFAULT '',
			default_cwd TEXT NOT NULL DEFAULT '',
			agent_preset TEXT NOT NULL DEFAULT '',
			operator_root TEXT NOT NULL DEFAULT '',
			selected_page_id TEXT NOT NULL DEFAULT '',
			page_order_json TEXT NOT NULL DEFAULT '[]'
		);`,
		`CREATE TABLE pages (id TEXT PRIMARY KEY, title TEXT NOT NULL, focused_pane_id TEXT NOT NULL, focused_tab_id TEXT NOT NULL, layout_json TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE TABLE tabs (id TEXT PRIMARY KEY, page_id TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, spec_json TEXT NOT NULL, terminal_id INTEGER NOT NULL DEFAULT 0, last_incarnation INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE TABLE idempotency (seq INTEGER PRIMARY KEY AUTOINCREMENT, op_id TEXT NOT NULL UNIQUE, digest TEXT NOT NULL, rev INTEGER NOT NULL, result_json TEXT NOT NULL, created_at TEXT NOT NULL);`,
		`INSERT INTO meta VALUES ('schema_version', '3'), ('sole_writer', 'server'), ('host_id', 'host_y8m4k2qx7n3p');`,
		`INSERT INTO id_registry VALUES ('host_y8m4k2qx7n3p', 'host', 'active', '2026-12-31T00:00:00Z', '');`,
		`INSERT INTO workspace (id, host_id, schema_version, rev, updated_at, name) VALUES (1, 'host_y8m4k2qx7n3p', 3, 1, '2026-12-31T00:00:00Z', 'legacy-v3');`,
	}
	for _, stmt := range legacyV3 {
		if _, err := rawDB.Exec(stmt); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed %s: %v", stmt, err)
		}
	}
	_ = rawDB.Close()

	beforeBytes, _ := os.ReadFile(dbPath)
	beforeSum := sha256.Sum256(beforeBytes)

	// Read-only open works without mutating bytes.
	ro := gridpages.OpenReadOnlyStore(dir, gridpages.StoreOptions{})
	roDoc, err := ro.ReadWorkspace(ctx)
	_ = ro.Close()
	if err != nil || roDoc.HostOperatorTabID != "" || roDoc.SchemaVersion != 3 {
		t.Fatalf("ReadOnlyStore on pre-column v3 = (%+v, %v)", roDoc, err)
	}
	afterRO, _ := os.ReadFile(dbPath)
	if sha256.Sum256(afterRO) != beforeSum {
		t.Fatal("OpenReadOnlyStore modified state.db bytes")
	}

	// Writable open backfills host_operator_tab_id idempotently while keeping schema_version=3.
	wr := gridpages.NewStore(dir, gridpages.StoreOptions{})
	defer func() { _ = wr.Close() }()
	tabResp, err := wr.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "P1",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "T1"},
	}, gridpages.TerminalBinding{TerminalID: 601, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	setResp, err := wr.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   tabResp.Workspace.Rev,
		OperatorTabID: tabResp.Tab.ID,
	})
	if err != nil || setResp.Workspace.HostOperatorTabID != tabResp.Tab.ID || setResp.Workspace.SchemaVersion != 3 {
		t.Fatalf("SetHostOperator after backfill = (%+v, %v)", setResp, err)
	}
}

type perTabCleanerStub struct {
	planOpTabID string
}

func (c *perTabCleanerStub) CleanupTabBindingsTx(_ context.Context, _ gridv2.SQLTx, tabID string) (gridv2.TabBindingCleanupResult, error) {
	if tabID == c.planOpTabID {
		return gridv2.TabBindingCleanupResult{
			ClearedOperatorPlanKeys: []string{"plan-alpha"},
			DeletedIssueLinks:       1,
		}, nil
	}
	return gridv2.TabBindingCleanupResult{}, nil
}

func TestClosePage_PerTabBindingCleanupHookAndRevConflictDetail(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	cleaner := &perTabCleanerStub{}
	st := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{
		DefaultName:    "per-tab-close",
		BindingCleaner: cleaner,
	})
	defer func() { _ = st.Close() }()

	ws0, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws0.Rev,
		Title:       "Multi",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Host OP"},
	}, gridpages.TerminalBinding{TerminalID: 901, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	hostOpTabID := p1.Tab.ID

	tPlan, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Plan OP"},
	}, gridpages.TerminalBinding{TerminalID: 902, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	planOpTabID := tPlan.Tab.ID
	cleaner.planOpTabID = planOpTabID

	tPlain, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: tPlan.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Worker"},
	}, gridpages.TerminalBinding{TerminalID: 903, LastIncarnation: 1})
	if err != nil {
		t.Fatal(err)
	}
	plainTabID := tPlain.Tab.ID

	setRes, err := st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:   tPlain.Workspace.Rev,
		OperatorTabID: hostOpTabID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify expected_operator_tab_id mismatch carries a descriptive RevConflictError Detail.
	wrongExp := plainTabID
	_, err = st.SetHostOperator(ctx, gridv2.SetHostOperatorReq{
		ExpectedRev:           setRes.Workspace.Rev,
		OperatorTabID:         plainTabID,
		ExpectedOperatorTabID: &wrongExp,
	})
	var revErr *gridpages.RevConflictError
	if !errors.As(err, &revErr) || revErr.Detail == "" {
		t.Fatalf("expected RevConflictError with Detail, got (%v, %+v)", err, revErr)
	}

	gotByTab := make(map[string]gridv2.TabBindingCleanupResult)
	svc := gridpages.NewService(st, nil, gridpages.ServiceOptions{
		TabCloseHook: func(_ context.Context, closedTabID string, cleanup gridv2.TabBindingCleanupResult) {
			gotByTab[closedTabID] = cleanup
		},
	})
	closeRes, err := svc.ClosePage(ctx, p1.Page.ID, gridv2.ClosePageReq{
		ExpectedRev: setRes.Workspace.Rev,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !closeRes.BindingCleanup.ClearedHostOperator || len(closeRes.BindingCleanup.ClearedOperatorPlanKeys) != 1 {
		t.Fatalf("expected page-level aggregate cleanup, got %+v", closeRes.BindingCleanup)
	}

	if got := gotByTab[hostOpTabID]; !got.ClearedHostOperator || len(got.ClearedOperatorPlanKeys) != 0 || got.DeletedIssueLinks != 0 {
		t.Fatalf("hostOpTab cleanup = %+v, want only ClearedHostOperator=true", got)
	}
	if got := gotByTab[planOpTabID]; got.ClearedHostOperator || len(got.ClearedOperatorPlanKeys) != 1 || got.ClearedOperatorPlanKeys[0] != "plan-alpha" || got.DeletedIssueLinks != 1 {
		t.Fatalf("planOpTab cleanup = %+v, want only plan-alpha + 1 link", got)
	}
	if got := gotByTab[plainTabID]; got.ClearedHostOperator || len(got.ClearedOperatorPlanKeys) != 0 || got.DeletedIssueLinks != 0 {
		t.Fatalf("plainTab cleanup = %+v, want empty per-tab cleanup", got)
	}
}

