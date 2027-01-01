package gridpages_test

import (
	"context"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func TestStoreOps_MultiViewPlanTabViewportsAndClosePreservesBindings(t *testing.T) {
	ctx := context.Background()
	st := gridpages.NewIntegratedStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "aws-01",
		CanonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
	})
	t.Cleanup(func() { _ = st.Close() })

	pbSvc := planbindings.NewService(gridpages.NewPlanBindingsCoordinator(st))

	// Seed Page with Operator terminal Tab and Worker terminal Tab.
	p1, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Release",
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Operator",
			Role:  "operator",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"},
			},
		},
	}, gridpages.TerminalBinding{TerminalID: 201, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreatePage Operator: %v", err)
	}
	opTabID := p1.Tab.ID

	workerResp, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p1.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: p1.Page.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabTerminal,
			Title: "Worker",
			Terminal: &gridv2.TerminalTabSpec{
				Spawn: &gridv2.TerminalSpawnSpec{Cwd: "/tmp"},
			},
		},
	}, gridpages.TerminalBinding{TerminalID: 202, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreateTab Worker: %v", err)
	}

	// Bind plan to Operator Tab and link an issue to Worker Tab.
	bResp, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   workerResp.Workspace.Rev,
		OpID:          "op_bind_multi",
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: opTabID,
		OperatorRoot:  "/tmp/grid",
	})
	if err != nil {
		t.Fatalf("Bind plan: %v", err)
	}

	_, revAfterLink, _, err := pbSvc.LinkIssueTab(ctx, bResp.Rev, "op_link_worker", gridv2.PlanIssueLink{
		PlanKey:  "shllai:960a9fcf1722",
		IssueKey: "SHL-188",
		TabID:    workerResp.Tab.ID,
		Role:     "build",
	})
	if err != nil {
		t.Fatalf("LinkIssueTab: %v", err)
	}

	// Open TWO read-many Plan Tabs referencing the exact same project_ref.
	planTabA, err := st.SplitTab(ctx, opTabID, gridv2.SplitTabReq{
		ExpectedRev: revAfterLink,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Grid Pages (A)",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport: &gridv2.PlanTabViewport{
					Mode:    gridv2.PlanViewportDAG,
					PanX:    12,
					PanY:    24,
					Zoom:    1.0,
					Filters: map[string]string{"bucket": "AI_RUNNING"},
				},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("SplitTab planTabA: %v", err)
	}

	planTabB, err := st.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: planTabA.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTabPane, AnchorTabID: planTabA.Tab.ID},
		Tab: gridv2.NewTabSpec{
			Kind:  gridv2.TabPlan,
			Title: "Grid Pages (B)",
			Plan: &gridv2.PlanTabSpec{
				ProjectRef: "shllai:960a9fcf1722",
				Viewport: &gridv2.PlanTabViewport{
					Mode:    gridv2.PlanViewportDAG,
					PanX:    -90,
					PanY:    40,
					Zoom:    0.75,
					Filters: map[string]string{"bucket": "DONE"},
				},
			},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreateTab planTabB: %v", err)
	}

	// Update planTabA viewport independently; verify planTabB remains unchanged.
	updatedA, err := st.UpdateTab(ctx, planTabA.Tab.ID, gridv2.UpdateTabReq{
		ExpectedRev: planTabB.Workspace.Rev,
		Viewport: &gridv2.PlanTabViewport{
			Mode: gridv2.PlanViewportList,
			PanX: 240,
			PanY: -80,
			Zoom: 1.35,
			Filters: map[string]string{
				"bucket":        "HITL_ACTIONABLE",
				"show_canceled": "true",
			},
		},
	})
	if err != nil {
		t.Fatalf("UpdateTab planTabA: %v", err)
	}

	doc, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	gotA := doc.Tabs[planTabA.Tab.ID].Plan.Viewport
	gotB := doc.Tabs[planTabB.Tab.ID].Plan.Viewport
	if gotA.Mode != gridv2.PlanViewportList || gotA.PanX != 240 || gotA.PanY != -80 || gotA.Zoom != 1.35 ||
		gotA.Filters["bucket"] != "HITL_ACTIONABLE" || gotA.Filters["show_canceled"] != "true" {
		t.Fatalf("unexpected planTabA viewport: %+v", gotA)
	}
	if gotB.Mode != gridv2.PlanViewportDAG || gotB.PanX != -90 || gotB.PanY != 40 || gotB.Zoom != 0.75 ||
		gotB.Filters["bucket"] != "DONE" || gotB.Filters["show_canceled"] != "" {
		t.Fatalf("planTabB viewport was mutated unexpectedly: %+v", gotB)
	}

	// Close ALL open Plan view Tabs without confirm_active_work -> bindings, issue links, and Operator stay intact.
	closedA, _, err := st.CloseTab(ctx, planTabA.Tab.ID, gridv2.CloseTabReq{
		ExpectedRev: updatedA.Workspace.Rev,
	})
	if err != nil {
		t.Fatalf("CloseTab planTabA: %v", err)
	}
	closedB, _, err := st.CloseTab(ctx, planTabB.Tab.ID, gridv2.CloseTabReq{
		ExpectedRev: closedA.Workspace.Rev,
	})
	if err != nil {
		t.Fatalf("CloseTab planTabB: %v", err)
	}

	if len(closedB.BindingCleanup.ClearedOperatorPlanKeys) != 0 || closedB.BindingCleanup.DeletedIssueLinks != 0 {
		t.Fatalf("closing plan view tabs must not clear operator or issue links: %+v", closedB.BindingCleanup)
	}
	for _, id := range []string{planTabA.Tab.ID, planTabB.Tab.ID} {
		if _, exists := closedB.Workspace.Tabs[id]; exists {
			t.Fatalf("closed plan tab %s still present", id)
		}
	}
	if _, opStillThere := closedB.Workspace.Tabs[opTabID]; !opStillThere {
		t.Fatalf("operator tab %s disappeared after closing plan tabs", opTabID)
	}

	listResp, err := pbSvc.List(ctx)
	if err != nil {
		t.Fatalf("pbSvc.List: %v", err)
	}
	if len(listResp.Bindings) != 1 || listResp.Bindings[0].OperatorTabID != opTabID {
		t.Fatalf("plan binding or operator changed after closing all plan tabs: %+v", listResp.Bindings)
	}
	if len(listResp.IssueLinks) != 1 || listResp.IssueLinks[0].IssueKey != "SHL-188" || listResp.IssueLinks[0].TabID != workerResp.Tab.ID {
		t.Fatalf("plan_issue_links changed after closing all plan tabs: %+v", listResp.IssueLinks)
	}
}

