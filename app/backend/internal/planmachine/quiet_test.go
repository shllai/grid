package planmachine

import (
	"strings"
	"testing"

	"grid/internal/linear"
)

func TestParseQuietEnums(t *testing.T) {
	for _, st := range []QuietPlanState{QuietStateComplete, QuietStatePaused, QuietStateActive, QuietStateQuiet} {
		got, err := ParseQuietPlanState(string(st))
		if err != nil || got != st {
			t.Errorf("ParseQuietPlanState(%q) = (%q, %v)", st, got, err)
		}
	}
	if _, err := ParseQuietPlanState("bogus"); err == nil {
		t.Error("expected error for invalid QuietPlanState")
	}

	for _, ak := range []QuietActionKind{
		QuietActionNone,
		QuietActionResumeDispatch,
		QuietActionOpenNeedsYou,
		QuietActionPromoteAuthority,
		QuietActionReviewOldBasePRs,
		QuietActionAssignOperator,
		QuietActionBindHost,
		QuietActionPromoteBacklog,
		QuietActionInspectIssue,
	} {
		got, err := ParseQuietActionKind(string(ak))
		if err != nil || got != ak {
			t.Errorf("ParseQuietActionKind(%q) = (%q, %v)", ak, got, err)
		}
	}
	if _, err := ParseQuietActionKind("bogus"); err == nil {
		t.Error("expected error for invalid QuietActionKind")
	}
}

func TestComputeQuietSummary_AllStates(t *testing.T) {
	t.Run("complete", func(t *testing.T) {
		got := ComputeQuietSummary(nil, linear.FrontierSummary{PlanComplete: true}, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStateComplete || got.NextActionKind != QuietActionNone {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("paused", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{State: "paused"}}
		got := ComputeQuietSummary(g, linear.FrontierSummary{}, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStatePaused || got.NextActionKind != QuietActionResumeDispatch {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("no host bound", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild}}}
		got := ComputeQuietSummary(g, linear.FrontierSummary{}, QuietSummaryOptions{})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionBindHost {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("active workers", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild}}}
		f := linear.FrontierSummary{Running: []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-1"}}}}
		got := ComputeQuietSummary(g, f, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStateActive || got.TargetIssueKey != "SHL-1" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("old base PRs", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityDeliver, BaseBranch: "release/v0.2"}}}
		got := ComputeQuietSummary(g, linear.FrontierSummary{}, QuietSummaryOptions{HasOwnerHost: true, OldBasePRKeys: []string{"SHL-180"}})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionReviewOldBasePRs || got.OldBasePRs != 1 || got.TargetIssueKey != "SHL-180" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("needs you", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild}}}
		f := linear.FrontierSummary{HumanFrontier: []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-9"}, Reason: "Choose execution mode"}}}
		got := ComputeQuietSummary(g, f, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionOpenNeedsYou || got.TargetIssueKey != "SHL-9" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("green PRs waiting under build authority", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild}}}
		got := ComputeQuietSummary(g, linear.FrontierSummary{}, QuietSummaryOptions{HasOwnerHost: true, EligibleDeliverPRs: 2})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionPromoteAuthority || got.EligibleDeliverPRs != 2 {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("explore authority holding builds", func(t *testing.T) {
		g := &linear.PlanGraph{
			Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityExplore}},
			Issues:  []linear.Issue{{Identifier: "SHL-2", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady}},
		}
		got := ComputeQuietSummary(g, linear.FrontierSummary{}, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionPromoteAuthority || !strings.Contains(got.Why, "explore") {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("review cap reached", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild, ReviewCap: 1}}}
		f := linear.FrontierSummary{
			InReview:   []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-1"}}},
			AIFrontier: []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-2"}}},
		}
		got := ComputeQuietSummary(g, f, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStateQuiet || !strings.Contains(got.Why, "Review cap") {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("operator queued without Plan Operator", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild}}}
		f := linear.FrontierSummary{
			AIFrontier: []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-3", ExecutionMode: linear.ExecutionModeOperator}}},
		}
		got := ComputeQuietSummary(g, f, QuietSummaryOptions{HasOwnerHost: true, HasPlanOperator: false})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionAssignOperator || got.TargetIssueKey != "SHL-3" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("backlog only", func(t *testing.T) {
		g := &linear.PlanGraph{Project: linear.Project{Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild}}}
		f := linear.FrontierSummary{Backlog: []linear.ClassifiedIssue{{Issue: linear.Issue{Identifier: "SHL-4"}}}}
		got := ComputeQuietSummary(g, f, QuietSummaryOptions{HasOwnerHost: true})
		if got.State != QuietStateQuiet || got.NextActionKind != QuietActionPromoteBacklog || got.TargetIssueKey != "SHL-4" {
			t.Fatalf("got = %+v", got)
		}
	})
}
