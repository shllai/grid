package planbindings

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"grid/internal/gridv2"
)

func newTestHostAndService(t *testing.T) (*SQLiteHost, *Service, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	hostID := "host_y8m4k2qx7n3p"
	clock := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}
	host, err := OpenSQLiteHost(dbPath, WithHostID(hostID), WithSQLiteClock(nowFn))
	if err != nil {
		t.Fatalf("OpenSQLiteHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	svc := NewService(host, WithClock(nowFn))
	return host, svc, dbPath
}

func TestMultiplePlansOnOneHostWithAndWithoutOperatorTabsAndPersistence(t *testing.T) {
	ctx := context.Background()
	host, svc, dbPath := newTestHostAndService(t)

	pageA := "pg_3mx8k4qp9w2d"
	paneA := "pane_01JXYZ00000000000000000001"
	opTabA := "tab_7kf3m9x2qp4d"
	opTabC := "tab_9fx2r6m3vw7b"
	if err := host.AddTab(ctx, opTabA, pageA, paneA); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, opTabC, pageA, paneA); err != nil {
		t.Fatal(err)
	}

	// Bind Plan A WITH Operator Tab.
	resA, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   1,
		OpID:          "op_bind_a",
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: opTabA,
		OperatorRoot:  "/repo/grid",
	})
	if err != nil {
		t.Fatalf("Bind Plan A: %v", err)
	}
	if resA.Rev != 2 || resA.Binding.OperatorTabID != opTabA || resA.Binding.OperatorRoot != "/repo/grid" {
		t.Fatalf("unexpected resA: %+v", resA)
	}

	// Bind Plan B WITHOUT Operator Tab.
	resB, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:  resA.Rev,
		OpID:         "op_bind_b",
		PlanKey:      "acme-eng:plan-alpha-2026",
		OperatorRoot: "/repo/alpha",
	})
	if err != nil {
		t.Fatalf("Bind Plan B: %v", err)
	}
	if resB.Rev != 3 || resB.Binding.OperatorTabID != "" || len(resB.Bindings) != 2 {
		t.Fatalf("unexpected resB: %+v", resB)
	}

	// Bind Plan C WITH its own Operator Tab.
	resC, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   resB.Rev,
		PlanKey:       "other-org:960a9fcf1722",
		OperatorTabID: opTabC,
		OperatorRoot:  "/repo/other",
	})
	if err != nil {
		t.Fatalf("Bind Plan C (same project slug in different org): %v", err)
	}
	if resC.Rev != 4 || len(resC.Bindings) != 3 {
		t.Fatalf("unexpected resC: %+v", resC)
	}

	// Duplicate bind returns ErrPlanAlreadyBound (409 plan_already_bound).
	_, err = svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: resC.Rev,
		PlanKey:     "shllai:960a9fcf1722",
	})
	if !errors.Is(err, ErrPlanAlreadyBound) {
		t.Fatalf("duplicate bind err = %v, want ErrPlanAlreadyBound", err)
	}
	status, apiErr := MapAPIError(err)
	if status != http.StatusConflict || apiErr.Code != gridv2.ErrCodePlanAlreadyBound || apiErr.PlanKey != "shllai:960a9fcf1722" {
		t.Fatalf("duplicate bind APIError = (%d, %+v)", status, apiErr)
	}

	// Close and reopen SQLite DB to prove full durability across restarts.
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	host2, err := OpenSQLiteHost(dbPath)
	if err != nil {
		t.Fatalf("reopen SQLiteHost: %v", err)
	}
	t.Cleanup(func() { _ = host2.Close() })
	svc2 := NewService(host2)

	listed, err := svc2.List(ctx)
	if err != nil {
		t.Fatalf("List after reopen: %v", err)
	}
	if listed.HostID != "host_y8m4k2qx7n3p" || listed.Rev != 4 || len(listed.Bindings) != 3 {
		t.Fatalf("List after reopen = %+v", listed)
	}

	keys, err := svc2.ListBoundPlanKeys(ctx)
	if err != nil {
		t.Fatalf("ListBoundPlanKeys: %v", err)
	}
	if len(keys) != 3 {
		t.Fatalf("ListBoundPlanKeys len = %d, want 3 (including plan without Operator Tab)", len(keys))
	}
}

