package gridpages_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func TestIntegratedStore_TwoPlansMoveAndCloseOperatorTabAtomically(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{
		DefaultName:     "dev-host",
		CanonicalOrigin: "https://grid.example.org",
	})
	t.Cleanup(func() { _ = store.Close() })

	pbSvc := planbindings.NewService(gridpages.NewPlanBindingsCoordinator(store))

	ws, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	if ws.SchemaVersion != gridv2.SchemaVersionCurrent {
		t.Fatalf("schema_version = %d, want %d", ws.SchemaVersion, gridv2.SchemaVersionCurrent)
	}

	// Create Page A with Tab 1 (Operator Tab for plan A) and Tab 2 (Operator Tab for plan B).
	p1, err := store.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: ws.Rev,
		Title:       "Release",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Op A",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"},
			},
		},
	}, gridpages.TerminalBinding{TerminalID: 101, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreatePage 1: %v", err)
	}
	opTabA := p1.Tab.ID

	t2, err := store.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Op B",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"},
			},
		},
	}, gridpages.TerminalBinding{TerminalID: 102, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreateTab 2: %v", err)
	}
	opTabB := t2.Tab.ID

	p2, err := store.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: t2.Workspace.Rev,
		Title:       "Notes",
		Tab: gridv2.NewTabSpec{
			Kind:    gridv2.TabWebview,
			Title:   "Scratch",
			Webview: &gridv2.WebviewTabSpec{URL: "https://example.org/scratch"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage 2: %v", err)
	}

	// Bind two independent plans sharing the exact same workspace.rev CAS sequence.
	bA, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   p2.Workspace.Rev,
		OpID:          "op_bind_alpha",
		PlanKey:       "org-a:plan-alpha",
		OperatorTabID: opTabA,
		OperatorRoot:  "/tmp/alpha",
	})
	if err != nil {
		t.Fatalf("Bind plan-alpha: %v", err)
	}
	bB, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   bA.Rev,
		OpID:          "op_bind_beta",
		PlanKey:       "org-b:plan-beta",
		OperatorTabID: opTabB,
		OperatorRoot:  "/tmp/beta",
	})
	if err != nil {
		t.Fatalf("Bind plan-beta: %v", err)
	}

	// Link issues to opTabA (alpha) and opTabB (beta).
	_, revAfterLinkA, _, err := pbSvc.LinkIssueTab(ctx, bB.Rev, "op_link_a", gridv2.PlanIssueLink{
		PlanKey:  "org-a:plan-alpha",
		IssueKey: "ALP-1",
		TabID:    opTabA,
		Role:     "operator",
	})
	if err != nil {
		t.Fatalf("LinkIssueTab A: %v", err)
	}
	_, revAfterLinkB, _, err := pbSvc.LinkIssueTab(ctx, revAfterLinkA, "op_link_b", gridv2.PlanIssueLink{
		PlanKey:  "org-b:plan-beta",
		IssueKey: "BET-1",
		TabID:    opTabB,
		Role:     "operator",
	})
	if err != nil {
		t.Fatalf("LinkIssueTab B: %v", err)
	}

	// Move opTabA from Page 1 ("Release") onto Page 2 ("Notes").
	moved, err := store.MoveTab(ctx, opTabA, gridv2.MoveTabReq{
		ExpectedRev: revAfterLinkB,
		Target: gridv2.TabMoveTarget{
			Mode:         gridv2.MovePageTopLeft,
			TargetPageID: p2.Page.ID,
		},
	})
	if err != nil {
		t.Fatalf("MoveTab opTabA: %v", err)
	}
	if moved.Tab.ID != opTabA {
		t.Fatalf("moved tab id = %q, want %q", moved.Tab.ID, opTabA)
	}
	if moved.Tab.CanonicalURL != "https://grid.example.org/"+opTabA {
		t.Fatalf("canonical_url changed across move: %q", moved.Tab.CanonicalURL)
	}

	// Verify opTabA is still bound as Operator Tab for org-a:plan-alpha.
	wsAfterMove, err := store.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace after move: %v", err)
	}
	if len(wsAfterMove.PlanBindings) != 2 {
		t.Fatalf("PlanBindings len = %d, want 2", len(wsAfterMove.PlanBindings))
	}
	if wsAfterMove.PlanBindings[0].OperatorTabID != opTabA {
		t.Fatalf("alpha operator_tab_id = %q, want %q", wsAfterMove.PlanBindings[0].OperatorTabID, opTabA)
	}

	// Close opTabA — must atomically clear alpha's operator_tab_id and delete ALP-1 link,
	// while keeping both plan bindings and beta's operator_tab_id + BET-1 link intact.
	closed, _, err := store.CloseTab(ctx, opTabA, gridv2.CloseTabReq{
		ExpectedRev: moved.Workspace.Rev,
	})
	if err != nil {
		t.Fatalf("CloseTab opTabA: %v", err)
	}
	if len(closed.BindingCleanup.ClearedOperatorPlanKeys) != 1 || closed.BindingCleanup.ClearedOperatorPlanKeys[0] != "org-a:plan-alpha" {
		t.Fatalf("ClearedOperatorPlanKeys = %v, want [org-a:plan-alpha]", closed.BindingCleanup.ClearedOperatorPlanKeys)
	}
	if closed.BindingCleanup.DeletedIssueLinks != 1 {
		t.Fatalf("DeletedIssueLinks = %d, want 1", closed.BindingCleanup.DeletedIssueLinks)
	}

	listed, err := pbSvc.List(ctx)
	if err != nil {
		t.Fatalf("pbSvc.List after close: %v", err)
	}
	if len(listed.Bindings) != 2 {
		t.Fatalf("bindings len = %d, want 2", len(listed.Bindings))
	}
	if listed.Bindings[0].PlanKey != "org-a:plan-alpha" || listed.Bindings[0].OperatorTabID != "" {
		t.Fatalf("alpha binding after close = %+v, want empty operator_tab_id", listed.Bindings[0])
	}
	if listed.Bindings[1].PlanKey != "org-b:plan-beta" || listed.Bindings[1].OperatorTabID != opTabB {
		t.Fatalf("beta binding after close = %+v, want operator_tab_id=%s", listed.Bindings[1], opTabB)
	}
	if len(listed.IssueLinks) != 1 || listed.IssueLinks[0].IssueKey != "BET-1" {
		t.Fatalf("remaining issue links = %+v, want only BET-1", listed.IssueLinks)
	}

	// Retired opTabA must be rejected by SetOperator with TabNotFoundError{Retired: true}.
	_, err = pbSvc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   listed.Rev,
		PlanKey:       "org-a:plan-alpha",
		OperatorTabID: opTabA,
	})
	var tnf *planbindings.TabNotFoundError
	if !errors.As(err, &tnf) || !tnf.Retired {
		t.Fatalf("SetOperator on retired tab err = %v, want *TabNotFoundError{Retired: true}", err)
	}
}