func TestStoreOps_SettingsTabSectionsPersistenceAndClose(t *testing.T) {
	ctx := context.Background()
	st := gridpages.NewStore(t.TempDir(), gridpages.StoreOptions{
		DefaultName:     "settings-host",
		CanonicalOrigin: "https://hk-aws-01.bat-ordinal.ts.net",
	})
	t.Cleanup(func() { _ = st.Close() })

	created, err := st.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: 1,
		Title:       "Settings",
		Tab: gridv2.NewTabSpec{
			Kind:     gridv2.TabSettings,
			Title:    "Settings",
			Settings: &gridv2.SettingsTabSpec{Section: "general"},
		},
	}, gridpages.TerminalBinding{})
	if err != nil {
		t.Fatalf("CreatePage settings: %v", err)
	}

	rev := created.Workspace.Rev
	sections := []string{"general", "appearance", "agents", "hosts", "shortcuts", "all"}
	for _, sec := range sections {
		secCopy := sec
		upd, err := st.UpdateTab(ctx, created.Tab.ID, gridv2.UpdateTabReq{
			ExpectedRev: rev,
			Section:     &secCopy,
		})
		if err != nil {
			t.Fatalf("UpdateTab section %q: %v", sec, err)
		}
		if upd.Tab.Settings == nil || upd.Tab.Settings.Section != sec {
			t.Fatalf("section = %+v, want %q", upd.Tab.Settings, sec)
		}
		rev = upd.Workspace.Rev
	}

	doc, err := st.ReadWorkspace(ctx)
	if err != nil {
		t.Fatalf("ReadWorkspace: %v", err)
	}
	if doc.Tabs[created.Tab.ID].Settings.Section != "all" {
		t.Fatalf("persisted section = %q, want all", doc.Tabs[created.Tab.ID].Settings.Section)
	}

	closed, _, err := st.CloseTab(ctx, created.Tab.ID, gridv2.CloseTabReq{ExpectedRev: rev})
	if err != nil {
		t.Fatalf("CloseTab settings: %v", err)
	}
	if closed.ClosedTabID != created.Tab.ID || closed.ClosedPageID != created.Page.ID {
		t.Fatalf("unexpected close response: %+v", closed)
	}
}
