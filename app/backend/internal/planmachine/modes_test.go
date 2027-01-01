package planmachine

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
)

func TestTick_FiveExecutionModesDispatchAndUnsetHold(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	fl := newFakeLinear(
		linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto, ReviewCap: 3, DefaultRepo: "grid"},
		linear.Issue{ID: "i1", Identifier: "SHL-1", Title: "Unset task", CanonicalState: linear.StateReady},
		linear.Issue{ID: "i2", Identifier: "SHL-2", Title: "Human task", ExecutionMode: linear.ExecutionModeHuman, CanonicalState: linear.StateReady},
		linear.Issue{ID: "i3", Identifier: "SHL-3", Title: "Fab task", ExecutionMode: linear.ExecutionModeFab, CanonicalState: linear.StateReady},
		linear.Issue{ID: "i4", Identifier: "SHL-4", Title: "Code task", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady},
		linear.Issue{ID: "i5", Identifier: "SHL-5", Title: "Agent task", ExecutionMode: linear.ExecutionModeAgent, CanonicalState: linear.StateReady},
		linear.Issue{ID: "i6", Identifier: "SHL-6", Title: "Operator task", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateReady},
	)

	var enqueued []autopilot.Entry
	env := Env{
		Linear:       fl,
		PlanKey:      testPlanKey,
		Workspace:    "host_1",
		ResolveRepo:  func(context.Context, string, string) (string, error) { return "/src/grid", nil },
		HasFab:       func(string) bool { return true },
		Enqueue:      func(_ context.Context, entries []autopilot.Entry, _ string) error { enqueued = append(enqueued, entries...); return nil },
		PlanOperator: func(context.Context, operator.PlanKey) (PlanOperatorSnapshot, error) { return PlanOperatorSnapshot{}, nil },
		Now:          func() time.Time { return now },
	}

	res, err := Tick(context.Background(), env, "abc123def456", TickOptions{})
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}

	if len(enqueued) != 3 {
		t.Fatalf("expected 3 AI dispatches (fab, code, agent), got %d: %+v", len(enqueued), enqueued)
	}
	byKey := map[string]autopilot.Entry{}
	for _, e := range enqueued {
		_, key, _ := operator.ParseAttemptID(e.ID)
		byKey[key] = e
	}
	if e := byKey["SHL-3"]; e.Runner != autopilot.RunnerFab || e.Plain || e.Deliverable != autopilot.DeliverablePR || e.ExecutionMode != "fab" || e.AttemptSeq != 1 || e.DispatchedAt == "" {
		t.Fatalf("fab entry = %+v", e)
	}
	if e := byKey["SHL-4"]; e.Runner != autopilot.RunnerPlain || !e.Plain || e.Deliverable != autopilot.DeliverablePR || e.ExecutionMode != "code" || e.AttemptSeq != 1 {
		t.Fatalf("code entry = %+v", e)
	}
	if e := byKey["SHL-5"]; e.Runner != autopilot.RunnerPlain || !e.Plain || e.Deliverable != autopilot.DeliverableResult || e.ExecutionMode != "agent" || e.AttemptSeq != 1 {
		t.Fatalf("agent entry = %+v", e)
	}

	// Operator stays queued in Ready when Plan Operator is absent, zero escalations.
	if fl.graph.Issues[5].CanonicalState != linear.StateReady || len(fl.comments["i6"]) != 0 {
		t.Fatalf("operator SHL-6 altered unexpectedly: state=%q comments=%v", fl.graph.Issues[5].CanonicalState, fl.comments["i6"])
	}
	if len(res.QueuedOperator) != 1 || !strings.Contains(res.QueuedOperator[0], "SHL-6") {
		t.Fatalf("QueuedOperator = %v, want SHL-6", res.QueuedOperator)
	}

	// Unset SHL-1 and explicit human SHL-2 are held in HumanFrontier and never dispatched.
	if fl.graph.Issues[0].CanonicalState != linear.StateReady || fl.graph.Issues[1].CanonicalState != linear.StateReady {
		t.Fatalf("human/unset issues changed state: %+v / %+v", fl.graph.Issues[0], fl.graph.Issues[1])
	}
	cards := ClearQueueForFrontier(fl.graph, res.Frontier)
	if len(cards) != 2 {
		t.Fatalf("expected 2 ClearQueue cards (SHL-1 unset, SHL-2 human), got %+v", cards)
	}
	if cards[0].Type != BlockerChooseExecutionMode && cards[1].Type != BlockerChooseExecutionMode {
		t.Fatalf("expected BlockerChooseExecutionMode card, got %+v", cards)
	}
}

