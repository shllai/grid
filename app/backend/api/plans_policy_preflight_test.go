package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/autopilot"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
	"grid/internal/prstatus"
)

type stubPRSource struct {
	byKey map[string]prstatus.PRStatus
	snap  map[string]prstatus.PRStatus
}

func (s stubPRSource) Snapshot() map[string]prstatus.PRStatus {
	return s.snap
}

func (s stubPRSource) FindByIssueKey(key string) (prstatus.PRStatus, bool) {
	st, ok := s.byKey[key]
	return st, ok
}

func TestPlanPolicyPreflight_PreviewWorktreeCleanupRetryAndGet(t *testing.T) {
	rig := newGridPlanRig(t)
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)

	// Bind plan to local host.
	bindRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/bind", `{"server":"`+rig.hostID+`"}`)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind = %d: %s", bindRec.Code, bindRec.Body.String())
	}

	// Prepare non-Fab repo with .envrc WORKTREE_INIT_SCRIPT="fab sync" (SHL-134).
	nonFabRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonFabRepo, ".envrc"), []byte("export WORKTREE_INIT_SCRIPT=\"fab sync\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rig.srv.plans.resolveRepo = func(context.Context, string, string) (string, error) {
		return nonFabRepo, nil
	}
	rig.srv.plans.lookupEnv = func(string) (string, bool) { return "", false }

	// Seed Linear project policy + issues (SHL-1 green PR on main, SHL-2 old-base PR, SHL-3 Backlog).
	rig.linear.mu.Lock()
	rig.linear.content = "## Goal\nTest policy preview and preflight.\n\n## Policy\n- authority: build\n- merge_mode: merge-auto\n- base_branch: main\n- review_cap: 3\n"
	for _, iss := range rig.linear.issues {
		switch iss.key {
		case "SHL-1":
			iss.state = linear.StateInReview
			iss.kind = linear.KindBuild
			iss.mode = string(linear.ExecutionModeCode)
		case "SHL-2":
			iss.state = linear.StateInReview
			iss.kind = linear.KindBuild
			iss.mode = string(linear.ExecutionModeCode)
		case "SHL-3":
			iss.state = linear.StateBacklog
			iss.kind = linear.KindBuild
			iss.mode = string(linear.ExecutionModeCode)
		}
	}
	rig.linear.mu.Unlock()

	pr1 := prstatus.PRStatus{
		Number:      101,
		URL:         "https://github.com/o/r/pull/101",
		State:       "open",
		Checks:      "pass",
		BaseRefName: "main",
	}
	pr2 := prstatus.PRStatus{
		Number:      102,
		URL:         "https://github.com/o/r/pull/102",
		State:       "open",
		Checks:      "pass",
		BaseRefName: "release/v0.1",
	}
	rig.srv.plans.prs = stubPRSource{
		byKey: map[string]prstatus.PRStatus{"SHL-1": pr1, "SHL-2": pr2},
		snap:  map[string]prstatus.PRStatus{pr1.URL: pr1, pr2.URL: pr2},
	}

	// Seed Attempt state.yaml with DispatchedBase, LaunchError, and retained worktree.
	pk := operator.PlanKey{Org: "x", Project: planSlug}
	statePath, err := operator.HostStatePath()
	if err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(t.TempDir(), "plan-shllai_"+planSlug+"_shl-2")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	attID2 := planmachine.AutopilotItemID(pk, "SHL-2")
	if err := operator.Mutate(statePath, func(st *operator.State) error {
		st.Attempts = append(st.Attempts, operator.Attempt{
			ID:             attID2,
			Workspace:      rig.hostID,
			PlanKey:        pk,
			IssueKey:       "SHL-2",
			Repo:           nonFabRepo,
			Base:           "release/v0.1",
			DispatchedBase: "release/v0.1",
			Worktree:       wtDir,
			Branch:         "plan-shllai_" + planSlug + "_shl-2",
			AttemptSeq:     1,
			LaunchError: &operator.AttemptError{
				Code:       "worktree_init_failed",
				Phase:      operator.LaunchErrorPhaseWorktreeInit,
				Message:    "wt init exited 7",
				OccurredAt: "2027-01-01T00:00:00Z",
				AttemptSeq: 1,
			},
			Escalated: map[string]interface{}{},
			AddedAt:   "2027-01-01T00:00:00Z",
			UpdatedAt: "2027-01-01T00:00:00Z",
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Stub worktree inspection as dirty initially.
	dirty := true
	rig.srv.plans.inspectWorktree = func(_ context.Context, path string) planmachine.RetargetWorktreeStatus {
		if path == "" {
			return planmachine.RetargetWorktreeStatus{}
		}
		if dirty {
			return planmachine.RetargetWorktreeStatus{
				Path:             path,
				Exists:           true,
				Branch:           "plan-shllai_" + planSlug + "_shl-2",
				Dirty:            true,
				ModifiedCount:    1,
				UnpushedCommits:  1,
				SampleDirtyFiles: []string{"M dirty.go"},
			}
		}
		return planmachine.RetargetWorktreeStatus{
			Path:   path,
			Exists: true,
			Branch: "plan-shllai_" + planSlug + "_shl-2",
		}
	}
	deletedNames := []string{}
	rig.srv.plans.wtDelete = func(_ context.Context, _, wtName string) error {
		deletedNames = append(deletedNames, wtName)
		return nil
	}

	// 1. POST /api/plans/{id}/policy/preview (deliver) -> lists SHL-1 eligible, SHL-2 ineligible old-base, leaves Linear untouched.
	prevRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/policy/preview", `{"authority":"deliver"}`)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("policy/preview = %d: %s", prevRec.Code, prevRec.Body.String())
	}
	var prev planmachine.PolicyPreviewResult
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if !prev.AuthorityPreview.EnablingDeliver || len(prev.AuthorityPreview.EligibleImmediateMerges) != 1 || prev.AuthorityPreview.EligibleImmediateMerges[0].IssueKey != "SHL-1" {
		t.Fatalf("unexpected AuthorityPreview.EligibleImmediateMerges: %+v", prev.AuthorityPreview)
	}
	if len(prev.AuthorityPreview.IneligibleOpenPRs) != 1 || prev.AuthorityPreview.IneligibleOpenPRs[0].IssueKey != "SHL-2" {
		t.Fatalf("unexpected IneligibleOpenPRs: %+v", prev.AuthorityPreview.IneligibleOpenPRs)
	}
	if prev.AuthorityPreview.BacklogUnchangedCount != 1 {
		t.Fatalf("BacklogUnchangedCount = %d, want 1", prev.AuthorityPreview.BacklogUnchangedCount)
	}
	rig.linear.mu.Lock()
	if !strings.Contains(rig.linear.content, "authority: build") {
		rig.linear.mu.Unlock()
		t.Fatalf("policy/preview mutated Linear content")
	}
	rig.linear.mu.Unlock()

	// 2. POST /api/plans/{id}/policy/preview (base_branch) -> lists SHL-1 and SHL-2 in old_base_open_prs.
	basePrevRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/policy/preview", `{"base_branch":"release/v0.2"}`)
	if basePrevRec.Code != http.StatusOK {
		t.Fatalf("base policy/preview = %d: %s", basePrevRec.Code, basePrevRec.Body.String())
	}
	var basePrev planmachine.PolicyPreviewResult
	_ = json.Unmarshal(basePrevRec.Body.Bytes(), &basePrev)
	if !basePrev.BaseBranchPreview.Changing || len(basePrev.BaseBranchPreview.OldBaseOpenPRs) != 2 {
		t.Fatalf("unexpected BaseBranchPreview: %+v", basePrev.BaseBranchPreview)
	}

	// 3. GET /api/plans/{id} exposes base_ref_name, base_mismatch, dispatched_base, worktree, preflight, launch_error, quiet_summary.
	getRec := doPlanReq(t, rig.router, http.MethodGet, "/api/plans/"+planSlug, "")
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET plan = %d: %s", getRec.Code, getRec.Body.String())
	}
	var detail planDetail
	if err := json.Unmarshal(getRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.QuietSummary == nil || detail.QuietSummary.EligibleDeliverPRs != 1 || detail.QuietSummary.OldBasePRs != 1 {
		t.Fatalf("QuietSummary = %+v", detail.QuietSummary)
	}
	var shl2 *planIssueView
	for i := range detail.Issues {
		if detail.Issues[i].Identifier == "SHL-2" {
			shl2 = &detail.Issues[i]
		}
	}
	if shl2 == nil || shl2.PR == nil || !shl2.PR.BaseMismatch || shl2.PR.BaseRefName != "release/v0.1" || shl2.PR.ExpectedBaseBranch != "main" {
		t.Fatalf("SHL-2 PR view = %+v", shl2)
	}
	if shl2.DispatchedBase != "release/v0.1" || shl2.BaseBranchMismatch == nil {
		t.Fatalf("SHL-2 base mismatch = %+v (dispatched=%q)", shl2.BaseBranchMismatch, shl2.DispatchedBase)
	}
	if shl2.Worktree == nil || !shl2.Worktree.Exists || shl2.Worktree.CanSafeCleanup {
		t.Fatalf("SHL-2 Worktree = %+v", shl2.Worktree)
	}
	if shl2.Preflight == nil || shl2.Preflight.Status != planmachine.PreflightError || shl2.Preflight.Code != "worktree_init_fab_mismatch" {
		t.Fatalf("SHL-2 Preflight = %+v", shl2.Preflight)
	}
	if shl2.LaunchError == nil || shl2.LaunchError.Phase != operator.LaunchErrorPhaseWorktreeInit {
		t.Fatalf("SHL-2 LaunchError = %+v", shl2.LaunchError)
	}

	// 4. POST /api/plans/{id}/issues/SHL-2/preflight returns structured mismatch.
	pfRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/preflight", `{}`)
	if pfRec.Code != http.StatusOK {
		t.Fatalf("POST preflight = %d: %s", pfRec.Code, pfRec.Body.String())
	}
	var pfOut struct {
		Issue     string                              `json:"issue"`
		Preflight planmachine.PlanLaunchPreflightView `json:"preflight"`
	}
	_ = json.Unmarshal(pfRec.Body.Bytes(), &pfOut)
	if pfOut.Preflight.Code != "worktree_init_fab_mismatch" {
		t.Fatalf("POST preflight = %+v", pfOut)
	}

	// 5. Protected worktree: Safe cleanup & Fresh retry both return 409 worktree_protected without touching wtDelete or LaunchError.
	cleanDirty := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/worktree/cleanup", `{}`)
	if cleanDirty.Code != http.StatusConflict || !strings.Contains(cleanDirty.Body.String(), "worktree_protected") {
		t.Fatalf("dirty cleanup = %d: %s", cleanDirty.Code, cleanDirty.Body.String())
	}
	if len(deletedNames) != 0 {
		t.Fatalf("wtDelete called on dirty worktree: %v", deletedNames)
	}

	badMode := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"worktree_mode":"nuke"}`)
	if badMode.Code != http.StatusBadRequest {
		t.Fatalf("bad worktree_mode = %d, want 400", badMode.Code)
	}

	freshDirty := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"worktree_mode":"fresh"}`)
	if freshDirty.Code != http.StatusConflict || !strings.Contains(freshDirty.Body.String(), "worktree_protected") {
		t.Fatalf("dirty fresh retry = %d: %s", freshDirty.Code, freshDirty.Body.String())
	}
	if !strings.Contains(freshDirty.Body.String(), "worktree_init_failed") || !strings.Contains(freshDirty.Body.String(), "retry_error") {
		t.Fatalf("dirty fresh retry response must include both launch_error and retry_error: %s", freshDirty.Body.String())
	}

	// Verify LaunchError survived and RetryError was recorded in state.yaml.
	items, _ := autopilot.SnapshotPlanQueue(statePath, pk)
	if len(items) != 1 || items[0].LaunchError == nil || items[0].LaunchError.Code != "worktree_init_failed" || items[0].RetryError == nil || items[0].RetryError.Code != "worktree_protected" {
		t.Fatalf("state.yaml errors after dirty fresh retry: %+v", items)
	}

	// 6. Resume retry keeps retained worktree intact.
	resumeRec := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"worktree_mode":"resume"}`)
	if resumeRec.Code != http.StatusOK {
		t.Fatalf("resume retry = %d: %s", resumeRec.Code, resumeRec.Body.String())
	}
	items, _ = autopilot.SnapshotPlanQueue(statePath, pk)
	if items[0].Worktree == "" {
		t.Fatalf("resume retry cleared worktree pointer: %+v", items[0])
	}

	// 7. Clean worktree: Safe cleanup deletes via wtDelete and clears pointers (with op_id replay).
	dirty = false
	opID, _ := gridv2.NewOpID()
	cleanOK := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/worktree/cleanup", `{"op_id":"`+opID+`"}`)
	if cleanOK.Code != http.StatusOK {
		t.Fatalf("clean cleanup = %d: %s", cleanOK.Code, cleanOK.Body.String())
	}
	var cleanResp planWorktreeCleanupResponse
	_ = json.Unmarshal(cleanOK.Body.Bytes(), &cleanResp)
	if !cleanResp.Removed || len(deletedNames) != 1 {
		t.Fatalf("expected clean removal: resp=%+v deleted=%v", cleanResp, deletedNames)
	}
	cleanReplay := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/worktree/cleanup", `{"op_id":"`+opID+`"}`)
	if cleanReplay.Code != http.StatusOK || len(deletedNames) != 1 {
		t.Fatalf("expected idempotent replay without second wtDelete: %d deleted=%v", cleanReplay.Code, deletedNames)
	}
	items, _ = autopilot.SnapshotPlanQueue(statePath, pk)
	if items[0].Worktree != "" {
		t.Fatalf("expected cleared worktree pointer after cleanup: %+v", items[0])
	}

	// 8. Fresh retry on a clean worktree deletes it via wtDelete and moves issue to Ready.
	wtDir2 := filepath.Join(t.TempDir(), "plan-x_"+planSlug+"_shl-2")
	if err := os.MkdirAll(wtDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := operator.Mutate(statePath, func(st *operator.State) error {
		st.Attempts[0].Worktree = wtDir2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	freshClean := doPlanReq(t, rig.router, http.MethodPost, "/api/plans/"+planSlug+"/issues/SHL-2/retry", `{"worktree_mode":"fresh"}`)
	if freshClean.Code != http.StatusOK || len(deletedNames) != 2 {
		t.Fatalf("clean fresh retry = %d (deleted=%v): %s", freshClean.Code, deletedNames, freshClean.Body.String())
	}
	items, _ = autopilot.SnapshotPlanQueue(statePath, pk)
	if items[0].Worktree != "" {
		t.Fatalf("expected cleared worktree pointer after fresh retry: %+v", items[0])
	}
}
