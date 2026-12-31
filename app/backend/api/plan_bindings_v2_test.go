package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"grid/internal/gridv2"
	"grid/internal/operator"
	"grid/internal/planbindings"
)

func newPlanBindingsV2TestRig(t *testing.T) (*planbindings.SQLiteHost, *planbindings.Service, *httptest.Server, *[]string, *[]operator.PlanKey, *sync.Mutex) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	host, err := planbindings.OpenSQLiteHost(dbPath, planbindings.WithHostID("host_y8m4k2qx7n3p"))
	if err != nil {
		t.Fatalf("OpenSQLiteHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	svc := planbindings.NewService(host)

	var mu sync.Mutex
	var changed []string
	var woken []operator.PlanKey
	h := NewPlanBindingsHandler(
		svc,
		WithPlanBindingsChanged(func(pk string) {
			mu.Lock()
			changed = append(changed, pk)
			mu.Unlock()
		}),
		WithPlanBindingsWake(func(pk operator.PlanKey, _ string) {
			mu.Lock()
			woken = append(woken, pk)
			mu.Unlock()
		}),
	)
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return host, svc, ts, &changed, &woken, &mu
}

func doPlanBindingsV2Req(t *testing.T, method, url string, apiVersion string, body any) *http.Response {
	t.Helper()
	var r *bytes.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			r = bytes.NewReader([]byte(b))
		default:
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			r = bytes.NewReader(raw)
		}
	} else {
		r = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiVersion != "" {
		req.Header.Set(gridv2.HeaderAPIVersion, apiVersion)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s %s): %v", method, url, err)
	}
	return resp
}

func TestPlanBindingsV2_VersionGuard(t *testing.T) {
	_, _, ts, _, _, _ := newPlanBindingsV2TestRig(t)

	// GET without header is allowed for diagnostics.
	resp := doPlanBindingsV2Req(t, http.MethodGet, ts.URL+gridv2.PathPlanBindings, "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET without header = %d, want 200", resp.StatusCode)
	}

	// GET with incompatible version 1 -> 426 incompatible_api_version.
	resp = doPlanBindingsV2Req(t, http.MethodGet, ts.URL+gridv2.PathPlanBindings, "1", nil)
	var apiErr gridv2.APIError
	_ = json.NewDecoder(resp.Body).Decode(&apiErr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired || apiErr.Code != gridv2.ErrCodeIncompatibleAPIVersion {
		t.Fatalf("GET v1 = (%d, %+v), want 426 incompatible_api_version", resp.StatusCode, apiErr)
	}

	// POST without X-Grid-Api-Version -> 426 incompatible_api_version.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsBind, "", gridv2.BindPlanReq{
		ExpectedRev: 1,
		PlanKey:     "shllai:960a9fcf1722",
	})
	apiErr = gridv2.APIError{}
	_ = json.NewDecoder(resp.Body).Decode(&apiErr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired || apiErr.Code != gridv2.ErrCodeIncompatibleAPIVersion {
		t.Fatalf("POST missing header = (%d, %+v), want 426", resp.StatusCode, apiErr)
	}

	// POST with malformed header -> 400 invalid_api_version.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsBind, "v2", gridv2.BindPlanReq{
		ExpectedRev: 1,
		PlanKey:     "shllai:960a9fcf1722",
	})
	apiErr = gridv2.APIError{}
	_ = json.NewDecoder(resp.Body).Decode(&apiErr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || apiErr.Code != gridv2.ErrCodeInvalidAPIVersion {
		t.Fatalf("POST malformed header = (%d, %+v), want 400 invalid_api_version", resp.StatusCode, apiErr)
	}
}

