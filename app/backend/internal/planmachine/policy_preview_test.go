package planmachine

import (
	"strings"
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
)

func strPtr(s string) *string { return &s }

func TestPreviewPolicy_AuthorityDeliver(t *testing.T) {
	g := &linear.PlanGraph{
		Project: linear.Project{
			ID:     "proj-1",
			SlugID: "960a9fcf1722",
			Name:   "Grid Pages",
			Policy: linear.ProjectPolicy{
				Authority:  linear.AuthorityBuild,
				MergeMode:  linear.MergeModeMergeAuto,
				BaseBranch: "main",
				ReviewCap:  3,
			},
		},
		Issues: []linear.Issue{
			{
				ID:             "i1",
				Identifier:     "SHL-185",
				Title:          "Green PR on main",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeFab,
				CanonicalState: linear.StateInReview,
			},
			{
				ID:             "i2",
				Identifier:     "SHL-186",
				Title:          "Old-base PR",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeCode,
				CanonicalState: linear.StateInReview,
			},
			{
				ID:             "i3",
				Identifier:     "SHL-187",
				Title:          "Completed draft PR",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeFab,
				CanonicalState: linear.StateInReview,
				Result:         &linear.ResultRecord{Body: "## Result\nDone", UpdatedAt: time.Now()},
			},
			{
				ID:             "i4",
				Identifier:     "SHL-188",
				Title:          "Failing checks PR",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeCode,
				CanonicalState: linear.StateInReview,
			},
			{
				ID:             "i5",
				Identifier:     "SHL-189",
				Title:          "Backlog item",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeFab,
				CanonicalState: linear.StateBacklog,
			},
		},
	}

	env := PolicyPreviewEnv{
		PlanKey:    testPlanKey,
		PanesKnown: true,
		Panes:      map[string]operator.PaneInfo{},
		Overlays: map[string]PolicyPreviewIssueOverlay{
			"SHL-185": {
				PR:      &PRInfo{Number: 23, URL: "https://github.com/o/r/pull/23", State: PROpen, BaseRefName: "main", ChecksGreen: true},
				PRKnown: true,
				Checks:  "pass",
			},
			"SHL-186": {
				PR:      &PRInfo{Number: 24, URL: "https://github.com/o/r/pull/24", State: PROpen, BaseRefName: "release/v0.1", ChecksGreen: true},
				PRKnown: true,
				Checks:  "pass",
			},
			"SHL-187": {
				Attempt: &autopilot.QueueSnapshotItem{ID: AutopilotItemID(testPlanKey, "SHL-187"), Done: true},
				PR:      &PRInfo{Number: 25, URL: "https://github.com/o/r/pull/25", State: PROpen, BaseRefName: "main", IsDraft: true, ChecksGreen: true},
				PRKnown: true,
				Checks:  "pass",
			},
			"SHL-188": {
				PR:      &PRInfo{Number: 26, URL: "https://github.com/o/r/pull/26", State: PROpen, BaseRefName: "main", ChecksGreen: false},
				PRKnown: true,
				Checks:  "fail",
			},
		},
	}

	res, err := PreviewPolicy(g, linear.PolicyPatch{Authority: strPtr("deliver")}, env)
	if err != nil {
		t.Fatalf("PreviewPolicy: %v", err)
	}
	if !res.AuthorityPreview.EnablingDeliver {
		t.Fatal("EnablingDeliver = false, want true")
	}
	if res.CurrentPolicy.Authority != linear.AuthorityBuild || res.ProposedPolicy.Authority != linear.AuthorityDeliver {
		t.Fatalf("unexpected authorities: cur=%q prop=%q", res.CurrentPolicy.Authority, res.ProposedPolicy.Authority)
	}
	if res.AuthorityPreview.BacklogUnchangedCount != 1 {
		t.Fatalf("BacklogUnchangedCount = %d, want 1", res.AuthorityPreview.BacklogUnchangedCount)
	}
	if !strings.Contains(strings.ToLower(res.AuthorityPreview.ReleaseAuthorizationNote), "release") {
		t.Fatalf("missing release authorization note: %q", res.AuthorityPreview.ReleaseAuthorizationNote)
	}

	if len(res.AuthorityPreview.EligibleImmediateMerges) != 2 {
		t.Fatalf("EligibleImmediateMerges = %+v, want 2 (#23, #25)", res.AuthorityPreview.EligibleImmediateMerges)
	}
	if res.AuthorityPreview.EligibleImmediateMerges[0].IssueKey != "SHL-185" || res.AuthorityPreview.EligibleImmediateMerges[0].WouldReadyDraft {
		t.Errorf("unexpected first eligible item: %+v", res.AuthorityPreview.EligibleImmediateMerges[0])
	}
	if res.AuthorityPreview.EligibleImmediateMerges[1].IssueKey != "SHL-187" || !res.AuthorityPreview.EligibleImmediateMerges[1].WouldReadyDraft {
		t.Errorf("unexpected second eligible item (draft): %+v", res.AuthorityPreview.EligibleImmediateMerges[1])
	}

	if len(res.AuthorityPreview.IneligibleOpenPRs) != 2 {
		t.Fatalf("IneligibleOpenPRs = %+v, want 2 (#24, #26)", res.AuthorityPreview.IneligibleOpenPRs)
	}
	if !strings.Contains(res.AuthorityPreview.IneligibleOpenPRs[0].Reason, "release/v0.1") {
		t.Errorf("expected base mismatch reason for SHL-186, got %+v", res.AuthorityPreview.IneligibleOpenPRs[0])
	}
	if !strings.Contains(res.AuthorityPreview.IneligibleOpenPRs[1].Reason, "fail") {
		t.Errorf("expected CI fail reason for SHL-188, got %+v", res.AuthorityPreview.IneligibleOpenPRs[1])
	}
}