func TestIncompatibleSchema_RefusedWithoutMutationAndReportedByPreflight(t *testing.T) {
	ctx := context.Background()
	for _, legacyVer := range []string{"1", "2", "4"} {
		t.Run("v"+legacyVer, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "state.db")
			db, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatalf("sql.Open: %v", err)
			}
			if _, err := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta VALUES ('schema_version', ?);`, legacyVer); err != nil {
				t.Fatalf("seed legacy meta: %v", err)
			}
			_ = db.Close()

			beforeBytes, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatalf("read before: %v", err)
			}
			beforeSum := sha256.Sum256(beforeBytes)

			store := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{})
			defer func() { _ = store.Close() }()

			_, err = store.HostID(ctx)
			var incompat *gridpages.IncompatibleSchemaError
			if !errors.As(err, &incompat) {
				t.Fatalf("HostID err = %v, want *IncompatibleSchemaError", err)
			}

			report := gridpages.EvaluateWriterPreflight(ctx, gridpages.WriterPreflightOptions{
				GridDir: dir,
			})
			if report.Status != gridpages.WriterPreflightIncompatibleSchema {
				t.Fatalf("preflight status = %q, want %q", report.Status, gridpages.WriterPreflightIncompatibleSchema)
			}
			wantProblem, wantRemedy := gridpages.DescribeUnusableStore(err, dbPath, "grid daemon stop", "grid daemon start")
			if len(report.Findings) != 1 || report.Findings[0].Detail != wantProblem || report.Findings[0].Remedy != wantRemedy {
				t.Fatalf("findings = %+v, want detail %q and remedy %q", report.Findings, wantProblem, wantRemedy)
			}

			afterBytes, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatalf("read after: %v", err)
			}
			if sha256.Sum256(afterBytes) != beforeSum {
				t.Fatalf("incompatible state.db was modified on refusal!")
			}
		})
	}
}
