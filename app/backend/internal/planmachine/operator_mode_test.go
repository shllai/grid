package planmachine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/linear"
	"grid/internal/operator"
)

func TestClaimAndReportOperatorIssue_PassHoldAndTakeover(t *testing.T) {
	ctx := context.Background()
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	pk := testPlanKey
	tabA := "tab_aaaaaaaaaaaa"
	tabB := "tab_bbbbbbbbbbbb"
	now := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	fl := newFakeLinear(linear.ProjectPolicy{
		Authority: linear.AuthorityDeliver,
		MergeMode: linear.MergeModeMergeAuto,
	},
		linear.Issue{ID: "i0", Identifier: "SHL-0", Title: "Upstream", ExecutionMode: linear.ExecutionModeAgent, CanonicalState: linear.StateDone, Result: &linear.ResultRecord{Hash: "h0", Body: "## Result\nUpstream v1"}},
		linear.Issue{ID: "i1", Identifier: "SHL-1", Title: "Op task", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateReady, BlockedBy: []string{"SHL-0"}},
		linear.Issue{ID: "i2", Identifier: "SHL-2", Title: "Blocked op", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateReady, BlockedBy: []string{"SHL-1"}},
		linear.Issue{ID: "i3", Identifier: "SHL-3", Title: "Code task", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady},
	)

	// 1. Precondition refusals on Claim.
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
	}); !hasOpCode(err, OpModeErrOperatorUnassigned) {
		t.Fatalf("expected OpModeErrOperatorUnassigned, got %v", err)
	}
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-3", OperatorTabID: tabA,
	}); !hasOpCode(err, OpModeErrWrongMode) {
		t.Fatalf("expected OpModeErrWrongMode on code issue, got %v", err)
	}
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-2", OperatorTabID: tabA,
	}); !hasOpCode(err, OpModeErrIssueBlocked) {
		t.Fatalf("expected OpModeErrIssueBlocked on SHL-2, got %v", err)
	}
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1", OperatorTabID: tabA, CallerTabID: tabB,
	}); !hasOpCode(err, OpModeErrOperatorMismatch) {
		t.Fatalf("expected OpModeErrOperatorMismatch for non-operator tab, got %v", err)
	}

	// 2. Successful claim by tabA moves Linear to In Progress & records AttemptSeq 1.
	claimRes, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1", OperatorTabID: tabA, CallerTabID: tabA, Now: clock,
	})
	if err != nil {
		t.Fatalf("ClaimOperatorIssue: %v", err)
	}
	if claimRes.AttemptSeq != 1 || claimRes.State != linear.StateInProgress || claimRes.AlreadyActive {
		t.Fatalf("unexpected claimRes: %+v", claimRes)
	}
	if fl.graph.Issues[1].CanonicalState != linear.StateInProgress {
		t.Fatalf("Linear state = %q, want In Progress", fl.graph.Issues[1].CanonicalState)
	}

	// Idempotent re-claim by same tabA returns AlreadyActive=true.
	replayRes, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1", OperatorTabID: tabA, Now: clock,
	})
	if err != nil || !replayRes.AlreadyActive || replayRes.AttemptSeq != 1 {
		t.Fatalf("idempotent claim = (%+v, %v)", replayRes, err)
	}

	// 3. Empty --pass and empty --hold fail closed.
	if _, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1", OperatorTabID: tabA, Status: operator.OperatorReportPass, Evidence: "  ",
	}); !hasOpCode(err, OpModeErrInvalidInput) {
		t.Fatalf("expected OpModeErrInvalidInput on empty --pass, got %v", err)
	}
	if _, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1", OperatorTabID: tabA, Status: operator.OperatorReportHold,
	}); !hasOpCode(err, OpModeErrInvalidInput) {
		t.Fatalf("expected OpModeErrInvalidInput on empty --hold, got %v", err)
	}

	// 4. --hold records missing checks, posts OperatorHold alert, keeps DoneAt nil and SHL-2 blocked.
	now = now.Add(time.Minute)
	holdRes, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabA, Status: operator.OperatorReportHold, Evidence: "awaiting staging deploy", MissingChecks: []string{"smoke", "dns"}, Now: clock,
	})
	if err != nil {
		t.Fatalf("ReportOperatorIssue(--hold): %v", err)
	}
	if holdRes.Status != operator.OperatorReportHold || holdRes.Verified || holdRes.State == linear.StateDone {
		t.Fatalf("unexpected holdRes: %+v", holdRes)
	}
	if alertKind, _ := linear.ActiveAlert(fl.graph.Issues[1].Comments); alertKind != linear.AlertOperatorHold {
		t.Fatalf("expected AlertOperatorHold on SHL-1, got %q", alertKind)
	}
	if f := linear.ComputeFrontier(fl.graph); len(f.Blocked) != 1 || f.Blocked[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected SHL-2 still blocked after --hold, got %+v", f.Blocked)
	}

	// Repeated identical --hold without op_id deduplicates the active OperatorHold alert comment.
	countBefore := len(fl.comments["i1"])
	holdReplay, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabA, Status: operator.OperatorReportHold, Evidence: "awaiting staging deploy", MissingChecks: []string{"smoke", "dns"}, Now: clock,
	})
	if err != nil || holdReplay.CommentID == "" || len(fl.comments["i1"]) != countBefore {
		t.Fatalf("duplicate --hold posted extra comment: err=%v countBefore=%d countAfter=%d", err, countBefore, len(fl.comments["i1"]))
	}

	// 5. Plan Operator takeover (tabA -> tabB): releases claim; late report from tabA fails closed.
	now = now.Add(time.Minute)
	if _, err := operator.ReconcileOperatorTakeover(statePath, pk, tabA, tabB, clock); err != nil {
		t.Fatalf("ReconcileOperatorTakeover: %v", err)
	}
	if _, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabB, CallerTabID: tabA, Status: operator.OperatorReportPass, Evidence: "late",
	}); !hasOpCode(err, OpModeErrOperatorMismatch) {
		t.Fatalf("expected OpModeErrOperatorMismatch for demoted tabA, got %v", err)
	}
	if _, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabB, CallerTabID: tabB, Status: operator.OperatorReportPass, Evidence: "before reclaim",
	}); !hasOpCode(err, OpModeErrClaimReleased) {
		t.Fatalf("expected OpModeErrClaimReleased before tabB reclaims, got %v", err)
	}

	// 6. New Operator tabB reclaims -> AttemptSeq increments to 2; --pass with evidence verifies & marks Done.
	now = now.Add(time.Minute)
	reclaimRes, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabB, CallerTabID: tabB, Now: clock,
	})
	if err != nil || reclaimRes.AttemptSeq != 2 || reclaimRes.AlreadyActive {
		t.Fatalf("reclaim = (%+v, %v)", reclaimRes, err)
	}
	now = now.Add(time.Minute)
	passRes, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabB, CallerTabID: tabB, Status: operator.OperatorReportPass, Evidence: "smoke and dns verified", Now: clock,
	})
	if err != nil {
		t.Fatalf("ReportOperatorIssue(--pass): %v", err)
	}
	if !passRes.Verified || passRes.State != linear.StateDone || passRes.AttemptSeq != 2 {
		t.Fatalf("unexpected passRes: %+v", passRes)
	}
	if fl.graph.Issues[1].CanonicalState != linear.StateDone {
		t.Fatalf("Linear SHL-1 = %q, want Done", fl.graph.Issues[1].CanonicalState)
	}
	if fl.graph.Issues[1].Result == nil || !strings.Contains(fl.graph.Issues[1].Result.Body, "smoke and dns verified") {
		t.Fatalf("expected ## Result posted before Done, got %+v", fl.graph.Issues[1].Result)
	}
	// Dependent SHL-2 now unblocks into AIFrontier!
	if f := linear.ComputeFrontier(fl.graph); len(f.AIFrontier) != 2 {
		t.Fatalf("expected SHL-2 and SHL-3 unblocked in AIFrontier, got %+v", f.AIFrontier)
	}
}

