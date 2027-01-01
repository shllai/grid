package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/linear"
	"grid/internal/planmachine"
)

func TestPlanSoleWriter_BindUnbindOwnerFencingAndExternalEdits(t *testing.T) {
	rig := newGridPlanRig(t)

	// 1. Seed external Linear edit on ## Goal while cache holds an older snapshot.
	getRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET plan = %d: %s", getRec.Code, getRec.Body.String())
	}

	rig.linear.mu.Lock()
	rig.linear.content = "## Goal\nExternal edit from Linear UI.\n\n## Policy\n- authority: build\n- review_cap: 1\n- default_repo: hexokit\n"
	rig.linear.mu.Unlock()

	// Policy mutation must preserve external ## Goal edit via fresh GetProject under lock.
	polRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/policy", `{"review_cap":2}`)
	if polRec.Code != http.StatusOK {
		t.Fatalf("POST policy = %d: %s", polRec.Code, polRec.Body.String())
	}
	rig.linear.mu.Lock()
	contentAfterPolicy := rig.linear.content
	rig.linear.mu.Unlock()
	if !strings.Contains(contentAfterPolicy, "External edit from Linear UI.") {
		t.Fatalf("external Linear edit lost on policy update:\n%s", contentAfterPolicy)
	}
	if !strings.Contains(contentAfterPolicy, "**review_cap:** `2`") {
		t.Fatalf("review_cap not updated:\n%s", contentAfterPolicy)
	}

	// 2. Owner-host fencing: another host owns the plan -> 409 without takeover.
	rig.linear.mu.Lock()
	rig.linear.content = "## Goal\nExternal edit from Linear UI.\n\n## Policy\n- authority: build\n- owner_host: other-host\n"
	rig.linear.mu.Unlock()

	bindConflict := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"`+rig.hostID+`"}`)
	if bindConflict.Code != http.StatusConflict {
		t.Fatalf("cross-host bind without takeover = %d, want 409: %s", bindConflict.Code, bindConflict.Body.String())
	}
	if listed, _ := rig.pb.List(t.Context()); len(listed.Bindings) != 0 {
		t.Fatalf("binding mutated despite 409 refusal: %+v", listed.Bindings)
	}

	// Tick on non-owner host skips with Skipped: true (still bind directly for tick fencing check).
	listed0, err := rig.pb.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bTick, err := rig.pb.Bind(t.Context(), gridv2.BindPlanReq{
		ExpectedRev: listed0.Rev,
		PlanKey:     "x:" + planSlug,
	})
	if err != nil {
		t.Fatal(err)
	}
	tickSkipped := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/tick", `{"workspace":"`+rig.hostID+`","dry_run":true}`)
	if tickSkipped.Code != http.StatusOK {
		t.Fatalf("tick on non-owner = %d: %s", tickSkipped.Code, tickSkipped.Body.String())
	}
	var tickRes struct {
		Skipped   bool   `json:"skipped"`
		OwnerHost string `json:"owner_host"`
	}
	_ = json.Unmarshal(tickSkipped.Body.Bytes(), &tickRes)
	if !tickRes.Skipped || tickRes.OwnerHost != "other-host" {
		t.Fatalf("expected Skipped=true owner_host=other-host, got %+v", tickRes)
	}
	if _, err := rig.pb.Unbind(t.Context(), gridv2.UnbindPlanReq{
		ExpectedRev: bTick.Rev,
		PlanKey:     "x:" + planSlug,
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Bind with takeover=true transfers owner_host and preserves external Goal edit.
	bindOK := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"`+rig.hostID+`","takeover":true}`)
	if bindOK.Code != http.StatusOK {
		t.Fatalf("bind with takeover = %d: %s", bindOK.Code, bindOK.Body.String())
	}
	var bindBody struct {
		Workspace     string `json:"workspace"`
		PreviousOwner string `json:"previous_owner"`
		OwnerHost     string `json:"owner_host"`
	}
	_ = json.Unmarshal(bindOK.Body.Bytes(), &bindBody)
	if bindBody.Workspace != rig.hostID || bindBody.PreviousOwner != "other-host" || bindBody.OwnerHost == "" {
		t.Fatalf("unexpected bind response: %+v", bindBody)
	}
	if listed, err := rig.pb.List(t.Context()); err != nil || len(listed.Bindings) != 1 || listed.Bindings[0].ProjectSlug != planSlug {
		t.Fatalf("bound project = %+v (err=%v), want %q", listed.Bindings, err, planSlug)
	}

	// 4. Unbind clears state.db binding and self-owned owner_host while preserving Goal edit.
	unbindRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/unbind", `{"workspace":"`+rig.hostID+`"}`)
	if unbindRec.Code != http.StatusOK {
		t.Fatalf("POST unbind = %d: %s", unbindRec.Code, unbindRec.Body.String())
	}
	var unbindBody struct {
		Workspace    string `json:"workspace"`
		Previous     string `json:"previous"`
		OwnerCleared bool   `json:"owner_cleared"`
	}
	_ = json.Unmarshal(unbindRec.Body.Bytes(), &unbindBody)
	if !unbindBody.OwnerCleared || linear.ExtractProjectSlug(unbindBody.Previous) != planSlug {
		t.Fatalf("unexpected unbind response: %+v", unbindBody)
	}
	if listed, _ := rig.pb.List(t.Context()); len(listed.Bindings) != 0 {
		t.Fatalf("binding not cleared: %+v", listed.Bindings)
	}
	rig.linear.mu.Lock()
	contentAfterUnbind := rig.linear.content
	rig.linear.mu.Unlock()
	if !strings.Contains(contentAfterUnbind, "External edit from Linear UI.") {
		t.Fatalf("external Linear edit lost on unbind:\n%s", contentAfterUnbind)
	}
}

