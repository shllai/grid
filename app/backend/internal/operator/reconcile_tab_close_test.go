package operator

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReconcileTabClose_WorkerOperatorAndDoneInvariants(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	pk, err := NewPlanKey("shllai", "demo")
	if err != nil {
		t.Fatal(err)
	}
	doneAt := "2026-12-30T10:00:00Z"
	fixedNow := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)

	workerTab := "tab_7kf3m9x2qp4d"
	opTab := "tab_9fx2r6m3vw7b"
	siblingTab := "tab_4vn8p2w6ry9z"

	err = Mutate(statePath, func(st *State) error {
		st.MigratedLegacy = true
		st.Attempts = []Attempt{
			{
				ID:               AttemptID(pk, "SHL-1"),
				Workspace:        "host_y8m4k2qx7n3p",
				PlanKey:          pk,
				IssueKey:         "SHL-1",
				TabID:            workerTab,
				Pane:             workerTab,
				PanePID:          4201,
				Spawning:         "2026-12-31T14:00:00Z",
				SpawningWorktree: "/tmp/wt1",
				SpawningBranch:   "plan-shl-1",
				Escalated:        map[string]interface{}{},
				AddedAt:          "2026-12-31T14:00:00Z",
				UpdatedAt:        "2026-12-31T14:00:00Z",
			},
			{
				ID:            AttemptID(pk, "SHL-2"),
				Workspace:     "host_y8m4k2qx7n3p",
				PlanKey:       pk,
				IssueKey:      "SHL-2",
				TabID:         siblingTab,
				Pane:          siblingTab,
				OperatorTabID: opTab,
				Escalated:     map[string]interface{}{},
				AddedAt:       "2026-12-31T14:05:00Z",
				UpdatedAt:     "2026-12-31T14:05:00Z",
			},
			{
				ID:        AttemptID(pk, "SHL-3"),
				Workspace: "host_y8m4k2qx7n3p",
				PlanKey:   pk,
				IssueKey:  "SHL-3",
				TabID:     workerTab,
				Pane:      workerTab,
				DoneAt:    &doneAt,
				Escalated: map[string]interface{}{},
				AddedAt:   "2026-12-30T09:00:00Z",
				UpdatedAt: "2026-12-30T10:00:00Z",
			},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Worker Tab close reconciles SHL-1 cleanly without touching SHL-2 or already-done SHL-3,
	// and NEVER sets DoneAt.
	resWorker, err := ReconcileTabClose(statePath, workerTab, ReconcileTabCloseOptions{
		Now: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("ReconcileTabClose worker: %v", err)
	}
	if len(resWorker.ReconciledWorkers) != 1 || resWorker.ReconciledWorkers[0] != AttemptID(pk, "SHL-1") {
		t.Fatalf("ReconciledWorkers = %v, want [SHL-1]", resWorker.ReconciledWorkers)
	}
	if len(resWorker.ReleasedOperatorClaims) != 0 {
		t.Fatalf("unexpected ReleasedOperatorClaims on worker close: %v", resWorker.ReleasedOperatorClaims)
	}

	st1, err := Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	shl1 := st1.Attempts[0]
	if shl1.TabID != "" || shl1.Pane != "" || shl1.PanePID != 0 || shl1.Spawning != "" {
		t.Fatalf("SHL-1 live bindings not cleared: %+v", shl1)
	}
	if !shl1.Interrupted || shl1.InterruptedAt == "" {
		t.Fatalf("SHL-1 missing Interrupted marker: %+v", shl1)
	}
	if shl1.IsDone() || shl1.DoneAt != nil {
		t.Fatalf("SHL-1 MUST NEVER be marked Done on worker tab close: %+v", shl1)
	}
	if _, ok := shl1.Escalated[EscalationTabClosed]; !ok {
		t.Fatalf("SHL-1 missing Escalated[%q]: %+v", EscalationTabClosed, shl1.Escalated)
	}
	if len(shl1.Notes) == 0 || !strings.Contains(shl1.Notes[len(shl1.Notes)-1].Text, "closed before completion") {
		t.Fatalf("SHL-1 missing interruption note: %+v", shl1.Notes)
	}

	// Sibling SHL-2 and done SHL-3 untouched.
	if st1.Attempts[1].TabID != siblingTab || st1.Attempts[1].Interrupted {
		t.Fatalf("sibling SHL-2 unexpectedly altered: %+v", st1.Attempts[1])
	}
	if st1.Attempts[2].TabID != workerTab || !st1.Attempts[2].IsDone() {
		t.Fatalf("already-done SHL-3 unexpectedly altered: %+v", st1.Attempts[2])
	}

	// 2. Operator Tab close releases OperatorTabID claim on SHL-2 separately while keeping sibling worker TabID alive!
	resOp, err := ReconcileTabClose(statePath, opTab, ReconcileTabCloseOptions{
		ClearedHostOperator:     true,
		ClearedOperatorPlanKeys: []string{pk.String()},
		Now:                     func() time.Time { return fixedNow.Add(time.Minute) },
	})
	if err != nil {
		t.Fatalf("ReconcileTabClose operator: %v", err)
	}
	if !resOp.ClearedHostOperator || len(resOp.ClearedOperatorPlanKeys) != 1 {
		t.Fatalf("unexpected operator role metadata: %+v", resOp)
	}
	if len(resOp.ReleasedOperatorClaims) != 1 || resOp.ReleasedOperatorClaims[0] != AttemptID(pk, "SHL-2") {
		t.Fatalf("ReleasedOperatorClaims = %v, want [SHL-2]", resOp.ReleasedOperatorClaims)
	}

	st2, err := Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	shl2 := st2.Attempts[1]
	if shl2.OperatorTabID != "" {
		t.Fatalf("SHL-2 OperatorTabID not released: %+v", shl2)
	}
	if shl2.ClaimReleasedReason != ClaimReleaseTabClosed || shl2.ClaimReleasedAt == "" {
		t.Fatalf("SHL-2 missing ClaimReleasedAt/Reason: %+v", shl2)
	}
	if shl2.TabID != siblingTab || shl2.IsDone() || shl2.Interrupted {
		t.Fatalf("SHL-2 worker binding or completion state corrupted by operator close: %+v", shl2)
	}

	// 3. Invalid tab ID rejected cleanly.
	if _, err := ReconcileTabClose(statePath, "not_a_tab", ReconcileTabCloseOptions{}); err == nil {
		t.Fatal("expected invalid tab ID to return error")
	}
}
