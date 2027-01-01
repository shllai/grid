package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"grid/internal/config"
	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
)

// TestSHL206CutoverEndToEnd verifies the full integrated Grid Pages v2 cutover
// lifecycle against a disposable state.db fixture:
//   - Fresh schema v3 startup + /api/health api=2..2 & host_id reporting
//   - Read-only refusal of incompatible DB schema versions (v1/v2/v4) without mutation
//   - Strict HTTP 426 incompatible_api_version refusal on v1/v99 with zero mutation
//   - Top-left placement on a multi-pane Page for CLI / agent / plan launches
//   - Canonical tab_<12> & https://<fqdn>:8443/tab_<12> resolve + legacy ID rejection
//   - Two bound plans on one host -> move Operator Tab across Pages -> close Operator
//     Tab -> atomic single-tx binding cleanup while second plan & sibling Tabs survive
//   - Fresh-session restart continuity + zero leaked internal pane/engine keys
func TestSHL206CutoverEndToEnd(t *testing.T) {
	ctx := context.Background()

	// 1. Incompatible DB versions (v1, v2, v4) must be refused read-only without mutating bytes.
	for _, badVer := range []int{1, 2, 4} {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "state.db")
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open sqlite v%d: %v", badVer, err)
		}
		if _, err := rawDB.Exec(`PRAGMA user_version = ` + string(rune('0'+badVer))); err != nil {
			_ = rawDB.Close()
			t.Fatalf("set user_version=%d: %v", badVer, err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatalf("close raw db v%d: %v", badVer, err)
		}
		beforeBytes, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("read before v%d: %v", badVer, err)
		}
		st := gridpages.NewIntegratedStore(dir, gridpages.StoreOptions{DefaultName: "bad"})
		if _, err := st.ReadWorkspace(ctx); err == nil {
			_ = st.Close()
			t.Fatalf("expected incompatible schema v%d to be refused", badVer)
		}
		_ = st.Close()
		afterBytes, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("read after v%d: %v", badVer, err)
		}
		if string(beforeBytes) != string(afterBytes) {
			t.Fatalf("incompatible schema v%d state.db was mutated on refusal", badVer)
		}
	}

	// 2. Start integrated schema v3 store + PlanBindingsCoordinator + full HTTP router.
	stateRoot := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GRID_CANONICAL_URL", "https://cutover.ts.net:8443")

	startInstance := func() (*httptest.Server, *Server, context.CancelFunc) {
		instCtx, cancel := context.WithCancel(ctx)
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		r, srvObj := NewRouterAndServerWithOptions(instCtx, logger, config.Config{
			Host: "127.0.0.1",
			Port: 0,
		}, false, RouterOptions{ServerMode: ServerModeHeadless})
		st := gridpages.NewIntegratedStore(stateRoot, gridpages.StoreOptions{
			DefaultName:     "cutover-host",
			CanonicalOrigin: "https://cutover.ts.net:8443",
		})
		srvObj.InitGridService(st, nil)
		ts := httptest.NewServer(r)
		return ts, srvObj, cancel
	}

	srv, srvObj, cancel1 := startInstance()
	client := gridclient.New(gridclient.Options{
		Target: gridclient.Target{Origin: srv.URL},
	})

	// 3. Health reports API v2..2 and durable host_<12>.
	status, rawHealth := doV2Req(t, srv.URL, http.MethodGet, "/api/health", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/health = %d: %s", status, string(rawHealth))
	}
	var health struct {
		API struct {
			Current int `json:"current"`
			Min     int `json:"min"`
			Max     int `json:"max"`
		} `json:"api"`
		Host struct {
			ID string `json:"id"`
		} `json:"host"`
	}
	if err := json.Unmarshal(rawHealth, &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health.API.Current != 2 || health.API.Min != 2 || health.API.Max != 2 {
		t.Fatalf("unexpected health api = %+v", health.API)
	}
	if err := gridv2.ValidateHostID(health.Host.ID); err != nil {
		t.Fatalf("invalid health host id %q: %v", health.Host.ID, err)
	}
	hostID := health.Host.ID

	// 4. Incompatible API versions (v1, v99) are refused with HTTP 426 and zero mutation.
	ws0, err := client.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}
	if ws0.Workspace == nil || ws0.Workspace.SchemaVersion != 3 {
		t.Fatalf("expected schema_version=3 workspace, got %+v", ws0)
	}
	for _, badHeader := range []string{"1", "99"} {
		st, body := doV2Req(t, srv.URL, http.MethodPost, "/api/grid/pages",
			map[string]string{gridv2.HeaderAPIVersion: badHeader},
			gridv2.CreatePageReq{
				ExpectedRev: ws0.Workspace.Rev,
				Title:       "Blocked",
				Tab:         gridv2.NewTabSpec{Kind: gridv2.TabSettings, Title: "Blocked"},
			},
		)
		if st != http.StatusUpgradeRequired {
			t.Fatalf("X-Grid-Api-Version=%s expected 426, got %d (%s)", badHeader, st, string(body))
		}
	}
	wsAfter426, err := client.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("GetWorkspace after 426: %v", err)
	}
	if wsAfter426.Workspace.Rev != ws0.Workspace.Rev || len(wsAfter426.Workspace.PageOrder) != 0 {
		t.Fatalf("426 refusal mutated workspace: rev %d -> %d", ws0.Workspace.Rev, wsAfter426.Workspace.Rev)
	}

	// 5. Create Page 1 (with 2 horizontal split Panes so top-left Pane != right Pane)
	// and Page 2; verify top-left placement lands strictly in top-left Pane.
	p1Resp, err := client.CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: wsAfter426.Workspace.Rev,
		Title:       "Page Alpha",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Root Left", Webview: &gridv2.WebviewTabSpec{URL: "https://example.test/left"}},
	})
	if err != nil {
		t.Fatalf("CreatePage P1: %v", err)
	}
	page1ID := p1Resp.Page.ID
	rootLeftTabID := p1Resp.Tab.ID

	splitResp, err := client.SplitTab(ctx, rootLeftTabID, gridv2.SplitTabReq{
		ExpectedRev: p1Resp.Workspace.Rev,
		Dir:         gridv2.SplitHorizontal,
		Side:        gridv2.SplitAfter,
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Right Pane", Webview: &gridv2.WebviewTabSpec{URL: "https://example.test/right"}},
	})
	if err != nil {
		t.Fatalf("SplitTab P1: %v", err)
	}
	rightTabID := splitResp.Tab.ID
	topLeftPaneBefore := topLeftPaneID(splitResp.Page.Layout)
	rightPaneBefore := findTabPaneID(splitResp.Page.Layout, rightTabID)
	if topLeftPaneBefore == "" || rightPaneBefore == "" || topLeftPaneBefore == rightPaneBefore {
		t.Fatalf("expected distinct top-left (%q) and right (%q) panes", topLeftPaneBefore, rightPaneBefore)
	}

	// Top-left launch while focus is on the right Pane MUST still land in top-left Pane.
	opAResp, err := srvObj.GridService().Store().CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: splitResp.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: page1ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Operator Alpha"},
	}, gridpages.TerminalBinding{TerminalID: 201, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreateTab opA top_left: %v", err)
	}
	opATabID := opAResp.Tab.ID
	if gotPane := findTabPaneID(opAResp.Page.Layout, opATabID); gotPane != topLeftPaneBefore {
		t.Fatalf("top_left launch landed in pane %q, want top-left pane %q", gotPane, topLeftPaneBefore)
	}

	// Sibling issue Tab on Page 1 + Page 2 with Operator Beta & Issue Beta.
	workAResp, err := client.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: opAResp.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: page1ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Issue SHL-101", Webview: &gridv2.WebviewTabSpec{URL: "https://example.test/101"}},
	})
	if err != nil {
		t.Fatalf("CreateTab workA: %v", err)
	}
	workATabID := workAResp.Tab.ID

	p2Resp, err := srvObj.GridService().Store().CreatePage(ctx, gridv2.CreatePageReq{
		ExpectedRev: workAResp.Workspace.Rev,
		Title:       "Page Beta",
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabTerminal, Title: "Operator Beta"},
	}, gridpages.TerminalBinding{TerminalID: 202, LastIncarnation: 1})
	if err != nil {
		t.Fatalf("CreatePage P2: %v", err)
	}
	page2ID := p2Resp.Page.ID
	opBTabID := p2Resp.Tab.ID

	workBResp, err := client.CreateTab(ctx, gridv2.CreateTabReq{
		ExpectedRev: p2Resp.Workspace.Rev,
		Placement:   gridv2.TabPlacement{Mode: gridv2.PlacementTopLeft, PageID: page2ID},
		Tab:         gridv2.NewTabSpec{Kind: gridv2.TabWebview, Title: "Issue SHL-202", Webview: &gridv2.WebviewTabSpec{URL: "https://example.test/202"}},
	})
	if err != nil {
		t.Fatalf("CreateTab workB: %v", err)
	}
	workBTabID := workBResp.Tab.ID

	// 6. Canonical addressing: bare tab_<12> and https://<fqdn>:8443/tab_<12> resolve identically;
	// legacy ws_/stk_/sfc_/res_/pane_ are rejected.
	canonicalURL := "https://cutover.ts.net:8443/" + opATabID
	resBare, err := client.Resolve(ctx, opATabID)
	if err != nil {
		t.Fatalf("Resolve bare: %v", err)
	}
	resURL, err := client.Resolve(ctx, canonicalURL)
	if err != nil {
		t.Fatalf("Resolve URL: %v", err)
	}
	if resBare.TabID != opATabID || resURL.TabID != opATabID || resBare.HostID != hostID || resURL.PageID != page1ID {
		t.Fatalf("canonical resolve mismatch: bare=%+v url=%+v", resBare, resURL)
	}
	for _, bad := range []string{"ws_y8m4k2qx7n3p", "stk_3mx8k4qp9w2d", "sfc_7kf3m9x2qp4d", "res_7kf3m9x2qp4d", "pane_01JXYZ00000000000000000001"} {
		if _, err := client.Resolve(ctx, bad); err == nil {
			t.Fatalf("expected legacy/internal target %q to be rejected", bad)
		}
	}

	// 7. Bind two plans on this host (Plan A -> opATabID, Plan B -> opBTabID) and
	// attach issue links directly inside the same SQLite state.db via PlanBindings.
	rev := workBResp.Workspace.Rev
	bindA, err := client.BindHostPlan(ctx, gridv2.BindPlanReq{
		ExpectedRev:   rev,
		PlanKey:       "shllai:plan-alpha",
		OperatorTabID: opATabID,
		OperatorRoot:  "/tmp/alpha",
	})
	if err != nil {
		t.Fatalf("BindHostPlan A: %v", err)
	}
	rev = bindA.Rev

	bindB, err := client.BindHostPlan(ctx, gridv2.BindPlanReq{
		ExpectedRev:   rev,
		PlanKey:       "shllai:plan-beta",
		OperatorTabID: opBTabID,
		OperatorRoot:  "/tmp/beta",
	})
	if err != nil {
		t.Fatalf("BindHostPlan B: %v", err)
	}
	rev = bindB.Rev

	_, rev, _, err = srvObj.PlanBindingsService().LinkIssueTab(ctx, rev, "", gridv2.PlanIssueLink{
		PlanKey:  "shllai:plan-alpha",
		IssueKey: "SHL-101",
		TabID:    workATabID,
		Role:     "agent",
	})
	if err != nil {
		t.Fatalf("LinkIssueTab A: %v", err)
	}
	_, rev, _, err = srvObj.PlanBindingsService().LinkIssueTab(ctx, rev, "", gridv2.PlanIssueLink{
		PlanKey:  "shllai:plan-beta",
		IssueKey: "SHL-202",
		TabID:    workBTabID,
		Role:     "agent",
	})
	if err != nil {
		t.Fatalf("LinkIssueTab B: %v", err)
	}

	// 8. Move Operator Alpha from Page 1 to Page 2, then close Operator Alpha ->
	// atomic single-tx cleanup clears Plan A's operator_tab_id while Plan B & siblings survive.
	moveResp, err := client.MoveTab(ctx, opATabID, gridv2.MoveTabReq{
		ExpectedRev: rev,
		Target:      gridv2.TabMoveTarget{Mode: gridv2.MovePageTopLeft, TargetPageID: page2ID},
	})
	if err != nil {
		t.Fatalf("MoveTab opA -> P2: %v", err)
	}
	if moveResp.Tab.ID != opATabID || moveResp.Tab.PageID != page2ID {
		t.Fatalf("expected opA (%s) on %s, got tab=%+v", opATabID, page2ID, moveResp.Tab)
	}
	if moveResp.SourcePageID != page1ID || moveResp.SourcePageRemoved || moveResp.TargetPageID != page2ID || moveResp.IdempotentReplay {
		t.Fatalf("unexpected MoveTabResp metadata: source=%q removed=%v target=%q replay=%v",
			moveResp.SourcePageID, moveResp.SourcePageRemoved, moveResp.TargetPageID, moveResp.IdempotentReplay)
	}
	rev = moveResp.Workspace.Rev

	closeResp, err := client.CloseTab(ctx, opATabID, gridv2.CloseTabReq{
		ExpectedRev: rev,
	})
	if err != nil {
		t.Fatalf("CloseTab opA: %v", err)
	}
	if len(closeResp.BindingCleanup.ClearedOperatorPlanKeys) != 1 || closeResp.BindingCleanup.ClearedOperatorPlanKeys[0] != "shllai:plan-alpha" {
		t.Fatalf("expected atomic cleanup of shllai:plan-alpha, got %+v", closeResp.BindingCleanup)
	}
	if _, exists := closeResp.Workspace.Tabs[opATabID]; exists {
		t.Fatalf("closed opA %s still present in workspace", opATabID)
	}
	for _, survivor := range []string{rootLeftTabID, rightTabID, workATabID, opBTabID, workBTabID} {
		if _, ok := closeResp.Workspace.Tabs[survivor]; !ok {
			t.Fatalf("sibling survivor tab %s disappeared after closing opA", survivor)
		}
	}

	// Verify no forbidden private/legacy keys leak in GET /api/grid/workspace.
	stWS, rawWS := doV2Req(t, srv.URL, http.MethodGet, "/api/grid/workspace", nil, nil)
	if stWS != http.StatusOK {
		t.Fatalf("GET /api/grid/workspace = %d: %s", stWS, string(rawWS))
	}
	assertNoForbiddenKeys(t, "GET /api/grid/workspace", rawWS, []string{
		"engine_id", "terminal_id", "gmux_id", "mux_id", "surface_id", "stack_id", "resource_id",
	})

	// 9. Fresh-session restart: close server + store, reopen same state.db, verify durability.
	finalRev := closeResp.Workspace.Rev
	srv.Close()
	cancel1()
	_ = srvObj.gridService.Close()

	srv2, srvObj2, cancel2 := startInstance()
	defer func() {
		srv2.Close()
		cancel2()
		_ = srvObj2.gridService.Close()
	}()
	client2 := gridclient.New(gridclient.Options{
		Target: gridclient.Target{Origin: srv2.URL},
	})

	wsReloaded, err := client2.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("GetWorkspace after restart: %v", err)
	}
	if wsReloaded.Workspace.HostID != hostID || wsReloaded.Workspace.Rev != finalRev {
		t.Fatalf("restart continuity broken: host %q vs %q, rev %d vs %d",
			wsReloaded.Workspace.HostID, hostID, wsReloaded.Workspace.Rev, finalRev)
	}
	pbAfter, err := client2.ListHostPlanBindings(ctx)
	if err != nil {
		t.Fatalf("ListHostPlanBindings after restart: %v", err)
	}
	bindingsByPlan := make(map[string]gridv2.PlanBinding, len(pbAfter.Bindings))
	for _, b := range pbAfter.Bindings {
		bindingsByPlan[b.PlanKey] = b
	}
	if bA, ok := bindingsByPlan["shllai:plan-alpha"]; !ok || bA.OperatorTabID != "" {
		t.Fatalf("Plan A should remain bound with cleared operator_tab_id after restart, got %+v", bA)
	}
	if bB, ok := bindingsByPlan["shllai:plan-beta"]; !ok || bB.OperatorTabID != opBTabID {
		t.Fatalf("Plan B should survive restart with operator_tab_id=%s, got %+v", opBTabID, bB)
	}
	if len(pbAfter.IssueLinks) != 2 {
		t.Fatalf("expected both issue links (SHL-101 on workA, SHL-202 on workB) to survive, got %+v", pbAfter.IssueLinks)
	}
}

func topLeftPaneID(node *gridv2.LayoutNode) string {
	for node != nil {
		if node.Type == gridv2.LayoutPane {
			return node.ID
		}
		if len(node.Children) == 0 {
			return ""
		}
		node = node.Children[0]
	}
	return ""
}

func findTabPaneID(node *gridv2.LayoutNode, tabID string) string {
	if node == nil {
		return ""
	}
	switch node.Type {
	case gridv2.LayoutPane:
		for _, id := range node.TabIDs {
			if id == tabID {
				return node.ID
			}
		}
	case gridv2.LayoutSplit:
		for _, child := range node.Children {
			if found := findTabPaneID(child, tabID); found != "" {
				return found
			}
		}
	}
	return ""
}