func TestReportOperatorIssue_PassRejectsOnUpstreamDrift(t *testing.T) {
	ctx := context.Background()
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	pk := testPlanKey
	tabA := "tab_aaaaaaaaaaaa"

	fl := newFakeLinear(linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto},
		linear.Issue{ID: "i0", Identifier: "SHL-0", Title: "Upstream", ExecutionMode: linear.ExecutionModeAgent, CanonicalState: linear.StateDone, Result: &linear.ResultRecord{Hash: "h0", Body: "## Result\nv1"}},
		linear.Issue{ID: "i1", Identifier: "SHL-1", Title: "Op task", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateReady, BlockedBy: []string{"SHL-0"}},
	)
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1", OperatorTabID: tabA,
	}); err != nil {
		t.Fatal(err)
	}
	// Upstream ## Result changes after claim.
	fl.graph.Issues[0].Result = &linear.ResultRecord{Hash: "h1-drifted", Body: "## Result\nv2"}

	res, err := ReportOperatorIssue(ctx, ReportOperatorInput{
		Linear: fl, StatePath: statePath, PlanKey: pk, ProjectRef: "abc", IssueKey: "SHL-1",
		OperatorTabID: tabA, Status: operator.OperatorReportPass, Evidence: "looks ok",
	})
	if !hasOpCode(err, OpModeErrEvidenceFailed) {
		t.Fatalf("expected OpModeErrEvidenceFailed on drift, got (%+v, %v)", res, err)
	}
	if fl.graph.Issues[1].CanonicalState == linear.StateDone {
		t.Fatal("SHL-1 must NOT be marked Done when upstream drifted")
	}
	st, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Attempts[0].IsDone() {
		t.Fatal("Attempt.DoneAt must stay nil when verification failed")
	}
}

func hasOpCode(err error, code OperatorModeErrorCode) bool {
	var ome *OperatorModeError
	return errors.As(err, &ome) && ome.Code == code
}