func TestPlanSoleWriter_RetryResultProposeAndIssueOps(t *testing.T) {
	// Wrap fakeLinearAPI to also handle issueCreate, issueRelationCreate, and issueRelationDelete.
	rig := newGridPlanRig(t)
	seq := 100
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case strings.Contains(req.Query, "team(id: $id)"):
			var states []any
			for _, s := range fakeStates {
				states = append(states, map[string]any{"id": "st-" + s, "name": s, "type": "unstarted"})
			}
			labels := []any{
				map[string]any{"id": "lbl-build", "name": "build", "parent": map[string]any{"name": "kind"}},
				map[string]any{"id": "lbl-repo", "name": "hexokit", "parent": map[string]any{"name": "repo"}},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"team": map[string]any{"id": "team-1", "key": "SHL", "states": nodes(states...), "labels": nodes(labels...)},
				},
			})
		case strings.Contains(req.Query, "issueCreate"):
			seq++
			key := "SHL-101"
			title, _ := req.Variables["input"].(map[string]any)["title"].(string)
			rig.linear.mu.Lock()
			rig.linear.issues = append(rig.linear.issues, &fakeIssue{key: key, title: title, kind: "build", state: linear.StateBacklog, repo: "hexokit"})
			rig.linear.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"issueCreate": map[string]any{
						"success": true,
						"issue":   rig.linear.rawIssue(&fakeIssue{key: key, title: title, kind: "build", state: linear.StateBacklog, repo: "hexokit"}),
					},
				},
			})
		case strings.Contains(req.Query, "issueRelationCreate"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"issueRelationCreate": map[string]any{
						"success":       true,
						"issueRelation": map[string]any{"id": "rel-new"},
					},
				},
			})
		case strings.Contains(req.Query, "issueRelationDelete"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"issueRelationDelete": map[string]any{"success": true},
				},
			})
		default:
			rig.linear.mu.Lock()
			data, err := rig.linear.answer(req.Query, req.Variables)
			rig.linear.mu.Unlock()
			if err != nil {
				_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": err.Error()}}})
				return
			}
			if dm, ok := data.(map[string]any); ok {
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
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}
	})
	gql := httptest.NewServer(mux)
	defer gql.Close()
	rig.srv.SetPlanLinear(func() (PlanLinear, error) {
		return linear.NewClient(planKey, linear.WithEndpoint(gql.URL))
	})

	// Retry rejects human issue (SHL-1 is decision) with 409.
	humanRetry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-1/retry", `{"hint":"try again"}`)
	if humanRetry.Code != http.StatusConflict {
		t.Fatalf("human retry = %d, want 409", humanRetry.Code)
	}

	// Retry moves AI issue SHL-2 to Ready and posts Retry hint comment.
	aiRetry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"hint":"rebase first"}`)
	if aiRetry.Code != http.StatusOK {
		t.Fatalf("AI retry = %d: %s", aiRetry.Code, aiRetry.Body.String())
	}
	var retryResp struct {
		Issue         string `json:"issue"`
		State         string `json:"state"`
		HintCommentID string `json:"hint_comment_id"`
	}
	_ = json.Unmarshal(aiRetry.Body.Bytes(), &retryResp)
	if retryResp.HintCommentID == "" {
		t.Fatalf("expected non-empty hint_comment_id when hint supplied, got %+v", retryResp)
	}
	if iss := rig.linear.issue("SHL-2"); iss.state != linear.StateReady || len(iss.comments) == 0 || !strings.Contains(iss.comments[0], "Retry hint: rebase first") {
		t.Fatalf("SHL-2 after retry = %+v", iss)
	}

	// Retry without hint still posts "Retry requested." to clear active alerts, leaving HintCommentID empty.
	rig.linear.mu.Lock()
	rig.linear.issue("SHL-2").comments = append(rig.linear.issue("SHL-2").comments, linear.EscalatedCommentPrefix+" PR closed.")
	rig.linear.mu.Unlock()
	noHintRetry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{}`)
	if noHintRetry.Code != http.StatusOK {
		t.Fatalf("AI retry without hint = %d: %s", noHintRetry.Code, noHintRetry.Body.String())
	}
	var noHintResp struct {
		Issue         string `json:"issue"`
		State         string `json:"state"`
		HintCommentID string `json:"hint_comment_id"`
	}
	_ = json.Unmarshal(noHintRetry.Body.Bytes(), &noHintResp)
	if noHintResp.HintCommentID != "" {
		t.Fatalf("expected empty hint_comment_id without hint, got %+v", noHintResp)
	}
	if iss := rig.linear.issue("SHL-2"); iss.state != linear.StateReady || len(iss.comments) < 3 || iss.comments[len(iss.comments)-1] != "Retry requested." {
		t.Fatalf("SHL-2 after no-hint retry = %+v", iss)
	}

	// Result posts ## Result comment.
	resRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-3/result", `{"result":"Implemented overlay"}`)
	if resRec.Code != http.StatusOK {
		t.Fatalf("POST result = %d: %s", resRec.Code, resRec.Body.String())
	}
	if iss := rig.linear.issue("SHL-3"); len(iss.comments) == 0 || !strings.Contains(iss.comments[0], "## Result") {
		t.Fatalf("SHL-3 missing ## Result comment: %+v", iss.comments)
	}

	// Propose creates strictly Backlog issue with block edge.
	propRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/propose", `{"title":"Follow-up task","kind":"build","repo":"hexokit","blocked_by":["SHL-3"]}`)
	if propRec.Code != http.StatusOK {
		t.Fatalf("POST propose = %d: %s", propRec.Code, propRec.Body.String())
	}
	var propBody struct {
		Issue       linear.Issue `json:"issue"`
		RelationIDs []string     `json:"relation_ids"`
	}
	_ = json.Unmarshal(propRec.Body.Bytes(), &propBody)
	if propBody.Issue.Identifier != "SHL-101" || propBody.Issue.CanonicalState != linear.StateBacklog || len(propBody.RelationIDs) != 1 {
		t.Fatalf("unexpected propose response: %+v", propBody)
	}

	// Issue comment and block work cleanly.
	cmRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-3/comment", `{"text":"note"}`)
	if cmRec.Code != http.StatusOK {
		t.Fatalf("POST comment = %d: %s", cmRec.Code, cmRec.Body.String())
	}
	blkRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-3/block", `{"target":"SHL-5"}`)
	if blkRec.Code != http.StatusOK {
		t.Fatalf("POST block = %d: %s", blkRec.Code, blkRec.Body.String())
	}
	showRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/issues/SHL-3", "")
	if showRec.Code != http.StatusOK {
		t.Fatalf("GET issue show = %d: %s", showRec.Code, showRec.Body.String())
	}
}