func TestScopedUnbindAndPlanScopedIssueLinks(t *testing.T) {
	ctx := context.Background()
	host, svc, _ := newTestHostAndService(t)

	pageA := "pg_3mx8k4qp9w2d"
	paneA := "pane_01JXYZ00000000000000000001"
	tabA := "tab_7kf3m9x2qp4d"
	tabB := "tab_4vn8p2w6ry9z"
	if err := host.AddTab(ctx, tabA, pageA, paneA); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, tabB, pageA, paneA); err != nil {
		t.Fatal(err)
	}

	r1, err := svc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: 1, PlanKey: "org-a:plan-1", OperatorTabID: tabA})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r1.Rev, PlanKey: "org-b:plan-1", OperatorTabID: tabB})
	if err != nil {
		t.Fatal(err)
	}

	// Same issue key ENG-42 linked in BOTH org-a:plan-1 and org-b:plan-1.
	_, rev, _, err := svc.LinkIssueTab(ctx, r2.Rev, "", gridv2.PlanIssueLink{
		PlanKey: "org-a:plan-1", IssueKey: "ENG-42", TabID: tabA, Role: "worker",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, rev, _, err = svc.LinkIssueTab(ctx, rev, "", gridv2.PlanIssueLink{
		PlanKey: "org-b:plan-1", IssueKey: "ENG-42", TabID: tabB, Role: "worker",
	})
	if err != nil {
		t.Fatal(err)
	}

	linksA, err := svc.ListIssueLinks(ctx, "org-a:plan-1")
	if err != nil || len(linksA) != 1 || linksA[0].TabID != tabA {
		t.Fatalf("linksA = (%+v, %v)", linksA, err)
	}
	linksB, err := svc.ListIssueLinks(ctx, "org-b:plan-1")
	if err != nil || len(linksB) != 1 || linksB[0].TabID != tabB {
		t.Fatalf("linksB = (%+v, %v)", linksB, err)
	}

	// Scoped unbind of org-a:plan-1 removes ONLY org-a:plan-1 and its issue links.
	ub, err := svc.Unbind(ctx, gridv2.UnbindPlanReq{
		ExpectedRev: rev,
		OpID:        "op_unbind_a",
		PlanKey:     "org-a:plan-1",
	})
	if err != nil {
		t.Fatalf("Unbind org-a:plan-1: %v", err)
	}
	if ub.UnboundPlanKey != "org-a:plan-1" || len(ub.Bindings) != 1 || ub.Bindings[0].PlanKey != "org-b:plan-1" {
		t.Fatalf("unexpected unbind resp: %+v", ub)
	}

	// org-a links gone, org-b links and binding intact, and BOTH Tabs still active.
	listed, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Bindings) != 1 || listed.Bindings[0].OperatorTabID != tabB {
		t.Fatalf("remaining bindings = %+v", listed.Bindings)
	}
	if len(listed.IssueLinks) != 1 || listed.IssueLinks[0].PlanKey != "org-b:plan-1" || listed.IssueLinks[0].TabID != tabB {
		t.Fatalf("remaining issue links = %+v", listed.IssueLinks)
	}
	if _, _, ok, err := host.TabLocation(ctx, tabA); err != nil || !ok {
		t.Fatalf("expected tabA to remain alive after unbind, ok=%v err=%v", ok, err)
	}

	// Unbinding an already-unbound plan returns 404 not_found.
	_, err = svc.Unbind(ctx, gridv2.UnbindPlanReq{ExpectedRev: ub.Rev, PlanKey: "org-a:plan-1"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeat unbind err = %v, want ErrNotFound", err)
	}
	status, apiErr := MapAPIError(err)
	if status != http.StatusNotFound || apiErr.Code != gridv2.ErrCodeNotFound || apiErr.PlanKey != "org-a:plan-1" {
		t.Fatalf("repeat unbind APIError = (%d, %+v)", status, apiErr)
	}
}

func TestUnknownRetiredAndForeignTabRejection(t *testing.T) {
	ctx := context.Background()
	host, svc, _ := newTestHostAndService(t)

	pageA := "pg_3mx8k4qp9w2d"
	paneA := "pane_01JXYZ00000000000000000001"
	ownedTab := "tab_7kf3m9x2qp4d"
	retiredTab := "tab_8cj5t3b7hm2e"
	unknownTab := "tab_5dq9g4k8ns3a"
	foreignTab := "tab_9fx2r6m3vw7b"
	otherHostID := "host_9p3n7xq2k4m8"

	if err := host.AddTab(ctx, ownedTab, pageA, paneA); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, retiredTab, pageA, paneA); err != nil {
		t.Fatal(err)
	}
	if err := host.RegisterForeignTab(ctx, foreignTab, otherHostID); err != nil {
		t.Fatal(err)
	}
	_, rev, err := host.CloseTab(ctx, retiredTab)
	if err != nil {
		t.Fatal(err)
	}

	// Bind with unknown Tab -> 404 not_found (retired=false).
	_, err = svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: unknownTab,
	})
	status, apiErr := MapAPIError(err)
	if status != http.StatusNotFound || apiErr.Code != gridv2.ErrCodeNotFound || apiErr.TabID != unknownTab || apiErr.Retired {
		t.Fatalf("unknown tab bind = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// Bind with retired Tab -> 404 not_found (retired=true).
	_, err = svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: retiredTab,
	})
	status, apiErr = MapAPIError(err)
	if status != http.StatusNotFound || apiErr.Code != gridv2.ErrCodeNotFound || apiErr.TabID != retiredTab || !apiErr.Retired {
		t.Fatalf("retired tab bind = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// Bind with foreign Tab -> 422 foreign_tab.
	_, err = svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: foreignTab,
	})
	status, apiErr = MapAPIError(err)
	if status != http.StatusUnprocessableEntity || apiErr.Code != gridv2.ErrCodeForeignTab || apiErr.TabID != foreignTab {
		t.Fatalf("foreign tab bind = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// Valid bind without operator, then test SetOperator rejection cases.
	bound, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: rev,
		PlanKey:     "shllai:960a9fcf1722",
	})
	if err != nil {
		t.Fatal(err)
	}

	// SetOperator with mismatched target_host_id -> 422 foreign_tab.
	_, err = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   bound.Rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: ownedTab,
		TargetHostID:  otherHostID,
	})
	status, apiErr = MapAPIError(err)
	if status != http.StatusUnprocessableEntity || apiErr.Code != gridv2.ErrCodeForeignTab || apiErr.TargetHostID != otherHostID {
		t.Fatalf("mismatched target_host_id = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// SetOperator with foreign Tab -> 422 foreign_tab.
	_, err = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   bound.Rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: foreignTab,
	})
	status, apiErr = MapAPIError(err)
	if status != http.StatusUnprocessableEntity || apiErr.Code != gridv2.ErrCodeForeignTab || apiErr.TabID != foreignTab {
		t.Fatalf("foreign tab set operator = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// SetOperator with unknown Tab -> 404 not_found.
	_, err = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   bound.Rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: unknownTab,
	})
	status, apiErr = MapAPIError(err)
	if status != http.StatusNotFound || apiErr.Code != gridv2.ErrCodeNotFound || apiErr.TabID != unknownTab {
		t.Fatalf("unknown tab set operator = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// SetOperator with owned Tab succeeds, and clearing with "" succeeds.
	assigned, err := svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   bound.Rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: ownedTab,
		TargetHostID:  "host_y8m4k2qx7n3p",
	})
	if err != nil || assigned.Binding.OperatorTabID != ownedTab {
		t.Fatalf("assign operator = (%+v, %v)", assigned, err)
	}
	cleared, err := svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   assigned.Rev,
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: "",
	})
	if err != nil || cleared.Binding.OperatorTabID != "" {
		t.Fatalf("clear operator = (%+v, %v)", cleared, err)
	}

	// LinkIssueTab also rejects foreign/unknown/retired Tabs.
	_, _, _, err = svc.LinkIssueTab(ctx, cleared.Rev, "", gridv2.PlanIssueLink{
		PlanKey: "shllai:960a9fcf1722", IssueKey: "SHL-203", TabID: foreignTab,
	})
	if !errors.Is(err, ErrForeignTab) {
		t.Fatalf("LinkIssueTab foreign err = %v, want ErrForeignTab", err)
	}
}

