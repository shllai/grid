package gridclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"grid/api"
	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func TestClientPlanBindingsV2_EndToEnd(t *testing.T) {
	ctx := context.Background()
	hostID := "host_y8m4k2qx7n3p"
	host, err := planbindings.OpenSQLiteHost(filepath.Join(t.TempDir(), "state.db"), planbindings.WithHostID(hostID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	pbSvc := planbindings.NewService(host)

	pageA := "pg_3mx8k4qp9w2d"
	pane1 := "pane_01JXYZ00000000000000000001"
	tab1 := "tab_7kf3m9x2qp4d"
	tab2 := "tab_4vn8p2w6ry9z"
	foreignTab := "tab_9fx2r6m3vw7b"
	unknownTab := "tab_5dq9g4k8ns3a"

	if err := host.AddTab(ctx, tab1, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, tab2, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.RegisterForeignTab(ctx, foreignTab, "host_9p3n7xq2k4m8"); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(api.NewPlanBindingsHandler(pbSvc))
	t.Cleanup(ts.Close)

	client := gridclient.New(gridclient.Options{
		Target: gridclient.Target{
			Source: gridclient.TargetSourceLocal,
			Name:   "local",
			Origin: ts.URL,
		},
	})

	// Initial empty list.
	listed, err := client.ListHostPlanBindings(ctx)
	if err != nil {
		t.Fatalf("ListHostPlanBindings: %v", err)
	}
	if listed.HostID != hostID || listed.Rev != 1 || len(listed.Bindings) != 0 {
		t.Fatalf("initial list = %+v", listed)
	}

	// Bind Plan A with Operator Tab and Plan B without Operator Tab.
	resA, err := client.BindHostPlan(ctx, gridv2.BindPlanReq{
		ExpectedRev:   listed.Rev,
		OpID:          "op_client_bind_a",
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: tab1,
		OperatorRoot:  "/repo/grid",
	})
	if err != nil {
		t.Fatalf("BindHostPlan A: %v", err)
	}
	if resA.Rev != 2 || resA.Binding.OperatorTabID != tab1 {
		t.Fatalf("resA = %+v", resA)
	}

	// Idempotent replay via client.
	replayA, err := client.BindHostPlan(ctx, gridv2.BindPlanReq{
		ExpectedRev:   listed.Rev,
		OpID:          "op_client_bind_a",
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: tab1,
		OperatorRoot:  "/repo/grid",
	})
	if err != nil || !replayA.IdempotentReplay || replayA.Rev != 2 {
		t.Fatalf("replayA = (%+v, %v)", replayA, err)
	}

	resB, err := client.BindHostPlan(ctx, gridv2.BindPlanReq{
		ExpectedRev:  resA.Rev,
		PlanKey:      "acme-eng:plan-alpha-2026",
		OperatorRoot: "/repo/alpha",
	})
	if err != nil || resB.Rev != 3 || resB.Binding.OperatorTabID != "" {
		t.Fatalf("resB = (%+v, %v)", resB, err)
	}

	// Foreign tab -> 422 foreign_tab parsed into *PlanBindingsError and *ClientError.
	_, err = client.SetHostPlanOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   resB.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: foreignTab,
	})
	var pbErr *gridclient.PlanBindingsError
	var ce *gridclient.ClientError
	if !errors.As(err, &pbErr) || !errors.As(err, &ce) {
		t.Fatalf("expected PlanBindingsError wrapping ClientError, got %T: %v", err, err)
	}
	if ce.StatusCode != http.StatusUnprocessableEntity || pbErr.API.Code != gridv2.ErrCodeForeignTab || pbErr.API.TabID != foreignTab {
		t.Fatalf("foreign tab err = (status=%d api=%+v)", ce.StatusCode, pbErr.API)
	}

	// Unknown tab -> 404 not_found.
	_, err = client.SetHostPlanOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   resB.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: unknownTab,
	})
	pbErr = nil
	if !errors.As(err, &pbErr) || pbErr.ClientErr.StatusCode != http.StatusNotFound || pbErr.API.Code != gridv2.ErrCodeNotFound || pbErr.API.TabID != unknownTab {
		t.Fatalf("unknown tab err = %+v (raw=%v)", pbErr, err)
	}

	// Assign Operator Tab 2 to Plan B, then clear it.
	opRes, err := client.SetHostPlanOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:   resB.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: tab2,
	})
	if err != nil || opRes.Binding.OperatorTabID != tab2 {
		t.Fatalf("SetHostPlanOperator = (%+v, %v)", opRes, err)
	}

	clearedRes, err := client.ClearHostPlanOperator(ctx, opRes.Rev, "", "acme-eng:plan-alpha-2026")
	if err != nil || clearedRes.Binding.OperatorTabID != "" {
		t.Fatalf("ClearHostPlanOperator = (%+v, %v)", clearedRes, err)
	}

	// Scoped unbind of Plan B leaves Plan A intact.
	ub, err := client.UnbindHostPlan(ctx, gridv2.UnbindPlanReq{
		ExpectedRev: clearedRes.Rev,
		PlanKey:     "acme-eng:plan-alpha-2026",
	})
	if err != nil || ub.UnboundPlanKey != "acme-eng:plan-alpha-2026" || len(ub.Bindings) != 1 || ub.Bindings[0].PlanKey != "shllai:960a9fcf1722" {
		t.Fatalf("UnbindHostPlan = (%+v, %v)", ub, err)
	}

	// CAS conflict surfaces CurrentRev.
	_, err = client.UnbindHostPlan(ctx, gridv2.UnbindPlanReq{
		ExpectedRev: 1,
		PlanKey:     "shllai:960a9fcf1722",
	})
	pbErr = nil
	if !errors.As(err, &pbErr) || pbErr.API.Code != gridv2.ErrCodeRevConflict || pbErr.API.CurrentRev == nil || *pbErr.API.CurrentRev != ub.Rev {
		t.Fatalf("CAS conflict = (%+v, err=%v)", pbErr, err)
	}
}
