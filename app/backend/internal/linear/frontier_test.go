package linear

import (
	"strings"
	"testing"
	"time"
)

func TestComputeFrontier_FullClassificationAndRanking(t *testing.T) {
	g := &PlanGraph{
		Project: Project{
			ID:     "p1",
			SlugID: "abc123",
			Policy: ProjectPolicy{
				Authority:   AuthorityBuild,
				MergeMode:   MergeModeMergeAuto,
				ReviewCap:   3,
				DefaultRepo: "hexokit",
			},
		},
		Issues: []Issue{
			// Parent container (must not be dispatched as AI leaf).
			{Identifier: "SHL-1", Title: "Epic", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, HasSubIssues: true},
			// Unblocked research with unlock_count = 2 (SHL-3 -> SHL-4).
			{Identifier: "SHL-2", Title: "Research", CanonicalState: StateReady, Kind: KindResearch, Actor: ActorAI, ParentKey: "SHL-1", Blocks: []string{"SHL-3"}},
			// Blocked build waiting on SHL-2.
			{Identifier: "SHL-3", Title: "Build A", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "hexokit", BlockedBy: []string{"SHL-2"}, Blocks: []string{"SHL-4"}},
			// Downstream build waiting on SHL-3.
			{Identifier: "SHL-4", Title: "Build B", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "hexokit", BlockedBy: []string{"SHL-3"}},
			// Unblocked human decision -> Human Frontier.
			{Identifier: "SHL-5", Title: "Pick nav", CanonicalState: StateReady, Kind: KindDecision, Actor: ActorHuman, Blocks: []string{"SHL-6"}},
			// Blocked on SHL-5.
			{Identifier: "SHL-6", Title: "Implement nav", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, BlockedBy: []string{"SHL-5"}},
			// Canceled issue -> fail-closed dependent SHL-8 goes to Human Frontier.
			{Identifier: "SHL-7", Title: "Dropped", CanonicalState: StateCanceled, Kind: KindResearch, Actor: ActorAI, Blocks: []string{"SHL-8"}},
			{Identifier: "SHL-8", Title: "Depends on dropped", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, BlockedBy: []string{"SHL-7"}},
			// Done issue.
			{Identifier: "SHL-9", Title: "Already done", CanonicalState: StateDone, Kind: KindBuild, Actor: ActorAI},
		},
	}

	f := ComputeFrontier(g)

	if len(f.Containers) != 1 || f.Containers[0].Issue.Identifier != "SHL-1" {
		t.Fatalf("expected SHL-1 container, got %+v", f.Containers)
	}
	if len(f.AIFrontier) != 1 || f.AIFrontier[0].Issue.Identifier != "SHL-2" || f.AIFrontier[0].UnlockCount != 2 {
		t.Fatalf("expected SHL-2 (unlock=2) in AIFrontier, got %+v", f.AIFrontier)
	}
	if len(f.HumanFrontier) != 2 {
		t.Fatalf("expected 2 HITL items (SHL-5, SHL-8), got %+v", f.HumanFrontier)
	}
	// SHL-5 unlocks 1 downstream, SHL-8 unlocks 0 -> SHL-5 ranks first.
	if f.HumanFrontier[0].Issue.Identifier != "SHL-5" || f.HumanFrontier[0].UnlockCount != 1 {
		t.Fatalf("expected SHL-5 first in HumanFrontier, got %+v", f.HumanFrontier[0])
	}
	if f.HumanFrontier[1].Issue.Identifier != "SHL-8" || len(f.HumanFrontier[1].CanceledBlockers) != 1 {
		t.Fatalf("expected SHL-8 fail-closed in HumanFrontier, got %+v", f.HumanFrontier[1])
	}
	if f.HITLQuiescent {
		t.Fatalf("should not be HITLQuiescent while AIFrontier has SHL-2")
	}
}

