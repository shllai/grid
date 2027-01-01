package planmachine

import (
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
)

func TestVerifyCompletionEvidence_AllFiveModesAndFailClosedGates(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	pk := operator.PlanKey{Org: "shllai", Project: "abc123def456"}
	deliverPolicy := linear.ProjectPolicy{
		Authority:   linear.AuthorityDeliver,
		MergeMode:   linear.MergeModeMergeAuto,
		BaseBranch:  "main",
		DefaultRepo: "grid",
	}
	g := &linear.PlanGraph{
		Project: linear.Project{Policy: deliverPolicy},
		Issues: []linear.Issue{
			{Identifier: "SHL-0", CanonicalState: linear.StateDone, Result: &linear.ResultRecord{Hash: "h1", Body: "## Result\nOK"}},
			{Identifier: "SHL-C", CanonicalState: linear.StateCanceled},
		},
	}

	// 1. fab / code: merged PR passes; open eligible PR passes; closed/wrong-base/red-CI/unknown fail.
	for _, mode := range []linear.ExecutionMode{linear.ExecutionModeFab, linear.ExecutionModeCode} {
		iss := linear.Issue{Identifier: "SHL-1", ExecutionMode: mode}
		if v := VerifyCompletionEvidence(g, iss, mode, EvidenceContext{Policy: deliverPolicy, PRKnown: true, PR: &PRInfo{Number: 10, State: PRMerged}}); !v.OK {
			t.Fatalf("%s merged PR failed: %+v", mode, v)
		}
		if v := VerifyCompletionEvidence(g, iss, mode, EvidenceContext{Policy: deliverPolicy, PRKnown: true, PR: &PRInfo{Number: 11, State: PROpen, BaseRefName: "main", ChecksGreen: true}}); !v.OK {
			t.Fatalf("%s eligible auto-merge PR failed: %+v", mode, v)
		}
		for name, ctx := range map[string]EvidenceContext{
			"unknown PR":  {Policy: deliverPolicy, PRKnown: false},
			"closed PR":   {Policy: deliverPolicy, PRKnown: true, PR: &PRInfo{Number: 12, State: PRClosed}},
			"wrong base":  {Policy: deliverPolicy, PRKnown: true, PR: &PRInfo{Number: 13, State: PROpen, BaseRefName: "dev", ChecksGreen: true}},
			"red checks":  {Policy: deliverPolicy, PRKnown: true, PR: &PRInfo{Number: 14, State: PROpen, BaseRefName: "main", ChecksGreen: false}},
			"build auth":  {Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild, MergeMode: linear.MergeModeMergeAuto}, PRKnown: true, PR: &PRInfo{Number: 15, State: PROpen, ChecksGreen: true}},
		} {
			if v := VerifyCompletionEvidence(g, iss, mode, ctx); v.OK {
				t.Errorf("%s (%s) unexpectedly passed: %+v", mode, name, v)
			}
		}
	}

	// 2. agent: requires current-attempt ## Result (>= DispatchedAt), finished worker, no drift/canceled blocker.
	agentIss := linear.Issue{
		Identifier:    "SHL-2",
		ExecutionMode: linear.ExecutionModeAgent,
		BlockedBy:     []string{"SHL-0"},
		Result:        &linear.ResultRecord{Body: "## Result\nDone", UpdatedAt: t0.Add(time.Minute)},
	}
	agentAtt := &autopilot.QueueSnapshotItem{
		ID:              AutopilotItemID(pk, "SHL-2"),
		Pane:            "tab_1",
		ExecutionMode:   "agent",
		AttemptSeq:      1,
		DispatchedAt:    t0.Format(time.RFC3339),
		UpstreamResults: map[string]autopilot.UpstreamResultSnapshot{"SHL-0": {Hash: "h1"}},
	}
	if v := VerifyCompletionEvidence(g, agentIss, linear.ExecutionModeAgent, EvidenceContext{
		Attempt:      agentAtt,
		HasLivePanes: true,
		PanesKnown:   true,
		Panes:        map[string]operator.PaneInfo{"tab_1": {PaneID: "tab_1", AgentState: "idle"}},
	}); !v.OK {
		t.Fatalf("agent valid evidence failed: %+v", v)
	}
	// Stale ## Result from prior attempt (< DispatchedAt) fails.
	staleIss := agentIss
	staleIss.Result = &linear.ResultRecord{Body: "## Result\nPrior attempt", UpdatedAt: t0.Add(-time.Minute)}
	if v := VerifyCompletionEvidence(g, staleIss, linear.ExecutionModeAgent, EvidenceContext{
		Attempt:      agentAtt,
		HasLivePanes: true,
		PanesKnown:   true,
		Panes:        map[string]operator.PaneInfo{"tab_1": {PaneID: "tab_1", AgentState: "idle"}},
	}); v.OK {
		t.Fatalf("stale prior-attempt ## Result unexpectedly passed: %+v", v)
	}
	// Still-active worker fails.
	if v := VerifyCompletionEvidence(g, agentIss, linear.ExecutionModeAgent, EvidenceContext{
		Attempt:      agentAtt,
		HasLivePanes: true,
		PanesKnown:   true,
		Panes:        map[string]operator.PaneInfo{"tab_1": {PaneID: "tab_1", AgentState: "active"}},
	}); v.OK {
		t.Fatalf("active agent worker unexpectedly passed: %+v", v)
	}
	// Upstream drift fails.
	driftAtt := *agentAtt
	driftAtt.UpstreamResults = map[string]autopilot.UpstreamResultSnapshot{"SHL-0": {Hash: "old-hash"}}
	if v := VerifyCompletionEvidence(g, agentIss, linear.ExecutionModeAgent, EvidenceContext{Attempt: &driftAtt}); v.OK {
		t.Fatalf("drifted agent attempt unexpectedly passed: %+v", v)
	}
	// Canceled blocker fails.
	canceledAgent := agentIss
	canceledAgent.BlockedBy = []string{"SHL-C"}
	if v := VerifyCompletionEvidence(g, canceledAgent, linear.ExecutionModeAgent, EvidenceContext{Attempt: agentAtt}); v.OK {
		t.Fatalf("canceled-blocker agent attempt unexpectedly passed: %+v", v)
	}

	// 3. operator: requires active unreleased claim matching assigned OperatorTabID + --pass + matching AttemptSeq + non-empty evidence.
	opIss := linear.Issue{Identifier: "SHL-3", ExecutionMode: linear.ExecutionModeOperator}
	opTab := "tab_aaaaaaaaaaaa"
	opAtt := &autopilot.QueueSnapshotItem{
		ID:               AutopilotItemID(pk, "SHL-3"),
		ExecutionMode:    "operator",
		AttemptSeq:       2,
		OperatorTabID:    opTab,
		ClaimedAt:        t0.Format(time.RFC3339),
		ReportStatus:     operator.OperatorReportPass,
		ReportEvidence:   "all smoke checks green",
		ReportedAt:       t0.Add(time.Minute).Format(time.RFC3339),
		ReportAttemptSeq: 2,
	}
	if v := VerifyCompletionEvidence(g, opIss, linear.ExecutionModeOperator, EvidenceContext{Attempt: opAtt, OperatorTabID: opTab}); !v.OK {
		t.Fatalf("valid operator --pass failed: %+v", v)
	}
	// Wrong attempt seq, empty evidence, hold, released claim, wrong tab all fail.
	badCases := map[string]func(*autopilot.QueueSnapshotItem){
		"prior attempt seq": func(a *autopilot.QueueSnapshotItem) { a.ReportAttemptSeq = 1 },
		"empty evidence":    func(a *autopilot.QueueSnapshotItem) { a.ReportEvidence = "   " },
		"hold status":       func(a *autopilot.QueueSnapshotItem) { a.ReportStatus = operator.OperatorReportHold },
		"no report":         func(a *autopilot.QueueSnapshotItem) { a.ReportStatus = "" },
		"released claim":    func(a *autopilot.QueueSnapshotItem) { a.ClaimReleasedAt = t0.Format(time.RFC3339) },
		"cleared tab":       func(a *autopilot.QueueSnapshotItem) { a.OperatorTabID = "" },
		"demoted tab":       func(a *autopilot.QueueSnapshotItem) { a.OperatorTabID = "tab_bbbbbbbbbbbb" },
	}
	for name, mut := range badCases {
		cp := *opAtt
		mut(&cp)
		if v := VerifyCompletionEvidence(g, opIss, linear.ExecutionModeOperator, EvidenceContext{Attempt: &cp, OperatorTabID: opTab}); v.OK {
			t.Errorf("operator (%s) unexpectedly passed: %+v", name, v)
		}
	}
	// Empty assigned OperatorTabID in EvidenceContext must fail closed.
	if v := VerifyCompletionEvidence(g, opIss, linear.ExecutionModeOperator, EvidenceContext{Attempt: opAtt, OperatorTabID: ""}); v.OK {
		t.Fatalf("operator with empty ectx.OperatorTabID unexpectedly passed: %+v", v)
	}

	// 4. human: only passes when HumanResolved == true.
	humanIss := linear.Issue{Identifier: "SHL-4", ExecutionMode: linear.ExecutionModeHuman}
	if v := VerifyCompletionEvidence(g, humanIss, linear.ExecutionModeHuman, EvidenceContext{HumanResolved: false}); v.OK {
		t.Fatal("human mode passed without HumanResolved")
	}
	if v := VerifyCompletionEvidence(g, humanIss, linear.ExecutionModeHuman, EvidenceContext{HumanResolved: true}); !v.OK {
		t.Fatalf("human mode failed with HumanResolved: %+v", v)
	}

	// 5. unset (""): always fails.
	if v := VerifyCompletionEvidence(g, linear.Issue{Identifier: "SHL-5"}, "", EvidenceContext{HumanResolved: true}); v.OK {
		t.Fatal("unset mode unexpectedly passed")
	}
}