func TestTick_ExplicitFabWithoutFabDirEscalatesFailClosed(t *testing.T) {
	fl := newFakeLinear(
		linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto, DefaultRepo: "plain"},
		linear.Issue{ID: "i1", Identifier: "SHL-1", Title: "Explicit fab", ExecutionMode: linear.ExecutionModeFab, CanonicalState: linear.StateReady},
		linear.Issue{ID: "i2", Identifier: "SHL-2", Title: "Explicit code", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady},
	)
	var enqueued []autopilot.Entry
	env := Env{
		Linear:      fl,
		PlanKey:     testPlanKey,
		Workspace:   "host_1",
		ResolveRepo: func(context.Context, string, string) (string, error) { return "/src/plain", nil },
		HasFab:      func(string) bool { return false },
		Enqueue:     func(_ context.Context, entries []autopilot.Entry, _ string) error { enqueued = append(enqueued, entries...); return nil },
	}
	res, err := Tick(context.Background(), env, "abc123def456", TickOptions{})
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if len(enqueued) != 1 || !strings.HasSuffix(enqueued[0].ID, ":SHL-2") {
		t.Fatalf("expected only code SHL-2 dispatched, got %+v", enqueued)
	}
	if alertKind, _ := linear.ActiveAlert(fl.graph.Issues[0].Comments); alertKind != linear.AlertEscalated {
		t.Fatalf("expected explicit fab without fab/ to escalate fail-closed, got %q (actions=%+v)", alertKind, res.Actions)
	}
}

func TestTick_DefaultModeAppliesToUnlabeledWhilePreservingExplicitHuman(t *testing.T) {
	fl := newFakeLinear(
		linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto, DefaultMode: linear.ExecutionModeAgent, DefaultRepo: "grid"},
		linear.Issue{ID: "i1", Identifier: "SHL-1", Title: "Unlabeled", CanonicalState: linear.StateReady},
		linear.Issue{ID: "i2", Identifier: "SHL-2", Title: "Explicit human", ExecutionMode: linear.ExecutionModeHuman, CanonicalState: linear.StateReady},
	)
	var enqueued []autopilot.Entry
	env := Env{
		Linear:      fl,
		PlanKey:     testPlanKey,
		Workspace:   "host_1",
		ResolveRepo: func(context.Context, string, string) (string, error) { return "/src/grid", nil },
		HasFab:      func(string) bool { return true },
		Enqueue:     func(_ context.Context, entries []autopilot.Entry, _ string) error { enqueued = append(enqueued, entries...); return nil },
	}
	res, err := Tick(context.Background(), env, "abc123def456", TickOptions{})
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if len(enqueued) != 1 || !strings.HasSuffix(enqueued[0].ID, ":SHL-1") || enqueued[0].ExecutionMode != "agent" {
		t.Fatalf("expected SHL-1 dispatched as agent via default_mode, got %+v", enqueued)
	}
	if len(res.Frontier.HumanFrontier) != 1 || res.Frontier.HumanFrontier[0].Issue.Identifier != "SHL-2" {
		t.Fatalf("expected SHL-2 preserved in HumanFrontier, got %+v", res.Frontier.HumanFrontier)
	}
}