func TestPreviewPolicy_BaseBranchForwardOnly(t *testing.T) {
	g := &linear.PlanGraph{
		Project: linear.Project{
			ID:     "proj-1",
			SlugID: "960a9fcf1722",
			Policy: linear.ProjectPolicy{
				Authority:  linear.AuthorityDeliver,
				MergeMode:  linear.MergeModeMergeAuto,
				BaseBranch: "main",
				ReviewCap:  3,
			},
		},
		Issues: []linear.Issue{
			{
				ID:             "i1",
				Identifier:     "SHL-180",
				Title:          "Open PR on main",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeCode,
				CanonicalState: linear.StateInReview,
			},
			{
				ID:             "i2",
				Identifier:     "SHL-181",
				Title:          "Active worker on main",
				Kind:           linear.KindBuild,
				ExecutionMode:  linear.ExecutionModeCode,
				CanonicalState: linear.StateInProgress,
			},
		},
	}

	env := PolicyPreviewEnv{
		PlanKey:    testPlanKey,
		PanesKnown: true,
		Panes:      map[string]operator.PaneInfo{"tab_111111111111": {PaneID: "tab_111111111111", AgentState: "active"}},
		Overlays: map[string]PolicyPreviewIssueOverlay{
			"SHL-180": {
				PR:             &PRInfo{Number: 80, URL: "https://github.com/o/r/pull/80", State: PROpen, BaseRefName: "main", ChecksGreen: true},
				PRKnown:        true,
				DispatchedBase: "main",
			},
			"SHL-181": {
				Attempt: &autopilot.QueueSnapshotItem{
					ID:             AutopilotItemID(testPlanKey, "SHL-181"),
					Pane:           "tab_111111111111",
					Branch:         "plan-shllai_abc123def456_shl-181",
					DispatchedBase: "main",
				},
			},
		},
	}

	res, err := PreviewPolicy(g, linear.PolicyPatch{BaseBranch: strPtr("release/v0.2")}, env)
	if err != nil {
		t.Fatalf("PreviewPolicy: %v", err)
	}
	if res.AuthorityPreview.EnablingDeliver {
		t.Error("EnablingDeliver should be false when already deliver")
	}
	if !res.BaseBranchPreview.Changing || res.BaseBranchPreview.PreviousBase != "main" || res.BaseBranchPreview.ProposedBase != "release/v0.2" {
		t.Fatalf("unexpected BaseBranchPreview header: %+v", res.BaseBranchPreview)
	}
	if len(res.BaseBranchPreview.OldBaseOpenPRs) != 1 || res.BaseBranchPreview.OldBaseOpenPRs[0].IssueKey != "SHL-180" || res.BaseBranchPreview.OldBaseOpenPRs[0].PRBase != "main" {
		t.Fatalf("OldBaseOpenPRs = %+v", res.BaseBranchPreview.OldBaseOpenPRs)
	}
	if len(res.BaseBranchPreview.InFlightWorkersUnchanged) != 1 || res.BaseBranchPreview.InFlightWorkersUnchanged[0].IssueKey != "SHL-181" || res.BaseBranchPreview.InFlightWorkersUnchanged[0].DispatchedBase != "main" {
		t.Fatalf("InFlightWorkersUnchanged = %+v", res.BaseBranchPreview.InFlightWorkersUnchanged)
	}
	if len(res.AuthorityPreview.EligibleImmediateMerges) != 0 {
		t.Fatalf("old-base PR must not be eligible for auto-merge under new base_branch: %+v", res.AuthorityPreview.EligibleImmediateMerges)
	}
}

func TestPreviewPolicy_ValidationErrors(t *testing.T) {
	g := &linear.PlanGraph{Project: linear.Project{SlugID: "p"}}
	if _, err := PreviewPolicy(nil, linear.PolicyPatch{Authority: strPtr("deliver")}, PolicyPreviewEnv{}); err == nil {
		t.Fatal("expected error for nil graph")
	}
	if _, err := PreviewPolicy(g, linear.PolicyPatch{}, PolicyPreviewEnv{}); err == nil {
		t.Fatal("expected error for empty patch")
	}
	if _, err := PreviewPolicy(g, linear.PolicyPatch{Authority: strPtr("invalid")}, PolicyPreviewEnv{}); err == nil {
		t.Fatal("expected error for invalid authority")
	}
}