func TestPlanSoleWriter_RetryIdempotencyAndCloneAndRetry(t *testing.T) {
	rig := newGridPlanRig(t)
	rig.srv.operatorStatePathFn = func(_ context.Context, _ string) (string, error) {
		return filepath.Join(t.TempDir(), "state.yaml"), nil
	}
	// Make SHL-2 escalated in Linear.
	rig.linear.mu.Lock()
	rig.linear.issue("SHL-2").state = linear.StateInProgress
	rig.linear.issue("SHL-2").comments = []string{linear.EscalatedCommentPrefix + " cannot resolve target repo `payments`."}
	rig.linear.mu.Unlock()

	// 1. Retry with op_id commits, shows up on GET /api/grid/ops/{opId}, replays idempotently, and detects conflicts.
	opID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	r1 := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"hint":"first try","op_id":"`+opID+`"}`)
	if r1.Code != http.StatusOK {
		t.Fatalf("first retry with op_id = %d: %s", r1.Code, r1.Body.String())
	}
	commentsAfterFirst := len(rig.linear.issue("SHL-2").comments)

	opLookup := doPlanReq(t, rig.router, http.MethodGet, gridv2.OpLookupPath(opID), "")
	if opLookup.Code != http.StatusOK || !strings.Contains(opLookup.Body.String(), `"committed"`) {
		t.Fatalf("GET op lookup = %d: %s", opLookup.Code, opLookup.Body.String())
	}

	r2 := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"hint":"first try","op_id":"`+opID+`"}`)
	if r2.Code != http.StatusOK {
		t.Fatalf("replay retry = %d: %s", r2.Code, r2.Body.String())
	}
	var replayBody struct {
		IdempotentReplay bool   `json:"idempotent_replay"`
		OpID             string `json:"op_id"`
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &replayBody)
	if !replayBody.IdempotentReplay || replayBody.OpID != opID {
		t.Fatalf("expected idempotent_replay=true, got %+v (%s)", replayBody, r2.Body.String())
	}
	if got := len(rig.linear.issue("SHL-2").comments); got != commentsAfterFirst {
		t.Fatalf("idempotent replay posted duplicate comment: %d -> %d", commentsAfterFirst, got)
	}

	conflict := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"hint":"different hint","op_id":"`+opID+`"}`)
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "idempotency_conflict") {
		t.Fatalf("expected 409 idempotency_conflict, got %d: %s", conflict.Code, conflict.Body.String())
	}

	// 2. clone-and-retry fences on owner_host without touching hop or Linear.
	mh := &mockHopOps{
		listRes: hop.ListResult{
			Status: hop.StatusReady,
			Repos:  []hop.Repo{{Name: "payments", Path: "/code/payments", URL: "git@github.com:org/payments.git", Cloned: false}},
		},
		cloneRes: hop.CloneResult{
			OK:   true,
			Repo: hop.Repo{Name: "payments", Path: "/code/payments", Cloned: true},
		},
	}
	rig.srv.hop = mh

	rig.linear.mu.Lock()
	rig.linear.content = "## Goal\nTest.\n\n## Policy\n- authority: build\n- owner_host: remote-box\n"
	rig.linear.issue("SHL-2").state = linear.StateInProgress
	rig.linear.mu.Unlock()

	fenced := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments"}`)
	if fenced.Code != http.StatusConflict || mh.cloneCalled || rig.linear.issue("SHL-2").state != linear.StateInProgress {
		t.Fatalf("non-owner host clone-and-retry must fail closed 409: code=%d cloneCalled=%v state=%s body=%s", fenced.Code, mh.cloneCalled, rig.linear.issue("SHL-2").state, fenced.Body.String())
	}

	// Restore local ownership.
	rig.linear.mu.Lock()
	rig.linear.content = "## Goal\nTest.\n\n## Policy\n- authority: build\n"
	rig.linear.mu.Unlock()

	// 3. clone-and-retry returns structured error on auth failure without mutating Linear,
	//    and redacts embedded URL credentials.
	secretCred := "ghp_super_secret_token_999"
	mh.cloneErr = errors.New("Authentication failed for 'https://alice:" + secretCred + "@github.com/org/payments.git'")
	authFail := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments"}`)
	if authFail.Code != http.StatusUnprocessableEntity || !strings.Contains(authFail.Body.String(), "clone_auth_failed") || rig.linear.issue("SHL-2").state != linear.StateInProgress {
		t.Fatalf("expected 422 clone_auth_failed without Linear mutation: code=%d state=%s body=%s", authFail.Code, rig.linear.issue("SHL-2").state, authFail.Body.String())
	}
	if strings.Contains(authFail.Body.String(), secretCred) {
		t.Fatalf("credential leaked in clone-and-retry HTTP error body: %s", authFail.Body.String())
	}

	// 3b. Empty directory without .git is NOT treated as alreadyOnDisk (still invokes hop clone).
	emptyNonGitDir := t.TempDir()
	mh.listRes.Repos[0].Path = emptyNonGitDir
	mh.cloneErr = errors.New("simulated clone failure")
	mh.cloneCalled = false
	nonGitResp := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments"}`)
	if nonGitResp.Code != http.StatusUnprocessableEntity || !mh.cloneCalled {
		t.Fatalf("expected empty non-git dir to invoke hop clone: code=%d cloneCalled=%v body=%s", nonGitResp.Code, mh.cloneCalled, nonGitResp.Body.String())
	}
	// Directory containing .git skips hop clone.
	if err := os.MkdirAll(filepath.Join(emptyNonGitDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	mh.cloneCalled = false
	gitDirResp := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments"}`)
	if gitDirResp.Code != http.StatusOK || mh.cloneCalled {
		t.Fatalf("expected .git dir to satisfy alreadyOnDisk without clone: code=%d cloneCalled=%v body=%s", gitDirResp.Code, mh.cloneCalled, gitDirResp.Body.String())
	}
	mh.listRes.Repos[0].Path = "/code/payments"
	rig.linear.mu.Lock()
	rig.linear.issue("SHL-2").state = linear.StateInProgress
	rig.linear.mu.Unlock()

	// 4. clone-and-retry succeeds for registered repo and replays with same op_id without re-cloning.
	mh.cloneErr = nil
	mh.cloneCalled = false
	cloneOpID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	cr1 := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments","hint":"cloned","op_id":"`+cloneOpID+`"}`)
	if cr1.Code != http.StatusOK || !mh.cloneCalled || mh.cloneName != "payments" {
		t.Fatalf("clone-and-retry failed: code=%d called=%v name=%q body=%s", cr1.Code, mh.cloneCalled, mh.cloneName, cr1.Body.String())
	}
	if rig.linear.issue("SHL-2").state != linear.StateReady {
		t.Fatalf("expected SHL-2 Ready, got %s", rig.linear.issue("SHL-2").state)
	}
	mh.cloneCalled = false
	cr2 := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments","hint":"cloned","op_id":"`+cloneOpID+`"}`)
	if cr2.Code != http.StatusOK || mh.cloneCalled || !strings.Contains(cr2.Body.String(), `"idempotent_replay":true`) {
		t.Fatalf("expected idempotent replay without re-clone: code=%d called=%v body=%s", cr2.Code, mh.cloneCalled, cr2.Body.String())
	}

	// 5. clone-and-retry via validated URL works and invalid URL fails 400.
	badURL := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"url":"file:///etc/passwd"}`)
	if badURL.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for file:// URL, got %d: %s", badURL.Code, badURL.Body.String())
	}
	mh.cloneURLRes = hop.CloneResult{OK: true, Repo: hop.Repo{Name: "payments", Path: "/code/payments", URL: "https://github.com/org/payments.git", Cloned: true}}
	urlOK := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"url":"https://github.com/org/payments.git","group":"work"}`)
	if urlOK.Code != http.StatusOK || !mh.cloneURLCalled || mh.cloneURLGroup != "work" {
		t.Fatalf("clone-and-retry by URL failed: code=%d called=%v group=%q body=%s", urlOK.Code, mh.cloneURLCalled, mh.cloneURLGroup, urlOK.Body.String())
	}

	// 6. Live worker tab blocks retry and clone-and-retry with 409 attempt_already_running.
	rig.linear.mu.Lock()
	rig.linear.issue("SHL-2").state = linear.StateInProgress
	rig.linear.mu.Unlock()
	tabRes, err := rig.svc.SpawnOperatorTab(t.Context(), gridpages.OperatorTabSpec{
		Title:     "shl-2-worker",
		Cwd:       t.TempDir(),
		Argv:      []string{"/bin/sh", "-c", "sleep 30"},
		PlanKey:   "x:" + planSlug,
		PlanIssue: "SHL-2",
	})
	if err != nil {
		t.Fatalf("SpawnOperatorTab: %v", err)
	}
	liveRetry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{}`)
	if liveRetry.Code != http.StatusConflict || !strings.Contains(liveRetry.Body.String(), "attempt_already_running") || !strings.Contains(liveRetry.Body.String(), tabRes.TabID) {
		t.Fatalf("expected 409 attempt_already_running with tab_id=%s, got %d: %s", tabRes.TabID, liveRetry.Code, liveRetry.Body.String())
	}
	liveCloneRetry := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments"}`)
	if liveCloneRetry.Code != http.StatusConflict || !strings.Contains(liveCloneRetry.Body.String(), "attempt_already_running") {
		t.Fatalf("expected 409 attempt_already_running on clone-and-retry, got %d: %s", liveCloneRetry.Code, liveCloneRetry.Body.String())
	}
}