func TestComputeFrontier_StackedPRsSameRepoInReviewUnblocks(t *testing.T) {
	base := []Issue{
		{Identifier: "SHL-10", CanonicalState: StateInReview, Kind: KindBuild, Actor: ActorAI, Repo: "hexokit", Blocks: []string{"SHL-11", "SHL-12"}},
		{Identifier: "SHL-11", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "hexokit", BlockedBy: []string{"SHL-10"}},
		{Identifier: "SHL-12", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "fab-kit", BlockedBy: []string{"SHL-10"}},
	}

	// Under stacked-prs: same-repo SHL-11 unblocks, cross-repo SHL-12 stays blocked.
	fStacked := ComputeFrontier(&PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityBuild, MergeMode: MergeModeStackedPRs}},
		Issues:  base,
	})
	if len(fStacked.AIFrontier) != 1 || fStacked.AIFrontier[0].Issue.Identifier != "SHL-11" {
		t.Fatalf("stacked-prs: expected SHL-11 ready, got %+v", fStacked.AIFrontier)
	}
	if len(fStacked.Blocked) != 1 || fStacked.Blocked[0].Issue.Identifier != "SHL-12" {
		t.Fatalf("stacked-prs: expected cross-repo SHL-12 blocked, got %+v", fStacked.Blocked)
	}

	// Under merge-auto: both stay blocked until SHL-10 is Done.
	fMerge := ComputeFrontier(&PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityBuild, MergeMode: MergeModeMergeAuto}},
		Issues:  base,
	})
	if len(fMerge.AIFrontier) != 0 || len(fMerge.Blocked) != 2 {
		t.Fatalf("merge-auto: expected 0 ready and 2 blocked, got ready=%d blocked=%d", len(fMerge.AIFrontier), len(fMerge.Blocked))
	}
}

func TestComputeFrontier_ExploreAuthorityBlocksBuilds(t *testing.T) {
	f := ComputeFrontier(&PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityExplore, MergeMode: MergeModeMergeAuto}},
		Issues: []Issue{
			{Identifier: "SHL-1", CanonicalState: StateReady, Kind: KindResearch, Actor: ActorAI},
			{Identifier: "SHL-2", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI},
		},
	})
	if len(f.AIFrontier) != 1 || f.AIFrontier[0].Issue.Identifier != "SHL-1" {
		t.Fatalf("expected only research in AIFrontier under explore, got %+v", f.AIFrontier)
	}
	if len(f.HumanFrontier) != 1 || f.HumanFrontier[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected build escalated to HumanFrontier under explore, got %+v", f.HumanFrontier)
	}
}

func TestComputeFrontier_HITLQuiescentAndPlanComplete(t *testing.T) {
	fQ := ComputeFrontier(&PlanGraph{
		Project: Project{Policy: DefaultPolicy()},
		Issues: []Issue{
			{Identifier: "SHL-1", CanonicalState: StateDone, Kind: KindResearch, Actor: ActorAI},
			{Identifier: "SHL-2", CanonicalState: StateNeedsInput, Kind: KindDecision, Actor: ActorHuman},
		},
	})
	if !fQ.HITLQuiescent || fQ.PlanComplete {
		t.Fatalf("expected HITLQuiescent=true PlanComplete=false, got %+v", fQ)
	}

	fDone := ComputeFrontier(&PlanGraph{
		Project: Project{Policy: DefaultPolicy()},
		Issues: []Issue{
			{Identifier: "SHL-1", CanonicalState: StateDone, Kind: KindBuild, Actor: ActorAI},
			{Identifier: "SHL-2", CanonicalState: StateCanceled, Kind: KindBuild, Actor: ActorAI},
		},
	})
	if !fDone.PlanComplete || fDone.HITLQuiescent {
		t.Fatalf("expected PlanComplete=true HITLQuiescent=false, got %+v", fDone)
	}
}

