package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/prstatus"
)

func TestPlanOperatorMode_ClaimReportTakeoverModeAndManualDoneBlocking(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rig := newGridPlanRig(t)
	opStatePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	rig.srv.operatorStatePathFn = func(context.Context, string) (string, error) {
		return opStatePath, nil
	}

	// Add an unlabeled issue, an explicit human issue, an agent issue, and an operator issue.
	rig.linear.mu.Lock()
	rig.linear.issues = []*fakeIssue{
		{key: "SHL-10", title: "Unlabeled task", state: linear.StateReady},
		{key: "SHL-11", title: "Human decision", mode: "human", state: linear.StateReady},
		{key: "SHL-12", title: "Agent research", mode: "agent", state: linear.StateReady},
		{key: "SHL-13", title: "Op verify", mode: "operator", state: linear.StateReady},
		{key: "SHL-14", title: "Downstream code", mode: "code", state: linear.StateReady, blockedBy: []string{"SHL-13"}},
	}
	rig.linear.mu.Unlock()

	execByIssue := map[string]string{}
	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "team(id:"):
			var stateNodes []any
			for _, st := range fakeStates {
				stType := map[string]string{"Backlog": "backlog", "Done": "completed", "Canceled": "canceled", "In Progress": "started"}[st]
				if stType == "" {
					stType = "unstarted"
				}
				stateNodes = append(stateNodes, map[string]any{"id": "st-" + st, "name": st, "type": stType})
			}
			labelNodes := []any{
				map[string]any{"id": "g-exec", "name": "exec", "isGroup": true},
				map[string]any{"id": "l-exec-fab", "name": "fab", "parent": map[string]any{"id": "g-exec", "name": "exec"}},
				map[string]any{"id": "l-exec-code", "name": "code", "parent": map[string]any{"id": "g-exec", "name": "exec"}},
				map[string]any{"id": "l-exec-agent", "name": "agent", "parent": map[string]any{"id": "g-exec", "name": "exec"}},
				map[string]any{"id": "l-exec-operator", "name": "operator", "parent": map[string]any{"id": "g-exec", "name": "exec"}},
				map[string]any{"id": "l-exec-human", "name": "human", "parent": map[string]any{"id": "g-exec", "name": "exec"}},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"team": map[string]any{
				"id": "team-1", "key": "SHL", "states": nodes(stateNodes...), "labels": nodes(labelNodes...),
			}}})
		case strings.Contains(req.Query, "issueUpdate(") && strings.Contains(req.Query, "labels("):
			id, _ := req.Variables["id"].(string)
			inp, _ := req.Variables["input"].(map[string]any)
			rawIDs, _ := inp["labelIds"].([]any)
			rig.linear.mu.Lock()
			iss := rig.linear.issue(id)
			for _, raw := range rawIDs {
				lid, _ := raw.(string)
				if modeName, ok := strings.CutPrefix(lid, "l-exec-"); ok {
					execByIssue[iss.key] = modeName
					iss.mode = modeName
				}
			}
			raw := rig.linear.rawIssue(iss)
			raw["project"] = map[string]any{"id": "proj-1", "slugId": planSlug, "name": "Plan to Plan"}
			rig.linear.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issueUpdate": map[string]any{"success": true, "issue": raw}}})
		default:
			rig.linear.mu.Lock()
			data, err := rig.linear.answer(req.Query, req.Variables)
			// Drop fake empty kind label on issues without kind so unlabeled SHL-10 stays unlabeled!
			if dm, ok := data.(map[string]any); ok {
				if isConn, ok := dm["issues"].(map[string]any); ok {
					if arr, ok := isConn["nodes"].([]any); ok {
						for _, raw := range arr {
							if m, ok := raw.(map[string]any); ok {
								stripEmptyKind(m, execByIssue)
							}
						}
					}
				}
				if issMap, ok := dm["issue"].(map[string]any); ok && issMap != nil {
					stripEmptyKind(issMap, execByIssue)
				}
				if bySlug, ok := dm["bySlug"].(map[string]any); ok {
					if arr, ok := bySlug["nodes"].([]any); ok && len(arr) > 0 {
						if proj, ok := arr[0].(map[string]any); ok {
							proj["teams"] = nodes(map[string]any{"id": "team-1", "key": "SHL", "name": "Shell"})
						}
					}
				}
				if proj, ok := dm["project"].(map[string]any); ok {
					proj["teams"] = nodes(map[string]any{"id": "team-1", "key": "SHL", "name": "Shell"})
				}
			}
			rig.linear.mu.Unlock()
			if err != nil {
				_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": err.Error()}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}
	}))
	defer gql.Close()
	rig.srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient(planKey, linear.WithEndpoint(gql.URL))
	})

	// 1. Bind plan and spawn two terminal Tabs (tabA, tabB).
	bindRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"`+rig.hostID+`"}`)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind = %d: %s", bindRec.Code, bindRec.Body.String())
	}
	tabA, err := rig.svc.SpawnOperatorTab(t.Context(), gridpages.OperatorTabSpec{Title: "op-a", Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}})
	if err != nil {
		t.Fatal(err)
	}
	tabB, err := rig.svc.SpawnOperatorTab(t.Context(), gridpages.OperatorTabSpec{Title: "op-b", Cwd: t.TempDir(), Argv: []string{"/bin/sh", "-c", "sleep 30"}})
	if err != nil {
		t.Fatal(err)
	}

	// 2. GET /api/plans/{id}: SHL-10 unlabeled shows Choose execution mode; SHL-11 shows human; SHL-13 shows operator.
	get1 := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	if get1.Code != http.StatusOK {
		t.Fatalf("GET plan = %d: %s", get1.Code, get1.Body.String())
	}
	var detail1 planDetail
	_ = json.Unmarshal(get1.Body.Bytes(), &detail1)
	byID := map[string]planIssueView{}
	for _, iv := range detail1.Issues {
		byID[iv.Identifier] = iv
	}
	if byID["SHL-10"].Bucket != linear.BucketHITLActionable || byID["SHL-10"].Reason != "Choose execution mode" || byID["SHL-10"].ExecutionMode != "" {
		t.Fatalf("SHL-10 view = %+v", byID["SHL-10"])
	}
	if byID["SHL-11"].ExecutionMode != linear.ExecutionModeHuman || byID["SHL-13"].ExecutionMode != linear.ExecutionModeOperator {
		t.Fatalf("unexpected modes: SHL-11=%q SHL-13=%q", byID["SHL-11"].ExecutionMode, byID["SHL-13"].ExecutionMode)
	}

	// 3. Manual Done refused for all non-human modes (SHL-10 unset, SHL-12 agent, SHL-13 operator, SHL-14 code).
	for _, k := range []string{"SHL-10", "SHL-12", "SHL-13", "SHL-14"} {
		rec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/"+k+"/state", `{"state":"Done"}`)
		if rec.Code != http.StatusConflict {
			t.Errorf("manual Done on %s = %d, want 409: %s", k, rec.Code, rec.Body.String())
		}
	}

	// 4. POST /api/plans/{id}/policy default_mode=code applies to unlabeled SHL-10 while preserving explicit SHL-11 human.
	polSet := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/policy", `{"default_mode":"code"}`)
	if polSet.Code != http.StatusOK || !strings.Contains(polSet.Body.String(), `"default_mode":"code"`) {
		t.Fatalf("POST policy default_mode = %d: %s", polSet.Code, polSet.Body.String())
	}
	get2 := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	var detail2 planDetail
	_ = json.Unmarshal(get2.Body.Bytes(), &detail2)
	for _, iv := range detail2.Issues {
		if iv.Identifier == "SHL-10" && (iv.ExecutionMode != linear.ExecutionModeCode || iv.ExecutionModeSource != linear.ExecutionModeSourcePlanDefault) {
			t.Fatalf("SHL-10 after default_mode = %+v", iv)
		}
		if iv.Identifier == "SHL-11" && (iv.ExecutionMode != linear.ExecutionModeHuman || iv.ExecutionModeSource != linear.ExecutionModeSourceIssue) {
			t.Fatalf("SHL-11 must preserve explicit human: %+v", iv)
		}
	}

	// 5. POST /api/plans/{id}/issues/{key}/mode sets exec:agent on SHL-10.
	modeRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-10/mode", `{"mode":"agent"}`)
	if modeRec.Code != http.StatusOK || !strings.Contains(modeRec.Body.String(), `"execution_mode":"agent"`) {
		t.Fatalf("POST mode = %d: %s", modeRec.Code, modeRec.Body.String())
	}

	// 6. Claim fails before Plan Operator assigned; assign tabA -> claim succeeds -> --hold surfaces operator_hold ->
	//    takeover to tabB reconciles claim -> demoted tabA report rejected -> tabB reclaims & --pass -> Done!
	unassignedClaim := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/claim", `{}`)
	if unassignedClaim.Code != http.StatusConflict || !strings.Contains(unassignedClaim.Body.String(), "operator_unassigned") {
		t.Fatalf("unassigned claim = %d: %s", unassignedClaim.Code, unassignedClaim.Body.String())
	}

	listed, _ := rig.pb.List(t.Context())
	opSetA := doOpModeV2Req(t, rig.router, http.MethodPost, gridv2.PathPlanBindingsOperator, gridv2.SetPlanOperatorReq{
		ExpectedRev:   listed.Rev,
		PlanKey:       listed.Bindings[0].PlanKey,
		OperatorTabID: tabA.TabID,
	})
	if opSetA.Code != http.StatusOK {
		t.Fatalf("set operator tabA = %d: %s", opSetA.Code, opSetA.Body.String())
	}

	claimOpID, _ := gridv2.NewOpID()
	claimA := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/claim", `{"tab_id":"`+tabA.TabID+`","op_id":"`+claimOpID+`"}`)
	if claimA.Code != http.StatusOK || !strings.Contains(claimA.Body.String(), `"attempt_seq":1`) {
		t.Fatalf("claimA = %d: %s", claimA.Code, claimA.Body.String())
	}
	// Idempotent replay with same op_id.
	claimAReplay := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/claim", `{"tab_id":"`+tabA.TabID+`","op_id":"`+claimOpID+`"}`)
	if claimAReplay.Code != http.StatusOK || !strings.Contains(claimAReplay.Body.String(), `"idempotent_replay":true`) {
		t.Fatalf("claimA replay = %d: %s", claimAReplay.Code, claimAReplay.Body.String())
	}

	// --hold records missing checks and surfaces operator_hold in ClearQueue.
	holdRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/report", `{"status":"hold","evidence":"needs smoke","missing_checks":["smoke"],"tab_id":"`+tabA.TabID+`"}`)
	if holdRec.Code != http.StatusOK || !strings.Contains(holdRec.Body.String(), `"status":"hold"`) {
		t.Fatalf("hold = %d: %s", holdRec.Code, holdRec.Body.String())
	}
	get3 := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	var detail3 planDetail
	_ = json.Unmarshal(get3.Body.Bytes(), &detail3)
	foundHoldCard := false
	for _, card := range detail3.ClearQueue {
		if card.Key == "SHL-13" && card.Type == "operator_hold" {
			foundHoldCard = true
		}
	}
	if !foundHoldCard {
		t.Fatalf("expected operator_hold card in ClearQueue, got %+v", detail3.ClearQueue)
	}

	// Plan Operator takeover (tabA -> tabB) via API v2 reconciles SHL-13 claim BEFORE handoff!
	listed2, _ := rig.pb.List(t.Context())
	opSetB := doOpModeV2Req(t, rig.router, http.MethodPost, gridv2.PathPlanBindingsOperator, gridv2.SetPlanOperatorReq{
		ExpectedRev:           listed2.Rev,
		ExpectedOperatorTabID: &tabA.TabID,
		PlanKey:               listed2.Bindings[0].PlanKey,
		OperatorTabID:         tabB.TabID,
	})
	if opSetB.Code != http.StatusOK {
		t.Fatalf("takeover tabA->tabB = %d: %s", opSetB.Code, opSetB.Body.String())
	}
	var opResp gridv2.PlanBindingMutationResp
	_ = json.Unmarshal(opSetB.Body.Bytes(), &opResp)
	if opResp.HandoffSummary == nil || opResp.HandoffSummary.OpenClaims != 0 {
		t.Fatalf("expected OpenClaims=0 after takeover reconciliation, got %+v", opResp.HandoffSummary)
	}

	// Late --pass from demoted tabA fails closed.
	lateA := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/report", `{"status":"pass","evidence":"late","tab_id":"`+tabA.TabID+`"}`)
	if lateA.Code != http.StatusConflict || !strings.Contains(lateA.Body.String(), "operator_tab_mismatch") {
		t.Fatalf("expected demoted tabA rejected, got %d: %s", lateA.Code, lateA.Body.String())
	}

	// tabB reclaims (AttemptSeq=2) and reports --pass -> Done!
	claimB := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/claim", `{"tab_id":"`+tabB.TabID+`"}`)
	if claimB.Code != http.StatusOK || !strings.Contains(claimB.Body.String(), `"attempt_seq":2`) {
		t.Fatalf("claimB = %d: %s", claimB.Code, claimB.Body.String())
	}
	passB := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-13/report", `{"status":"pass","evidence":"smoke green","tab_id":"`+tabB.TabID+`"}`)
	if passB.Code != http.StatusOK || !strings.Contains(passB.Body.String(), `"state":"Done"`) || !strings.Contains(passB.Body.String(), `"verified":true`) {
		t.Fatalf("passB = %d: %s", passB.Code, passB.Body.String())
	}

	// 7. planWatcher.localFingerprint detects PR state changes on exec:code issues without kind:build.
	watcher := newPlanWatcher(rig.srv)
	gWatch := &linear.PlanGraph{
		Project: linear.Project{SlugID: planSlug, Policy: linear.DefaultPolicy()},
		Issues: []linear.Issue{
			{Identifier: "SHL-20", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateInProgress},
		},
	}
	modes := issueModes(gWatch)
	if modes["SHL-20"] != linear.ExecutionModeCode {
		t.Fatalf("issueModes = %+v", modes)
	}
	prs := &fakeWatchPRSource{byKey: map[string]prstatus.PRStatus{
		"SHL-20": {Number: 88, URL: "https://github.com/org/repo/pull/88", State: "open"},
	}}
	rig.srv.plans.prs = prs
	fp1, ok1 := watcher.localFingerprint(map[string][]planTab{}, modes)
	prs.byKey["SHL-20"] = prstatus.PRStatus{Number: 88, URL: "https://github.com/org/repo/pull/88", State: "merged"}
	fp2, ok2 := watcher.localFingerprint(map[string][]planTab{}, modes)
	if !ok1 || !ok2 || fp1 == fp2 || !strings.Contains(fp1, `"number":88`) {
		t.Fatalf("localFingerprint missed exec:code PR change: ok=(%v,%v) fp1=%s fp2=%s", ok1, ok2, fp1, fp2)
	}
}

type fakeWatchPRSource struct {
	byKey map[string]prstatus.PRStatus
}

func (f *fakeWatchPRSource) Snapshot() map[string]prstatus.PRStatus {
	out := map[string]prstatus.PRStatus{}
	for _, st := range f.byKey {
		out[st.URL] = st
	}
	return out
}

func (f *fakeWatchPRSource) FindByIssueKey(key string) (prstatus.PRStatus, bool) {
	st, ok := f.byKey[key]
	return st, ok
}

func stripEmptyKind(m map[string]any, execByIssue map[string]string) {
	key, _ := m["identifier"].(string)
	lblConn, _ := m["labels"].(map[string]any)
	rawNodes, _ := lblConn["nodes"].([]any)
	var kept []any
	for _, raw := range rawNodes {
		lm, _ := raw.(map[string]any)
		parent, _ := lm["parent"].(map[string]any)
		pName, _ := parent["name"].(string)
		lName, _ := lm["name"].(string)
		if pName == "kind" && lName == "" {
			continue
		}
		kept = append(kept, lm)
	}
	if em := execByIssue[key]; em != "" {
		kept = append(kept, map[string]any{"name": em, "parent": map[string]any{"name": "exec"}})
	}
	m["labels"] = nodes(kept...)
}

func doOpModeV2Req(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(gridv2.HeaderAPIVersion, "2")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