func TestTick_OperatorLifecycle_BusyQueueIdleExitTakeoverAndPassCrashRecovery(t *testing.T) {
	ctx := context.Background()
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	pk := testPlanKey
	tabA := "tab_aaaaaaaaaaaa"
	tabB := "tab_bbbbbbbbbbbb"
	now := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	fl := newFakeLinear(
		linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto, DefaultRepo: "grid"},
		linear.Issue{ID: "i1", Identifier: "SHL-1", Title: "Deploy verification", ExecutionMode: linear.ExecutionModeOperator, CanonicalState: linear.StateReady, Blocks: []string{"SHL-2"}},
		linear.Issue{ID: "i2", Identifier: "SHL-2", Title: "Follow-up", ExecutionMode: linear.ExecutionModeAgent, CanonicalState: linear.StateReady, BlockedBy: []string{"SHL-1"}},
	)

	opSnap := PlanOperatorSnapshot{TabID: tabA, Busy: true}
	panes := map[string]operator.PaneInfo{}
	var enqueued []autopilot.Entry

	env := Env{
		Linear:        fl,
		PlanKey:       pk,
		Workspace:     "host_1",
		ResolveRepo:   func(context.Context, string, string) (string, error) { return "/src/grid", nil },
		HasFab:        func(string) bool { return true },
		QueueSnapshot: func(context.Context) ([]autopilot.QueueSnapshotItem, error) { return autopilot.SnapshotPlanQueue(statePath, pk) },
		Enqueue:       func(_ context.Context, entries []autopilot.Entry, _ string) error { enqueued = append(enqueued, entries...); return nil },
		LivePanes:     func(context.Context) (map[string]operator.PaneInfo, error) { return panes, nil },
		PlanOperator:  func(context.Context, operator.PlanKey) (PlanOperatorSnapshot, error) { return opSnap, nil },
		Now:           clock,
	}

	// 1. Busy Plan Operator leaves SHL-1 queued in Ready (no worker spawned, no escalation).
	res1, err := Tick(ctx, env, "abc123def456", TickOptions{})
	if err != nil {
		t.Fatalf("Tick 1: %v", err)
	}
	if len(enqueued) != 0 || fl.graph.Issues[0].CanonicalState != linear.StateReady || len(res1.QueuedOperator) != 1 {
		t.Fatalf("busy operator tick unexpected: enq=%d state=%q queued=%v", len(enqueued), fl.graph.Issues[0].CanonicalState, res1.QueuedOperator)
	}

	// 2. Claim by tabA moves SHL-1 to In Progress. Even if tabA goes idle (past IdleFloor) or exits (gone from panes),
	// Tick MUST NOT mark SHL-1 Done!
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc123def456", IssueKey: "SHL-1", OperatorTabID: tabA, Now: clock,
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	panes[tabA] = operator.PaneInfo{PaneID: tabA, AgentState: "idle", AgentStateEpoch: now.Add(-5 * time.Minute).Unix()}
	if _, err := Tick(ctx, env, "abc123def456", TickOptions{}); err != nil {
		t.Fatal(err)
	}
	delete(panes, tabA) // Operator Tab exited
	if _, err := Tick(ctx, env, "abc123def456", TickOptions{}); err != nil {
		t.Fatal(err)
	}
	if fl.graph.Issues[0].CanonicalState != linear.StateInProgress || len(enqueued) != 0 {
		t.Fatalf("operator idle/exit must NEVER complete or spawn worker: state=%q enq=%d", fl.graph.Issues[0].CanonicalState, len(enqueued))
	}

	// 3. Takeover (tabA -> tabB) releases claim; Tick reconciles In Progress back to reclaimable Ready.
	if _, err := operator.ReconcileOperatorTakeover(statePath, pk, tabA, tabB, clock); err != nil {
		t.Fatal(err)
	}
	opSnap = PlanOperatorSnapshot{TabID: tabB, Busy: false}
	resReconcile, err := Tick(ctx, env, "abc123def456", TickOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if fl.graph.Issues[0].CanonicalState != linear.StateReady {
		t.Fatalf("expected released operator claim reconciled to Ready, got %q", fl.graph.Issues[0].CanonicalState)
	}
	if !slices.ContainsFunc(resReconcile.Actions, func(a Action) bool { return a.Kind == ActionReconcileOperatorClaim && a.IssueKey == "SHL-1" }) {
		t.Fatalf("expected ActionReconcileOperatorClaim, got %+v", resReconcile.Actions)
	}

	// 4. New Operator tabB claims & records --pass; simulate interrupted Linear Done write before Tick crash-recovers it.
	if _, err := ClaimOperatorIssue(ctx, ClaimOperatorInput{
		Linear: fl, StatePath: statePath, Workspace: "host_1", PlanKey: pk, ProjectRef: "abc123def456", IssueKey: "SHL-1", OperatorTabID: tabB, Now: clock,
	}); err != nil {
		t.Fatal(err)
	}
	if err := operator.Mutate(statePath, func(st *operator.State) error {
		st.Attempts[0].ReportStatus = operator.OperatorReportPass
		st.Attempts[0].ReportEvidence = "verified checks"
		st.Attempts[0].ReportAttemptSeq = st.Attempts[0].AttemptSeq
		st.Attempts[0].ReportedAt = now.Format(time.RFC3339)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Tick(ctx, env, "abc123def456", TickOptions{}); err != nil {
		t.Fatal(err)
	}
	if fl.graph.Issues[0].CanonicalState != linear.StateDone {
		t.Fatalf("expected Tick crash-recovery to mark verified --pass Done, got %q", fl.graph.Issues[0].CanonicalState)
	}
	// Dependent SHL-2 dispatches!
	if len(enqueued) != 1 || !strings.HasSuffix(enqueued[0].ID, ":SHL-2") {
		t.Fatalf("expected SHL-2 dispatched after SHL-1 Done, got %+v", enqueued)
	}
}

func TestTick_AgentStaleResultFromPriorAttemptRejected(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	priorResultAt := now.Add(-10 * time.Minute)
	currentDispatchAt := now.Add(-2 * time.Minute)

	fl := newFakeLinear(
		linear.ProjectPolicy{Authority: linear.AuthorityDeliver, MergeMode: linear.MergeModeMergeAuto},
		linear.Issue{
			ID: "i1", Identifier: "SHL-1", Title: "Retried agent", ExecutionMode: linear.ExecutionModeAgent, CanonicalState: linear.StateInProgress,
			Result: &linear.ResultRecord{Body: "## Result\nStale from attempt 1", UpdatedAt: priorResultAt},
			Blocks: []string{"SHL-2"},
		},
		linear.Issue{ID: "i2", Identifier: "SHL-2", Title: "Downstream", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady, BlockedBy: []string{"SHL-1"}},
	)

	itemID := AutopilotItemID(testPlanKey, "SHL-1")
	panes := map[string]operator.PaneInfo{
		"tab_1": {PaneID: "tab_1", AgentState: "idle", AgentStateEpoch: now.Add(-operator.IdleFloor - time.Second).Unix()},
	}
	var enqueued []autopilot.Entry
	env := Env{
		Linear:      fl,
		PlanKey:     testPlanKey,
		Workspace:   "host_1",
		ResolveRepo: func(context.Context, string, string) (string, error) { return "/src/grid", nil },
		QueueSnapshot: func(context.Context) ([]autopilot.QueueSnapshotItem, error) {
			return []autopilot.QueueSnapshotItem{{
				ID:            itemID,
				Pane:          "tab_1",
				ExecutionMode: "agent",
				AttemptSeq:    2,
				DispatchedAt:  currentDispatchAt.Format(time.RFC3339),
			}}, nil
		},
		Enqueue:   func(_ context.Context, entries []autopilot.Entry, _ string) error { enqueued = append(enqueued, entries...); return nil },
		LivePanes: func(context.Context) (map[string]operator.PaneInfo, error) { return panes, nil },
		Now:       func() time.Time { return now },
	}

	if _, err := Tick(context.Background(), env, "abc123def456", TickOptions{}); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if fl.graph.Issues[0].CanonicalState == linear.StateDone {
		t.Fatal("stale prior-attempt ## Result must NOT mark agent issue Done")
	}
	if len(enqueued) != 0 || fl.graph.Issues[1].CanonicalState != linear.StateReady {
		t.Fatalf("dependent SHL-2 must remain blocked: enq=%+v state=%q", enqueued, fl.graph.Issues[1].CanonicalState)
	}
	if alertKind, _ := linear.ActiveAlert(fl.graph.Issues[0].Comments); alertKind != linear.AlertEscalated {
		t.Fatalf("expected missing-result escalation for finished worker lacking current-attempt result, got %q", alertKind)
	}
}