func TestComputeFrontier_EveryBucketHasExplanation(t *testing.T) {
	f := ComputeFrontier(&PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityBuild, MergeMode: MergeModeStackedPRs, DefaultRepo: "hexokit"}},
		Issues: []Issue{
			{Identifier: "SHL-1", Title: "Epic", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, HasSubIssues: true},
			{Identifier: "SHL-2", Title: "Ready research", CanonicalState: StateReady, Kind: KindResearch, Actor: ActorAI},
			{Identifier: "SHL-3", Title: "Running build", CanonicalState: StateInProgress, Kind: KindBuild, Actor: ActorAI},
			{Identifier: "SHL-4", Title: "Running research", CanonicalState: StateInProgress, Kind: KindResearch, Actor: ActorAI},
			{Identifier: "SHL-5", Title: "Review PR", CanonicalState: StateInReview, Kind: KindBuild, Actor: ActorAI, Repo: "hexokit"},
			{Identifier: "SHL-6", Title: "Pick nav", CanonicalState: StateReady, Kind: KindDecision, Actor: ActorHuman},
			{Identifier: "SHL-7", Title: "Approve deploy", CanonicalState: StateReady, Kind: KindGate, Actor: ActorHuman},
			{Identifier: "SHL-8", Title: "Needs input build", CanonicalState: StateNeedsInput, Kind: KindBuild, Actor: ActorAI},
			{Identifier: "SHL-9", Title: "Blocked on decision", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, BlockedBy: []string{"SHL-6"}},
			{Identifier: "SHL-10", Title: "Blocked on running build", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "hexokit", BlockedBy: []string{"SHL-3"}},
			{Identifier: "SHL-11", Title: "Canceled", CanonicalState: StateCanceled, Kind: KindResearch, Actor: ActorAI},
			{Identifier: "SHL-12", Title: "Fail closed", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, BlockedBy: []string{"SHL-11"}},
			{Identifier: "SHL-13", Title: "Backlog", CanonicalState: StateBacklog, Kind: KindBuild, Actor: ActorAI},
			{Identifier: "SHL-14", Title: "Done", CanonicalState: StateDone, Kind: KindBuild, Actor: ActorAI},
		},
	})

	all := [][]ClassifiedIssue{
		f.HumanFrontier, f.AIFrontier, f.Running, f.InReview,
		f.Blocked, f.Backlog, f.Containers, f.Done, f.Canceled,
	}
	seen := map[string]ClassifiedIssue{}
	for _, list := range all {
		for _, ci := range list {
			if ci.Explanation.Why == "" || ci.Explanation.NextToRun == "" {
				t.Fatalf("issue %s (%s) missing explanation: %+v", ci.Issue.Identifier, ci.Bucket, ci.Explanation)
			}
			seen[ci.Issue.Identifier] = ci
		}
	}
	if len(seen) != 14 {
		t.Fatalf("classified %d issues, want 14", len(seen))
	}
	if !strings.Contains(seen["SHL-7"].Explanation.NextToRun, "reject") {
		t.Errorf("gate NextToRun = %q", seen["SHL-7"].Explanation.NextToRun)
	}
	if !strings.Contains(seen["SHL-10"].Explanation.NextToRun, "In Review") {
		t.Errorf("stackable blocked build NextToRun = %q", seen["SHL-10"].Explanation.NextToRun)
	}
	if !strings.Contains(seen["SHL-12"].Explanation.Why, "canceled") {
		t.Errorf("fail-closed Why = %q", seen["SHL-12"].Explanation.Why)
	}
}

