package operator

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReconcileOperatorTakeover_ReleasesScopedClaimsAndPreservesSeq(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	pkA := PlanKey{Org: "shllai", Project: "aaaaaaaa1111"}
	pkB := PlanKey{Org: "shllai", Project: "bbbbbbbb2222"}
	doneAt := "2026-12-30T10:00:00Z"
	oldTab := "tab_111111111111"
	newTab := "tab_222222222222"
	fixedNow := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)

	err := Mutate(statePath, func(st *State) error {
		st.MigratedLegacy = true
		st.Attempts = []Attempt{
			{
				ID:            AttemptID(pkA, "SHL-1"),
				Workspace:     "host_1",
				PlanKey:       pkA,
				IssueKey:      "SHL-1",
				ExecutionMode: "operator",
				AttemptSeq:    3,
				OperatorTabID: oldTab,
				ClaimedAt:     "2026-12-31T15:00:00Z",
				Escalated:     map[string]interface{}{},
				AddedAt:       "2026-12-31T15:00:00Z",
				UpdatedAt:     "2026-12-31T15:00:00Z",
			},
			{
				ID:            AttemptID(pkA, "SHL-2"),
				Workspace:     "host_1",
				PlanKey:       pkA,
				IssueKey:      "SHL-2",
				ExecutionMode: "operator",
				AttemptSeq:    1,
				OperatorTabID: oldTab,
				DoneAt:        &doneAt,
				Escalated:     map[string]interface{}{},
				AddedAt:       "2026-12-30T09:00:00Z",
				UpdatedAt:     "2026-12-30T10:00:00Z",
			},
			{
				ID:            AttemptID(pkB, "SHL-3"),
				Workspace:     "host_1",
				PlanKey:       pkB,
				IssueKey:      "SHL-3",
				ExecutionMode: "operator",
				AttemptSeq:    2,
				OperatorTabID: oldTab,
				Escalated:     map[string]interface{}{},
				AddedAt:       "2026-12-31T15:00:00Z",
				UpdatedAt:     "2026-12-31T15:00:00Z",
			},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := ReconcileOperatorTakeover(statePath, pkA, oldTab, newTab, func() time.Time { return fixedNow })
	if err != nil {
		t.Fatalf("ReconcileOperatorTakeover: %v", err)
	}
	if len(res.ReleasedClaims) != 1 || res.ReleasedClaims[0] != AttemptID(pkA, "SHL-1") {
		t.Fatalf("ReleasedClaims = %v, want [SHL-1]", res.ReleasedClaims)
	}

	st, err := Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	shl1 := st.Attempts[0]
	if shl1.OperatorTabID != "" || shl1.ClaimReleasedReason != ClaimReleaseTakeover || shl1.ClaimReleasedAt == "" {
		t.Fatalf("SHL-1 not properly released: %+v", shl1)
	}
	if shl1.AttemptSeq != 3 || shl1.IsDone() || shl1.DoneAt != nil {
		t.Fatalf("SHL-1 AttemptSeq/DoneAt corrupted: %+v", shl1)
	}
	if len(shl1.Notes) == 0 || !strings.Contains(shl1.Notes[len(shl1.Notes)-1].Text, "takeover") {
		t.Fatalf("SHL-1 missing takeover note: %+v", shl1.Notes)
	}
	// Already-done SHL-2 and sibling plan SHL-3 untouched.
	if st.Attempts[1].OperatorTabID != oldTab || !st.Attempts[1].IsDone() {
		t.Fatalf("SHL-2 unexpectedly altered: %+v", st.Attempts[1])
	}
	if st.Attempts[2].OperatorTabID != oldTab || st.Attempts[2].ClaimReleasedAt != "" {
		t.Fatalf("sibling plan SHL-3 unexpectedly altered: %+v", st.Attempts[2])
	}

	// Clearing operator (newTab == "") on pkB also releases SHL-3.
	resClear, err := ReconcileOperatorTakeover(statePath, pkB, oldTab, "", func() time.Time { return fixedNow.Add(time.Minute) })
	if err != nil || len(resClear.ReleasedClaims) != 1 {
		t.Fatalf("clear takeover = (%+v, %v)", resClear, err)
	}

	// Validation errors.
	if _, err := ReconcileOperatorTakeover(statePath, PlanKey{}, oldTab, newTab, nil); !isInvalid(err) {
		t.Errorf("expected invalid plan key error, got %v", err)
	}
	if _, err := ReconcileOperatorTakeover(statePath, pkA, "bad", newTab, nil); !isInvalid(err) {
		t.Errorf("expected invalid previous tab error, got %v", err)
	}
	if _, err := ReconcileOperatorTakeover(statePath, pkA, oldTab, "bad", nil); !isInvalid(err) {
		t.Errorf("expected invalid new tab error, got %v", err)
	}
}

func TestReconcileOperatorTakeover_RaceConcurrent(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "operator", "state.yaml")
	pk := PlanKey{Org: "shllai", Project: "cccccccc3333"}
	tabA := "tab_aaaaaaaaaaaa"
	tabB := "tab_bbbbbbbbbbbb"
	tabC := "tab_cccccccccccc"

	if err := Mutate(statePath, func(st *State) error {
		st.MigratedLegacy = true
		st.Attempts = []Attempt{{
			ID:            AttemptID(pk, "SHL-9"),
			Workspace:     "host_1",
			PlanKey:       pk,
			IssueKey:      "SHL-9",
			ExecutionMode: "operator",
			AttemptSeq:    1,
			OperatorTabID: tabA,
			Escalated:     map[string]interface{}{},
			AddedAt:       "2026-12-31T15:00:00Z",
			UpdatedAt:     "2026-12-31T15:00:00Z",
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for _, fn := range []func(){
		func() { _, _ = ReconcileOperatorTakeover(statePath, pk, tabA, tabB, nil) },
		func() { _, _ = ReconcileTabClose(statePath, tabA, ReconcileTabCloseOptions{}) },
		func() { _, _ = ReconcileOperatorTakeover(statePath, pk, tabB, tabC, nil) },
	} {
		wg.Add(1)
		go func(f func()) {
			defer wg.Done()
			f()
		}(fn)
	}
	wg.Wait()

	st, err := Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Attempts[0].OperatorTabID != "" || st.Attempts[0].IsDone() {
		t.Fatalf("unexpected concurrent final state: %+v", st.Attempts[0])
	}
}
