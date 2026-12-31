package planbindings_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"grid/internal/gridv2"
	"grid/internal/planbindings"
)

func TestSetOperator_RejectsNonTerminalTabs(t *testing.T) {
	ctx := context.Background()
	host, err := planbindings.OpenSQLiteHost(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	svc := planbindings.NewService(host)

	pageA := "pg_3mx8k4qp9w2d"
	pane1 := "pane_01JXYZ00000000000000000001"
	termTab := "tab_7kf3m9x2qp4d"
	webTab := "tab_4vn8p2w6ry9z"
	planTab := "tab_8cj5t3b7hm2e"
	settingsTab := "tab_5dq9g4k8ns3a"

	if err := host.AddTabWithKind(ctx, termTab, pageA, pane1, gridv2.TabTerminal); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTabWithKind(ctx, webTab, pageA, pane1, gridv2.TabWebview); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTabWithKind(ctx, planTab, pageA, pane1, gridv2.TabPlan); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTabWithKind(ctx, settingsTab, pageA, pane1, gridv2.TabSettings); err != nil {
		t.Fatal(err)
	}

	// Bind with non-terminal Tab must fail with 400 invalid_request.
	for _, nonTerm := range []string{webTab, planTab, settingsTab} {
		_, err := svc.Bind(ctx, gridv2.BindPlanReq{
			ExpectedRev:   1,
			PlanKey:       "shllai:demo",
			OperatorTabID: nonTerm,
		})
		if !errors.Is(err, planbindings.ErrValidation) {
			t.Fatalf("Bind with non-terminal %s err = %v, want ErrValidation", nonTerm, err)
		}
		status, apiErr := planbindings.MapAPIError(err)
		if status != 400 || apiErr.Code != gridv2.ErrCodeInvalidRequest {
			t.Fatalf("MapAPIError = (%d, %+v), want 400 invalid_request", status, apiErr)
		}
	}

	// Bind cleanly with terminal Tab.
	bound, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   1,
		PlanKey:       "shllai:demo",
		OperatorTabID: termTab,
	})
	if err != nil {
		t.Fatalf("Bind terminal: %v", err)
	}

	// SetOperator with non-terminal Tabs must fail with 400 invalid_request and keep termTab bound.
	for _, nonTerm := range []string{webTab, planTab, settingsTab} {
		_, err := svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
			ExpectedRev:   bound.Rev,
			PlanKey:       "shllai:demo",
			OperatorTabID: nonTerm,
		})
		if !errors.Is(err, planbindings.ErrValidation) {
			t.Fatalf("SetOperator with non-terminal %s err = %v, want ErrValidation", nonTerm, err)
		}
	}

	got, ok, err := svc.GetBinding(ctx, "shllai:demo")
	if err != nil || !ok || got.OperatorTabID != termTab {
		t.Fatalf("binding mutated after rejected assignments: (%+v, %v, %v)", got, ok, err)
	}
}

func TestSetOperator_AtomicTakeoverExpectedOperatorAndConcurrentRace(t *testing.T) {
	ctx := context.Background()
	host, err := planbindings.OpenSQLiteHost(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	svc := planbindings.NewService(host)

	pageA := "pg_3mx8k4qp9w2d"
	pane1 := "pane_01JXYZ00000000000000000001"
	tabOld := "tab_7kf3m9x2qp4d"
	tabNewA := "tab_9fx2r6m3vw7b"
	tabNewB := "tab_4vn8p2w6ry9z"
	for _, id := range []string{tabOld, tabNewA, tabNewB} {
		if err := host.AddTab(ctx, id, pageA, pane1); err != nil {
			t.Fatal(err)
		}
	}

	b0, err := svc.Bind(ctx, gridv2.BindPlanReq{
		ExpectedRev:   1,
		PlanKey:       "shllai:takeover",
		OperatorTabID: tabOld,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Mismatched expected_operator_tab_id -> 409 rev_conflict.
	_, err = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:           b0.Rev,
		PlanKey:               "shllai:takeover",
		OperatorTabID:         tabNewA,
		ExpectedOperatorTabID: &tabNewB,
	})
	if !errors.Is(err, planbindings.ErrRevConflict) {
		t.Fatalf("mismatched expected_operator_tab_id err = %v, want ErrRevConflict", err)
	}

	// Concurrent takeover race: 6 goroutines race on the same expected_rev + expected_operator_tab_id.
	const racers = 6
	candidates := []string{tabNewA, tabNewB}
	var wins atomic.Int32
	var conflicts atomic.Int32
	var winnerTab string
	var winnerMu sync.Mutex

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			target := candidates[idx%len(candidates)]
			res, rerr := svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
				ExpectedRev:           b0.Rev,
				PlanKey:               "shllai:takeover",
				OperatorTabID:         target,
				ExpectedOperatorTabID: &tabOld,
			})
			if rerr == nil {
				wins.Add(1)
				winnerMu.Lock()
				winnerTab = res.Binding.OperatorTabID
				if res.PreviousOperatorTabID != tabOld {
					t.Errorf("PreviousOperatorTabID = %q, want %q", res.PreviousOperatorTabID, tabOld)
				}
				winnerMu.Unlock()
				return
			}
			if errors.Is(rerr, planbindings.ErrRevConflict) {
				conflicts.Add(1)
				return
			}
			t.Errorf("unexpected race error: %v", rerr)
		}(i)
	}
	close(start)
	wg.Wait()

	if wins.Load() != 1 || conflicts.Load() != racers-1 {
		t.Fatalf("race wins=%d conflicts=%d, want 1 and %d", wins.Load(), conflicts.Load(), racers-1)
	}

	// Late caller with refreshed rev but stale expected_operator_tab_id=tabOld also fails with 409 rev_conflict.
	listed, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
		ExpectedRev:           listed.Rev,
		PlanKey:               "shllai:takeover",
		OperatorTabID:         tabNewB,
		ExpectedOperatorTabID: &tabOld,
	})
	if !errors.Is(err, planbindings.ErrRevConflict) {
		t.Fatalf("stale expected_operator_tab_id with fresh rev err = %v, want ErrRevConflict", err)
	}

	// Prior tabOld remains active and unkilled on host.
	_, _, ok, err := host.TabLocation(ctx, tabOld)
	if err != nil || !ok {
		t.Fatalf("demoted prior operator tab %s should remain alive: ok=%v err=%v", tabOld, ok, err)
	}
	if got, ok, _ := svc.GetBinding(ctx, "shllai:takeover"); !ok || got.OperatorTabID != winnerTab {
		t.Fatalf("stored operator = %+v, want %q", got, winnerTab)
	}
}