func TestComputeFrontier_DerivedNeedsYou_FreshDefaultTeam(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	g := &PlanGraph{
		Project: Project{Policy: DefaultPolicy()},
		Issues: []Issue{
			// Unblocked human decision in Todo -> directly HITL_ACTIONABLE.
			{Identifier: "SHL-1", CanonicalState: StateReady, Kind: KindDecision, Actor: ActorHuman, Blocks: []string{"SHL-2"}},
			// Blocked human gate in Todo -> BLOCKED until SHL-1 finishes.
			{Identifier: "SHL-2", CanonicalState: StateReady, Kind: KindGate, Actor: ActorHuman, BlockedBy: []string{"SHL-1"}},
			// AI build in In Progress with active Escalated comment -> HITL_ACTIONABLE (not Running).
			{
				Identifier: "SHL-3", CanonicalState: StateInProgress, Kind: KindBuild, Actor: ActorAI,
				Comments: []Comment{{ID: "c1", Body: EscalatedCommentPrefix + " PR #9 closed.", CreatedAt: t0, UpdatedAt: t0}},
			},
			// AI research in In Progress with active Drift comment -> HITL_ACTIONABLE.
			{
				Identifier: "SHL-4", CanonicalState: StateInProgress, Kind: KindResearch, Actor: ActorAI,
				Comments: []Comment{{ID: "c2", Body: DriftCommentPrefix + "\n- SHL-0 changed", CreatedAt: t0, UpdatedAt: t0}},
			},
			// AI build in Todo with Fail-closed comment cleared by Retry requested -> AI_READY.
			{
				Identifier: "SHL-5", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI,
				Comments: []Comment{
					{ID: "c3", Body: FailClosedCommentPrefix + " old", CreatedAt: t0, UpdatedAt: t0},
					{ID: "c4", Body: RetryCommentPrefix + ".", CreatedAt: t1, UpdatedAt: t1},
				},
			},
			// AI research in Todo with optional plain needs-you label -> HITL_ACTIONABLE.
			{
				Identifier: "SHL-6", CanonicalState: StateReady, Kind: KindResearch, Actor: ActorAI,
				Labels: []string{"needs-you"},
			},
			// Backlog issue with needs-input label stays in Backlog.
			{
				Identifier: "SHL-7", CanonicalState: StateBacklog, Kind: KindResearch, Actor: ActorAI,
				Labels: []string{"needs-input"},
			},
		},
	}

	f := ComputeFrontier(g)
	if len(f.Running) != 0 {
		t.Fatalf("alerted In Progress issues must not occupy Running, got %+v", f.Running)
	}
	if len(f.AIFrontier) != 1 || f.AIFrontier[0].Issue.Identifier != "SHL-5" {
		t.Fatalf("expected only cleared SHL-5 in AIFrontier, got %+v", f.AIFrontier)
	}
	if len(f.Blocked) != 1 || f.Blocked[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected blocked gate SHL-2 in Blocked, got %+v", f.Blocked)
	}
	if len(f.Backlog) != 1 || f.Backlog[0].Issue.Identifier != "SHL-7" {
		t.Fatalf("expected Backlog precedence for SHL-7, got %+v", f.Backlog)
	}
	gotHuman := map[string]ClassifiedIssue{}
	for _, ci := range f.HumanFrontier {
		gotHuman[ci.Issue.Identifier] = ci
	}
	for _, key := range []string{"SHL-1", "SHL-3", "SHL-4", "SHL-6"} {
		if _, ok := gotHuman[key]; !ok {
			t.Errorf("missing %s in HumanFrontier (got %+v)", key, gotHuman)
		}
	}
	if len(gotHuman) != 4 {
		t.Fatalf("expected 4 items in HumanFrontier, got %d", len(gotHuman))
	}

	// Clearing SHL-5 to Done (leaving only HumanFrontier) flips HITLQuiescent=true.
	g.Issues[4].CanonicalState = StateDone
	fQ := ComputeFrontier(g)
	if !fQ.HITLQuiescent {
		t.Fatalf("expected HITLQuiescent=true when only HumanFrontier remains, got %+v", fQ)
	}
}

func TestComputeFrontierWithOptions_DerivedInReviewAndStackedPRs(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	baseGraph := func() *PlanGraph {
		return &PlanGraph{
			Project: Project{Policy: ProjectPolicy{
				Authority:   AuthorityBuild,
				MergeMode:   MergeModeStackedPRs,
				ReviewCap:   2,
				DefaultRepo: "grid",
			}},
			Issues: []Issue{
				// Build in In Progress (team has no In Review state).
				{Identifier: "SHL-1", CanonicalState: StateInProgress, Kind: KindBuild, Actor: ActorAI, Repo: "grid", Blocks: []string{"SHL-2", "SHL-3"}},
				// Same-repo stacked child.
				{Identifier: "SHL-2", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "grid", BlockedBy: []string{"SHL-1"}},
				// Cross-repo child must still wait for Done.
				{Identifier: "SHL-3", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Repo: "other", BlockedBy: []string{"SHL-1"}},
			},
		}
	}

	// Via FrontierOptions.OpenPRKeys (without mutating PlanGraph).
	g := baseGraph()
	fOpt := ComputeFrontierWithOptions(g, FrontierOptions{OpenPRKeys: map[string]bool{"SHL-1": true}})
	if len(fOpt.InReview) != 1 || fOpt.InReview[0].Issue.Identifier != "SHL-1" {
		t.Fatalf("expected SHL-1 derived InReview via OpenPRKeys, got %+v", fOpt.InReview)
	}
	if !strings.Contains(fOpt.InReview[0].Explanation.Why, "derived from GitHub PR") {
		t.Errorf("expected derived Explanation, got %+v", fOpt.InReview[0].Explanation)
	}
	if len(fOpt.AIFrontier) != 1 || fOpt.AIFrontier[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected same-repo SHL-2 unblocked via derived InReview, got %+v", fOpt.AIFrontier)
	}
	if len(fOpt.Blocked) != 1 || fOpt.Blocked[0].Issue.Identifier != "SHL-3" {
		t.Fatalf("expected cross-repo SHL-3 still blocked, got %+v", fOpt.Blocked)
	}
	if g.Issues[0].HasOpenPR {
		t.Fatal("ComputeFrontierWithOptions must not mutate PlanGraph")
	}

	// Via Issue.HasOpenPR (Tick path).
	gTick := baseGraph()
	gTick.Issues[0].HasOpenPR = true
	fTick := ComputeFrontier(gTick)
	if len(fTick.InReview) != 1 || len(fTick.AIFrontier) != 1 || fTick.AIFrontier[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected HasOpenPR to derive InReview and unblock SHL-2, got InReview=%+v AI=%+v", fTick.InReview, fTick.AIFrontier)
	}

	// Alerted build with open PR routes to HumanFrontier and does NOT satisfy stacked downstream build.
	gAlerted := baseGraph()
	gAlerted.Issues[0].HasOpenPR = true
	gAlerted.Issues[0].Comments = []Comment{{ID: "c1", Body: DriftCommentPrefix + " upstream changed", CreatedAt: t0, UpdatedAt: t0}}
	fAlerted := ComputeFrontier(gAlerted)
	if len(fAlerted.HumanFrontier) != 1 || fAlerted.HumanFrontier[0].Issue.Identifier != "SHL-1" {
		t.Fatalf("expected alerted SHL-1 in HumanFrontier, got %+v", fAlerted.HumanFrontier)
	}
	if len(fAlerted.InReview) != 0 || len(fAlerted.AIFrontier) != 0 || len(fAlerted.Blocked) != 2 {
		t.Fatalf("alerted SHL-1 must not be InReview or unblock SHL-2: InReview=%d AI=%d Blocked=%d", len(fAlerted.InReview), len(fAlerted.AIFrontier), len(fAlerted.Blocked))
	}
}