func TestMoveStabilityAndAtomicTabCloseCleanupWithRollback(t *testing.T) {
	ctx := context.Background()
	host, svc, _ := newTestHostAndService(t)

	pageA := "pg_3mx8k4qp9w2d"
	pageB := "pg_6rv2t8yn4h5c"
	pane1 := "pane_01JXYZ00000000000000000001"
	pane2 := "pane_01JXYZ00000000000000000002"
	closingTab := "tab_7kf3m9x2qp4d"
	siblingTab := "tab_4vn8p2w6ry9z"

	if err := host.AddTab(ctx, closingTab, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, siblingTab, pageA, pane1); err != nil {
		t.Fatal(err)
	}

	// Plan A & Plan B share closingTab as Operator; Plan C uses siblingTab.
	r1, err := svc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: 1, PlanKey: "org-a:plan-a", OperatorTabID: closingTab})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r1.Rev, PlanKey: "org-b:plan-b", OperatorTabID: closingTab})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := svc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r2.Rev, PlanKey: "org-c:plan-c", OperatorTabID: siblingTab})
	if err != nil {
		t.Fatal(err)
	}

	// Link issues on closingTab (2 links across 2 plans) and siblingTab (1 link).
	_, rev, _, err := svc.LinkIssueTab(ctx, r3.Rev, "", gridv2.PlanIssueLink{
		PlanKey: "org-a:plan-a", IssueKey: "SHL-203", TabID: closingTab, Role: "operator",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, rev, _, err = svc.LinkIssueTab(ctx, rev, "", gridv2.PlanIssueLink{
		PlanKey: "org-b:plan-b", IssueKey: "ENG-9", TabID: closingTab, Role: "worker",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, rev, _, err = svc.LinkIssueTab(ctx, rev, "", gridv2.PlanIssueLink{
		PlanKey: "org-a:plan-a", IssueKey: "SHL-204", TabID: siblingTab, Role: "worker",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Move closingTab across Page and Pane: operator_tab_id and plan_issue_links stay completely stable!
	revAfterMove, err := host.MoveTab(ctx, closingTab, pageB, pane2)
	if err != nil {
		t.Fatalf("MoveTab: %v", err)
	}
	if revAfterMove != rev+1 {
		t.Fatalf("rev after move = %d, want %d", revAfterMove, rev+1)
	}
	pg, pn, ok, err := host.TabLocation(ctx, closingTab)
	if err != nil || !ok || pg != pageB || pn != pane2 {
		t.Fatalf("TabLocation after move = (%q, %q, %v, %v)", pg, pn, ok, err)
	}
	listedAfterMove, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range listedAfterMove.Bindings {
		if (b.PlanKey == "org-a:plan-a" || b.PlanKey == "org-b:plan-b") && b.OperatorTabID != closingTab {
			t.Fatalf("operator_tab_id changed on move for %s: %+v", b.PlanKey, b)
		}
	}
	if len(listedAfterMove.IssueLinks) != 3 {
		t.Fatalf("issue links count after move = %d, want 3", len(listedAfterMove.IssueLinks))
	}

	// Atomic rollback test: inject failure after CleanupTabBindingsTx inside the same SQLite tx.
	rollbackSentinel := errors.New("simulated close failure before commit")
	_, _, err = host.CloseTabWithHook(ctx, closingTab, func(_ context.Context, _ gridv2.SQLTx) error {
		return rollbackSentinel
	})
	if !errors.Is(err, rollbackSentinel) {
		t.Fatalf("CloseTabWithHook err = %v, want %v", err, rollbackSentinel)
	}

	// Verify rollback left Tab active AND left ALL operator assignments and issue links untouched!
	if _, _, ok, err := host.TabLocation(ctx, closingTab); err != nil || !ok {
		t.Fatalf("closingTab disappeared after rolled-back close: ok=%v err=%v", ok, err)
	}
	afterRollback, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterRollback.Rev != revAfterMove {
		t.Fatalf("rev changed on rollback: got %d want %d", afterRollback.Rev, revAfterMove)
	}
	if len(afterRollback.IssueLinks) != 3 {
		t.Fatalf("issue links lost on rollback: %+v", afterRollback.IssueLinks)
	}
	for _, b := range afterRollback.Bindings {
		if (b.PlanKey == "org-a:plan-a" || b.PlanKey == "org-b:plan-b") && b.OperatorTabID != closingTab {
			t.Fatalf("operator_tab_id lost on rollback for %s: %+v", b.PlanKey, b)
		}
	}

	// Now commit CloseTab: clears ONLY closingTab's operator assignments and links,
	// preserving all 3 plan bindings, Plan C's operator, and siblingTab's link!
	cleanup, revAfterClose, err := host.CloseTab(ctx, closingTab)
	if err != nil {
		t.Fatalf("CloseTab commit: %v", err)
	}
	if revAfterClose != revAfterMove+1 {
		t.Fatalf("revAfterClose = %d, want %d", revAfterClose, revAfterMove+1)
	}
	wantCleared := []string{"org-a:plan-a", "org-b:plan-b"}
	if !slices.Equal(cleanup.ClearedOperatorPlanKeys, wantCleared) || cleanup.DeletedIssueLinks != 2 {
		t.Fatalf("cleanup = %+v, want cleared=%v deleted=2", cleanup, wantCleared)
	}

	afterClose, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterClose.Bindings) != 3 {
		t.Fatalf("expected all 3 plans preserved after Tab close, got %+v", afterClose.Bindings)
	}
	byKey := map[string]gridv2.PlanBinding{}
	for _, b := range afterClose.Bindings {
		byKey[b.PlanKey] = b
	}
	if byKey["org-a:plan-a"].OperatorTabID != "" || byKey["org-b:plan-b"].OperatorTabID != "" {
		t.Fatalf("expected cleared operator_tab_id on plan-a & plan-b: %+v", byKey)
	}
	if byKey["org-c:plan-c"].OperatorTabID != siblingTab {
		t.Fatalf("expected sibling plan-c operator preserved: %+v", byKey["org-c:plan-c"])
	}
	if len(afterClose.IssueLinks) != 1 || afterClose.IssueLinks[0].TabID != siblingTab || afterClose.IssueLinks[0].IssueKey != "SHL-204" {
		t.Fatalf("expected only sibling issue link preserved, got %+v", afterClose.IssueLinks)
	}

	// Closed tab is now durably retired; reassigning it fails with 404 retired=true.
	_, err = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   afterClose.Rev,
		PlanKey:       "org-a:plan-a",
		OperatorTabID: closingTab,
	})
	status, apiErr := MapAPIError(err)
	if status != http.StatusNotFound || !apiErr.Retired || apiErr.TabID != closingTab {
		t.Fatalf("retired tab reassign = (%d, %+v, err=%v)", status, apiErr, err)
	}
}

func TestCASIdempotencyAndValidation(t *testing.T) {
	ctx := context.Background()
	_, svc, _ := newTestHostAndService(t)

	// Invalid inputs fail with ErrValidation (400 invalid_request).
	invalidReqs := []gridv2.BindPlanReq{
		{ExpectedRev: 0, PlanKey: "shllai:960a9fcf1722"},
		{ExpectedRev: 1, PlanKey: "960a9fcf1722"},
		{ExpectedRev: 1, PlanKey: "Shllai:960a9fcf1722"},
		{ExpectedRev: 1, PlanKey: "shllai:UPPER"},
		{ExpectedRev: 1, PlanKey: "shllai:960a9fcf1722", OperatorTabID: "sfc_7kf3m9x2qp4d"},
		{ExpectedRev: 1, PlanKey: "shllai:960a9fcf1722", OpID: "../bad"},
	}
	for _, req := range invalidReqs {
		if _, err := svc.Bind(ctx, req); !errors.Is(err, ErrValidation) {
			t.Fatalf("Bind(%+v) err = %v, want ErrValidation", req, err)
		}
	}

	// CAS rev conflict.
	_, err := svc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: 99, PlanKey: "shllai:960a9fcf1722"})
	status, apiErr := MapAPIError(err)
	if status != http.StatusConflict || apiErr.Code != gridv2.ErrCodeRevConflict || apiErr.CurrentRev == nil || *apiErr.CurrentRev != 1 {
		t.Fatalf("CAS conflict = (%d, %+v, err=%v)", status, apiErr, err)
	}

	// Idempotent bind replay returns original result with IdempotentReplay=true even after rev advances.
	first, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: 1,
		OpID:        "op_idem_1",
		PlanKey:     "shllai:960a9fcf1722",
	})
	if err != nil || first.IdempotentReplay || first.Rev != 2 {
		t.Fatalf("first bind = (%+v, %v)", first, err)
	}
	replay, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: 1, // stale rev, same op_id & payload -> replay!
		OpID:        "op_idem_1",
		PlanKey:     "shllai:960a9fcf1722",
	})
	if err != nil || !replay.IdempotentReplay || replay.Rev != 2 || replay.Binding.PlanKey != first.Binding.PlanKey {
		t.Fatalf("replay bind = (%+v, %v)", replay, err)
	}

	// Reusing op_id with different payload -> 409 idempotency_conflict.
	_, err = svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev: 2,
		OpID:        "op_idem_1",
		PlanKey:     "acme-eng:plan-alpha-2026",
	})
	status, apiErr = MapAPIError(err)
	if status != http.StatusConflict || apiErr.Code != gridv2.ErrCodeIdempotencyConflict || apiErr.OpID != "op_idem_1" {
		t.Fatalf("idempotency conflict = (%d, %+v, err=%v)", status, apiErr, err)
	}
}