func TestPlanBindingsV2_FullLifecycleErrorsAndHooks(t *testing.T) {
	ctx := context.Background()
	host, svc, ts, changed, woken, mu := newPlanBindingsV2TestRig(t)

	pageA := "pg_3mx8k4qp9w2d"
	pageB := "pg_6rv2t8yn4h5c"
	pane1 := "pane_01JXYZ00000000000000000001"
	pane2 := "pane_01JXYZ00000000000000000002"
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

	// Bind Plan A with Operator Tab 1.
	resp := doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsBind, "2", gridv2.BindPlanReq{
		ExpectedRev:   1,
		OpID:          "op_bind_1",
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: tab1,
		OperatorRoot:  "/repo/grid",
	})
	var bindA gridv2.PlanBindingMutationResp
	_ = json.NewDecoder(resp.Body).Decode(&bindA)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || bindA.Rev != 2 || bindA.IdempotentReplay || bindA.Binding.OperatorTabID != tab1 {
		t.Fatalf("bindA = (%d, %+v)", resp.StatusCode, bindA)
	}

	// Replay same op_id -> 200 idempotent_replay=true and hooks do NOT fire twice.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsBind, "2", gridv2.BindPlanReq{
		ExpectedRev:   1,
		OpID:          "op_bind_1",
		PlanKey:       "shllai:960a9fcf1722",
		OperatorTabID: tab1,
		OperatorRoot:  "/repo/grid",
	})
	var replayA gridv2.PlanBindingMutationResp
	_ = json.NewDecoder(resp.Body).Decode(&replayA)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !replayA.IdempotentReplay || replayA.Rev != 2 {
		t.Fatalf("replayA = (%d, %+v)", resp.StatusCode, replayA)
	}

	mu.Lock()
	if len(*changed) != 1 || len(*woken) != 1 {
		t.Fatalf("hooks fired unexpectedly on replay: changed=%v woken=%v", *changed, *woken)
	}
	mu.Unlock()

	// Bind Plan B WITHOUT Operator Tab.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsBind, "2", gridv2.BindPlanReq{
		ExpectedRev:  bindA.Rev,
		PlanKey:      "acme-eng:plan-alpha-2026",
		OperatorRoot: "/repo/alpha",
	})
	var bindB gridv2.PlanBindingMutationResp
	_ = json.NewDecoder(resp.Body).Decode(&bindB)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || bindB.Rev != 3 || bindB.Binding.OperatorTabID != "" || len(bindB.Bindings) != 2 {
		t.Fatalf("bindB = (%d, %+v)", resp.StatusCode, bindB)
	}

	// Unknown JSON field rejected strictly with 400 invalid_request.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsBind, "2", `{"expected_rev":3,"plan_key":"org:p","extra":true}`)
	var apiErr gridv2.APIError
	_ = json.NewDecoder(resp.Body).Decode(&apiErr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || apiErr.Code != gridv2.ErrCodeInvalidRequest {
		t.Fatalf("unknown JSON field = (%d, %+v)", resp.StatusCode, apiErr)
	}

	// Foreign Tab on operator endpoint -> 422 foreign_tab.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsOperator, "2", gridv2.SetPlanOperatorReq{
		ExpectedRev:   bindB.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: foreignTab,
	})
	apiErr = gridv2.APIError{}
	_ = json.NewDecoder(resp.Body).Decode(&apiErr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || apiErr.Code != gridv2.ErrCodeForeignTab || apiErr.TabID != foreignTab {
		t.Fatalf("foreign tab operator = (%d, %+v)", resp.StatusCode, apiErr)
	}

	// Unknown Tab on operator endpoint -> 404 not_found.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsOperator, "2", gridv2.SetPlanOperatorReq{
		ExpectedRev:   bindB.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: unknownTab,
	})
	apiErr = gridv2.APIError{}
	_ = json.NewDecoder(resp.Body).Decode(&apiErr)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || apiErr.Code != gridv2.ErrCodeNotFound || apiErr.TabID != unknownTab {
		t.Fatalf("unknown tab operator = (%d, %+v)", resp.StatusCode, apiErr)
	}

	// Assign Tab 2 to Plan B, then clear it back to "".
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsOperator, "2", gridv2.SetPlanOperatorReq{
		ExpectedRev:   bindB.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: tab2,
	})
	var opSet gridv2.PlanBindingMutationResp
	_ = json.NewDecoder(resp.Body).Decode(&opSet)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || opSet.Binding.OperatorTabID != tab2 {
		t.Fatalf("set operator = (%d, %+v)", resp.StatusCode, opSet)
	}

	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsOperator, "2", gridv2.SetPlanOperatorReq{
		ExpectedRev:   opSet.Rev,
		PlanKey:       "acme-eng:plan-alpha-2026",
		OperatorTabID: "",
	})
	var opCleared gridv2.PlanBindingMutationResp
	_ = json.NewDecoder(resp.Body).Decode(&opCleared)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || opCleared.Binding.OperatorTabID != "" {
		t.Fatalf("clear operator = (%d, %+v)", resp.StatusCode, opCleared)
	}

	// Link an issue to Tab 1, move Tab 1, verify GET /api/grid/plan-bindings still reflects Tab 1.
	_, _, _, err := svc.LinkIssueTab(ctx, opCleared.Rev, "", gridv2.PlanIssueLink{
		PlanKey: "shllai:960a9fcf1722", IssueKey: "SHL-203", TabID: tab1, Role: "operator",
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := host.MoveTab(ctx, tab1, pageB, pane2)
	if err != nil {
		t.Fatal(err)
	}

	resp = doPlanBindingsV2Req(t, http.MethodGet, ts.URL+gridv2.PathPlanBindings, "2", nil)
	var listed gridv2.ListPlanBindingsResp
	_ = json.NewDecoder(resp.Body).Decode(&listed)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || listed.Rev != rev || len(listed.Bindings) != 2 || len(listed.IssueLinks) != 1 {
		t.Fatalf("GET plan-bindings after move = (%d, %+v)", resp.StatusCode, listed)
	}

	// Scoped unbind of Plan B leaves Plan A and its issue link intact.
	resp = doPlanBindingsV2Req(t, http.MethodPost, ts.URL+gridv2.PathPlanBindingsUnbind, "2", gridv2.UnbindPlanReq{
		ExpectedRev: listed.Rev,
		PlanKey:     "acme-eng:plan-alpha-2026",
	})
	var unbound gridv2.UnbindPlanResp
	_ = json.NewDecoder(resp.Body).Decode(&unbound)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || unbound.UnboundPlanKey != "acme-eng:plan-alpha-2026" || len(unbound.Bindings) != 1 || unbound.Bindings[0].PlanKey != "shllai:960a9fcf1722" {
		t.Fatalf("scoped unbind = (%d, %+v)", resp.StatusCode, unbound)
	}
}

func TestPlanBindingsV2_ServerPlanListEnumeratesMultiplePlansOnOneHost(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	host, err := planbindings.OpenSQLiteHost(dbPath, planbindings.WithHostID("host_y8m4k2qx7n3p"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	pbSvc := planbindings.NewService(host)

	r1, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: 1, PlanKey: "shllai:960a9fcf1722"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r1.Rev, PlanKey: "acme-eng:plan-alpha-2026"}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{}
	srv.SetPlanBindings(pbSvc)

	req := httptest.NewRequest(http.MethodGet, "/api/plans", nil)
	rec := httptest.NewRecorder()
	srv.handlePlanList(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/plans = %d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Plans []struct {
			SlugID     string   `json:"slug_id"`
			OrgSlug    string   `json:"org_slug"`
			Workspaces []string `json:"workspaces"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode /api/plans: %v", err)
	}
	if len(got.Plans) != 2 {
		t.Fatalf("expected 2 plans enumerated on one host, got %+v", got.Plans)
	}
	for _, p := range got.Plans {
		if len(p.Workspaces) != 1 || p.Workspaces[0] != "host_y8m4k2qx7n3p" {
			t.Fatalf("plan %+v missing host_y8m4k2qx7n3p", p)
		}
	}
}