func TestComputeFrontier_RelatedLinksStrictlyIsolated(t *testing.T) {
	g := &PlanGraph{
		Project: Project{Policy: DefaultPolicy()},
		Issues: []Issue{
			{Identifier: "SHL-1", CanonicalState: StateReady, Kind: KindBuild, Actor: ActorAI, Related: []string{"SHL-2", "SHL-3"}},
			{Identifier: "SHL-2", CanonicalState: StateBacklog, Kind: KindResearch, Actor: ActorAI, Related: []string{"SHL-1"}},
			{Identifier: "SHL-3", CanonicalState: StateCanceled, Kind: KindResearch, Actor: ActorAI, Related: []string{"SHL-1"}},
		},
	}
	f := ComputeFrontier(g)
	if len(f.AIFrontier) != 1 || f.AIFrontier[0].Issue.Identifier != "SHL-1" || f.AIFrontier[0].UnlockCount != 0 {
		t.Fatalf("related links must never block, fail-close, or count as unlocks: got AI=%+v Human=%+v", f.AIFrontier, f.HumanFrontier)
	}
	if len(f.HumanFrontier) != 0 {
		t.Fatalf("canceled related issue must not trigger fail-closed HumanFrontier, got %+v", f.HumanFrontier)
	}
}

func TestComputeFrontier_FiveModesAndUnsetModeHold(t *testing.T) {
	// 1. Without default_mode: unlabeled issue lands in HumanFrontier with "Choose execution mode".
	gUnset := &PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityDeliver, MergeMode: MergeModeMergeAuto, ReviewCap: 2, DefaultRepo: "grid"}},
		Issues: []Issue{
			{Identifier: "SHL-1", CanonicalState: StateReady}, // completely unlabeled
			{Identifier: "SHL-2", CanonicalState: StateReady, ExecutionMode: ExecutionModeHuman},
			{Identifier: "SHL-3", CanonicalState: StateReady, ExecutionMode: ExecutionModeFab, Repo: "grid"},
			{Identifier: "SHL-4", CanonicalState: StateReady, ExecutionMode: ExecutionModeCode, Repo: "grid"},
			{Identifier: "SHL-5", CanonicalState: StateReady, ExecutionMode: ExecutionModeAgent},
			{Identifier: "SHL-6", CanonicalState: StateReady, ExecutionMode: ExecutionModeOperator},
		},
	}
	f := ComputeFrontier(gUnset)
	human := map[string]ClassifiedIssue{}
	for _, ci := range f.HumanFrontier {
		human[ci.Issue.Identifier] = ci
	}
	if ci, ok := human["SHL-1"]; !ok || ci.Reason != "Choose execution mode" || ci.Explanation.Why != "Choose execution mode" || ci.EffectiveMode != "" || ci.ModeSource != ExecutionModeSourceUnset {
		t.Fatalf("expected SHL-1 unset hold in HumanFrontier, got %+v", human["SHL-1"])
	}
	if ci, ok := human["SHL-2"]; !ok || ci.EffectiveMode != ExecutionModeHuman || ci.ModeSource != ExecutionModeSourceIssue {
		t.Fatalf("expected SHL-2 explicit human in HumanFrontier, got %+v", human["SHL-2"])
	}
	ai := map[string]ClassifiedIssue{}
	for _, ci := range f.AIFrontier {
		ai[ci.Issue.Identifier] = ci
	}
	for _, k := range []string{"SHL-3", "SHL-4", "SHL-5", "SHL-6"} {
		if _, ok := ai[k]; !ok {
			t.Fatalf("expected %s in AIFrontier, got %+v", k, f.AIFrontier)
		}
	}
	if _, ok := ai["SHL-1"]; ok {
		t.Fatal("unset-mode SHL-1 must never appear in AIFrontier")
	}

	// 2. With default_mode: code under authority: explore -> unlabeled defaults to code (held by explore),
	// explicit human stays human, explicit agent still enters AIFrontier.
	gExplore := &PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityExplore, MergeMode: MergeModeMergeAuto, DefaultMode: ExecutionModeCode}},
		Issues: []Issue{
			{Identifier: "SHL-10", CanonicalState: StateReady},
			{Identifier: "SHL-11", CanonicalState: StateReady, ExecutionMode: ExecutionModeHuman},
			{Identifier: "SHL-12", CanonicalState: StateReady, ExecutionMode: ExecutionModeAgent},
		},
	}
	fExplore := ComputeFrontier(gExplore)
	if len(fExplore.AIFrontier) != 1 || fExplore.AIFrontier[0].Issue.Identifier != "SHL-12" {
		t.Fatalf("expected only agent SHL-12 in AIFrontier under explore, got %+v", fExplore.AIFrontier)
	}
	if len(fExplore.HumanFrontier) != 2 {
		t.Fatalf("expected SHL-10 (explore hold) and SHL-11 (human) in HumanFrontier, got %+v", fExplore.HumanFrontier)
	}
	for _, ci := range fExplore.HumanFrontier {
		if ci.Issue.Identifier == "SHL-10" && (ci.EffectiveMode != ExecutionModeCode || ci.ModeSource != ExecutionModeSourcePlanDefault) {
			t.Fatalf("SHL-10 should resolve to code via plan_default, got %+v", ci)
		}
		if ci.Issue.Identifier == "SHL-11" && (ci.EffectiveMode != ExecutionModeHuman || ci.ModeSource != ExecutionModeSourceIssue) {
			t.Fatalf("SHL-11 must preserve explicit human over default_mode, got %+v", ci)
		}
	}

	// 3. Shared PR stacking between exec:fab and exec:code without kind:build.
	gStack := &PlanGraph{
		Project: Project{Policy: ProjectPolicy{Authority: AuthorityBuild, MergeMode: MergeModeStackedPRs, DefaultRepo: "grid"}},
		Issues: []Issue{
			{Identifier: "SHL-20", CanonicalState: StateInProgress, ExecutionMode: ExecutionModeCode, Repo: "grid", Blocks: []string{"SHL-21"}},
			{Identifier: "SHL-21", CanonicalState: StateReady, ExecutionMode: ExecutionModeFab, Repo: "grid", BlockedBy: []string{"SHL-20"}},
		},
	}
	fStack := ComputeFrontierWithOptions(gStack, FrontierOptions{OpenPRKeys: map[string]bool{"SHL-20": true}})
	if len(fStack.InReview) != 1 || fStack.InReview[0].Issue.Identifier != "SHL-20" {
		t.Fatalf("expected exec:code SHL-20 in InReview, got %+v", fStack.InReview)
	}
	if len(fStack.AIFrontier) != 1 || fStack.AIFrontier[0].Issue.Identifier != "SHL-21" {
		t.Fatalf("expected stacked exec:fab SHL-21 in AIFrontier, got %+v", fStack.AIFrontier)
	}
}