func TestPlanSoleWriter_InFlightCrossScopeConflictAndFollower422(t *testing.T) {
	rig := newGridPlanRig(t)
	started := make(chan struct{})
	release := make(chan struct{})
	rig.srv.hop = &blockingCloneHopOps{
		listRes: hop.ListResult{
			Status: hop.StatusReady,
			Repos:  []hop.Repo{{Name: "payments", Path: "/code/payments", Cloned: false}},
		},
		started: started,
		release: release,
		cloneErr: errors.New("Permission denied (publickey)"),
	}

	opID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}

	var (
		wg          sync.WaitGroup
		leaderRec   *httptest.ResponseRecorder
		followerRec *httptest.ResponseRecorder
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		leaderRec = doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments","op_id":"`+opID+`"}`)
	}()
	<-started

	// Concurrent cross-scope op_id collision on /retry must immediately return 409 idempotency_conflict.
	crossScope := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"hint":"other","op_id":"`+opID+`"}`)
	if crossScope.Code != http.StatusConflict || !strings.Contains(crossScope.Body.String(), "idempotency_conflict") {
		t.Fatalf("expected 409 idempotency_conflict on cross-scope collision, got %d: %s", crossScope.Code, crossScope.Body.String())
	}

	// Concurrent same-scope follower waits for leader and receives 422 clone_auth_failed (not 500).
	wg.Add(1)
	go func() {
		defer wg.Done()
		followerRec = doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/clone-and-retry", `{"repo":"payments","op_id":"`+opID+`"}`)
	}()
	close(release)
	wg.Wait()

	if leaderRec.Code != http.StatusUnprocessableEntity || !strings.Contains(leaderRec.Body.String(), "clone_auth_failed") {
		t.Fatalf("leader got %d: %s", leaderRec.Code, leaderRec.Body.String())
	}
	if followerRec.Code != http.StatusUnprocessableEntity || !strings.Contains(followerRec.Body.String(), "clone_auth_failed") {
		t.Fatalf("follower got %d: %s", followerRec.Code, followerRec.Body.String())
	}
}

func TestPlanMaxWorkers_LiveSettingsUpdateReflectsInViewListAndTick(t *testing.T) {
	rig := newGridPlanRig(t)

	// Bind the plan to this host so GET /api/plans and POST /api/plans/{id}/tick work.
	listed0, err := rig.pb.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.pb.Bind(t.Context(), gridv2.BindPlanReq{
		ExpectedRev: listed0.Rev,
		PlanKey:     "x:" + planSlug,
	}); err != nil {
		t.Fatal(err)
	}

	// Build a graph with 4 Ready research issues (no repo override -> resolves to
	// OperatorRoot) and high review_cap so worker cap alone gates WAITING_CAPACITY.
	rig.linear.mu.Lock()
	rig.linear.content = "## Policy\n- authority: build\n- review_cap: 10\n"
	rig.linear.issues = []*fakeIssue{
		{key: "SHL-1", title: "Task 1", kind: "research", state: "Ready"},
		{key: "SHL-2", title: "Task 2", kind: "research", state: "Ready"},
		{key: "SHL-3", title: "Task 3", kind: "research", state: "Ready"},
		{key: "SHL-4", title: "Task 4", kind: "research", state: "Ready"},
	}
	rig.linear.mu.Unlock()

	getDetail := func() map[string]any {
		t.Helper()
		rec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET plan = %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	getListCounts := func() map[string]any {
		t.Helper()
		rec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/plans = %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out["plans"].([]any)[0].(map[string]any)["counts"].(map[string]any)
	}
	dryTick := func(body string) planmachine.TickResult {
		t.Helper()
		rec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/tick", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST tick (%s) = %d: %s", body, rec.Code, rec.Body.String())
		}
		var out planmachine.TickResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Default plan.max_workers is 3: 3 AI_READY, 1 WAITING_CAPACITY (SHL-4).
	detail := getDetail()
	if detail["max_workers"] != float64(3) {
		t.Fatalf("default detail.max_workers = %v, want 3", detail["max_workers"])
	}
	shl4 := detailIssue(t, detail, "SHL-4")
	if shl4["bucket"] != "WAITING_CAPACITY" || shl4["reason"] != "worker cap 3" {
		t.Fatalf("default SHL-4 = %v, want WAITING_CAPACITY (worker cap 3)", shl4)
	}
	if counts := getListCounts(); counts["waiting_capacity"] != float64(1) || counts["ai_ready"] != float64(3) {
		t.Fatalf("default list counts = %v, want waiting_capacity=1 ai_ready=3", counts)
	}
	tickDefault := dryTick(`{"workspace":"` + rig.hostID + `","dry_run":true}`)
	if len(tickDefault.WaitingCapacity) != 1 || tickDefault.WaitingCapacity[0] != "SHL-4 (worker cap 3)" {
		t.Fatalf("default tick WaitingCapacity = %v, want [SHL-4 (worker cap 3)]", tickDefault.WaitingCapacity)
	}

	// 2. Reject invalid out-of-range plan.max_workers via POST /api/settings.
	for _, bad := range []string{`{"plan.max_workers":0}`, `{"plan.max_workers":17}`, `{"plan.max_workers":-2}`, `{"plan.max_workers":"3"}`} {
		rec := postJSON(t, rig.router, "/api/settings", bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /api/settings %s = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
	}

	// 3. Live update plan.max_workers -> 1 via POST /api/settings (no restart).
	// Verify WAITING_CAPACITY counts, detail.max_workers, and tick dispatch cap all reflect 1 immediately.
	if rec := postJSON(t, rig.router, "/api/settings", `{"plan.max_workers":1}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/settings max_workers=1 = %d: %s", rec.Code, rec.Body.String())
	}
	detail = getDetail()
	if detail["max_workers"] != float64(1) {
		t.Fatalf("updated detail.max_workers = %v, want 1", detail["max_workers"])
	}
	for _, key := range []string{"SHL-2", "SHL-3", "SHL-4"} {
		iss := detailIssue(t, detail, key)
		if iss["bucket"] != "WAITING_CAPACITY" || iss["reason"] != "worker cap 1" {
			t.Fatalf("%s = %v, want WAITING_CAPACITY (worker cap 1)", key, iss)
		}
	}
	if counts := getListCounts(); counts["waiting_capacity"] != float64(3) || counts["ai_ready"] != float64(1) {
		t.Fatalf("updated list counts = %v, want waiting_capacity=3 ai_ready=1", counts)
	}
	tickOne := dryTick(`{"workspace":"` + rig.hostID + `","dry_run":true}`)
	if len(tickOne.WaitingCapacity) != 3 {
		t.Fatalf("tick with live setting=1 WaitingCapacity = %v, want 3 held", tickOne.WaitingCapacity)
	}

	// 4. Explicit max_workers > 0 in POST /api/plans/{id}/tick overrides the live setting for that tick.
	tickOverride := dryTick(`{"workspace":"` + rig.hostID + `","dry_run":true,"max_workers":4}`)
	if len(tickOverride.WaitingCapacity) != 0 {
		t.Fatalf("tick with explicit max_workers=4 WaitingCapacity = %v, want 0 held", tickOverride.WaitingCapacity)
	}

	// 5. Live update plan.max_workers -> null resets to default 3.
	if rec := postJSON(t, rig.router, "/api/settings", `{"plan.max_workers":null}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/settings max_workers=null = %d: %s", rec.Code, rec.Body.String())
	}
	detail = getDetail()
	if detail["max_workers"] != float64(3) {
		t.Fatalf("reset detail.max_workers = %v, want 3", detail["max_workers"])
	}
	if counts := getListCounts(); counts["waiting_capacity"] != float64(1) || counts["ai_ready"] != float64(3) {
		t.Fatalf("reset list counts = %v, want waiting_capacity=1 ai_ready=3", counts)
	}
}

type blockingCloneHopOps struct {
	mockHopOps
	listRes  hop.ListResult
	started  chan struct{}
	release  chan struct{}
	once     sync.Once
	cloneErr error
}

func (b *blockingCloneHopOps) List(context.Context) (hop.ListResult, error) {
	return b.listRes, nil
}

func (b *blockingCloneHopOps) Clone(context.Context, string) (hop.CloneResult, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return hop.CloneResult{}, b.cloneErr
}
