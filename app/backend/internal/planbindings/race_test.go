package planbindings

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"grid/internal/gridv2"
)

func TestConcurrentPlanBindingsAndTabClose_RaceSafe(t *testing.T) {
	ctx := context.Background()
	host, svc, _ := newTestHostAndService(t)

	pageA := "pg_3mx8k4qp9w2d"
	pageB := "pg_6rv2t8yn4h5c"
	pane1 := "pane_01JXYZ00000000000000000001"
	pane2 := "pane_01JXYZ00000000000000000002"

	tabs := make([]string, 6)
	for i := range tabs {
		id, err := gridv2.NewPublicID(gridv2.PublicIDTab)
		if err != nil {
			t.Fatal(err)
		}
		tabs[i] = id
		if err := host.AddTab(ctx, id, pageA, pane1); err != nil {
			t.Fatal(err)
		}
	}

	plans := []string{
		"org-a:plan-1",
		"org-a:plan-2",
		"org-b:plan-1",
		"org-c:plan-1",
	}

	// Bind all plans concurrently with CAS retry.
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for i, pk := range plans {
		wg.Add(1)
		go func(idx int, planKey string) {
			defer wg.Done()
			opTab := ""
			if idx < len(tabs) {
				opTab = tabs[idx]
			}
			for range 20 {
				cur, err := svc.List(ctx)
				if err != nil {
					errCh <- err
					return
				}
				_, err = svc.Bind(ctx, gridv2.BindPlanReq{
					ExpectedRev:   cur.Rev,
					PlanKey:       planKey,
					OperatorTabID: opTab,
				})
				if err == nil || errors.Is(err, ErrPlanAlreadyBound) {
					return
				}
				if !errors.Is(err, ErrRevConflict) {
					errCh <- fmt.Errorf("bind %s: %w", planKey, err)
					return
				}
			}
			errCh <- fmt.Errorf("bind %s exceeded CAS retries", planKey)
		}(i, pk)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Concurrent reads, issue links, Tab moves, operator updates, and Tab close.
	var opsWG sync.WaitGroup
	for i := range 8 {
		opsWG.Add(1)
		go func(worker int) {
			defer opsWG.Done()
			for step := range 10 {
				if _, err := svc.List(ctx); err != nil {
					t.Errorf("worker %d List: %v", worker, err)
					return
				}
				if _, err := svc.ListBoundPlanKeys(ctx); err != nil {
					t.Errorf("worker %d ListBoundPlanKeys: %v", worker, err)
					return
				}
				switch worker % 4 {
				case 0:
					cur, _ := svc.List(ctx)
					_, _, _, _ = svc.LinkIssueTab(ctx, cur.Rev, "", gridv2.PlanIssueLink{
						PlanKey:  plans[step%len(plans)],
						IssueKey: fmt.Sprintf("SHL-%d", 100+step),
						TabID:    tabs[4],
						Role:     "worker",
					})
				case 1:
					_, _ = host.MoveTab(ctx, tabs[4], pageB, pane2)
				case 2:
					cur, _ := svc.List(ctx)
					_, _ = svc.SetOperator(ctx, gridv2.SetPlanOperatorReq{
						ExpectedRev:   cur.Rev,
						PlanKey:       plans[0],
						OperatorTabID: tabs[5],
					})
				case 3:
					if step == 5 {
						_, _, _ = host.CloseTab(ctx, tabs[1])
					}
				}
			}
		}(i)
	}
	opsWG.Wait()

	// Final consistency check: all 4 plans still bound, and closed tab tabs[1] has zero references.
	final, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Bindings) != len(plans) {
		t.Fatalf("final bindings count = %d, want %d", len(final.Bindings), len(plans))
	}
	for _, b := range final.Bindings {
		if b.OperatorTabID == tabs[1] {
			t.Fatalf("closed tab %s still referenced as operator on %s", tabs[1], b.PlanKey)
		}
	}
	for _, l := range final.IssueLinks {
		if l.TabID == tabs[1] {
			t.Fatalf("closed tab %s still referenced in issue link %+v", tabs[1], l)
		}
	}
}
