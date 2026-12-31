package serverruntime

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"grid/internal/gridv2"
	"grid/internal/operator"
	"grid/internal/operatorloop"
	"grid/internal/planbindings"
	"grid/internal/tmux"
)

func TestHostLoopEnumeratesAndTicksMultiplePlansIndependentlyOnOneHost_RaceSafe(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	hostID := "host_y8m4k2qx7n3p"

	host, err := planbindings.OpenSQLiteHost(filepath.Join(tmp, "state.db"), planbindings.WithHostID(hostID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	pbSvc := planbindings.NewService(host)

	pageA := "pg_3mx8k4qp9w2d"
	pane1 := "pane_01JXYZ00000000000000000001"
	opTabA := "tab_7kf3m9x2qp4d"
	opTabC := "tab_4vn8p2w6ry9z"
	if err := host.AddTab(ctx, opTabA, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, opTabC, pageA, pane1); err != nil {
		t.Fatal(err)
	}

	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}
	planC := operator.PlanKey{Org: "org-c", Project: "cccc3333cccc"}

	// Plan A WITH Operator Tab, Plan B WITHOUT Operator Tab, Plan C WITH Operator Tab.
	r1, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: 1, PlanKey: planA.String(), OperatorTabID: opTabA, OperatorRoot: "/repo/a"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r1.Rev, PlanKey: planB.String(), OperatorRoot: "/repo/b"})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r2.Rev, PlanKey: planC.String(), OperatorTabID: opTabC, OperatorRoot: "/repo/c"})
	if err != nil {
		t.Fatal(err)
	}

	rt := New(Options{
		PlanBindings: pbSvc,
	})

	// 1. Verify Runtime.ListBoundPlanTargets enumerates all 3 plans on the single host.
	targets, err := rt.ListBoundPlanTargets(ctx, []string{hostID})
	if err != nil {
		t.Fatalf("ListBoundPlanTargets: %v", err)
	}
	if len(targets) != 3 {
		t.Fatalf("targets len = %d, want 3 (%+v)", len(targets), targets)
	}

	// 2. Drive real operatorloop.HostLoop with a concurrency barrier proving all 3
	// plans tick independently in parallel on the single host Workspace!
	statePath := filepath.Join(tmp, "operator", "state.yaml")
	logPath := filepath.Join(tmp, "operator", "loop.log")
	wakePath := filepath.Join(tmp, "operator", "host.wake")
	cursorPath := filepath.Join(tmp, "operator", "host.cursor")

	entered := make(chan operator.PlanKey, 3)
	release := make(chan struct{})
	var tickMu sync.Mutex
	ticked := map[operator.PlanKey]int{}
	barrierEnabled := true

	hl := operatorloop.NewHostLoop(operatorloop.HostLoopDeps{
		HostServer:  "rk-daemon",
		StatePath:   func() (string, error) { return statePath, nil },
		LogPath:     func() (string, error) { return logPath, nil },
		WakePath:    func() (string, error) { return wakePath, nil },
		CursorPath:  func() (string, error) { return cursorPath, nil },
		CronDir:     func() (string, error) { return filepath.Join(tmp, "cron"), nil },
		ListServers: func(context.Context) ([]string, error) { return []string{hostID}, nil },
		ListRunWindows: func(context.Context, string) ([]tmux.RunWindow, error) {
			return nil, nil
		},
		ListWindows: func(context.Context, string) ([]tmux.WindowInfo, error) {
			return nil, nil
		},
		ListPlans: rt.ListBoundPlanTargets,
		PlanBatchProbe: func(_ context.Context, plans []operator.PlanKey, _ map[operator.PlanKey]bool) map[operator.PlanKey]bool {
			out := make(map[operator.PlanKey]bool, len(plans))
			for _, p := range plans {
				out[p] = true
			}
			return out
		},
		PlanTick: func(_ context.Context, target operatorloop.PlanTarget, _ string) (bool, error) {
			if target.Workspace != hostID {
				t.Errorf("unexpected target.Workspace = %q, want %q", target.Workspace, hostID)
			}
			tickMu.Lock()
			ticked[target.PlanKey]++
			useBarrier := barrierEnabled
			tickMu.Unlock()
			if useBarrier {
				entered <- target.PlanKey
				<-release
			}
			return false, nil
		},
		AutopilotStep: func(context.Context, string) (*operatorloop.PassRecord, error) {
			return &operatorloop.PassRecord{}, nil
		},
		CheckHost: func(context.Context, string, []string, operator.CheckOptions) (operator.HostCheckResult, error) {
			return operator.HostCheckResult{}, nil
		},
		CronTicker: func() bool { return true },
	})

	stepDone := make(chan struct{})
	go func() {
		defer close(stepDone)
		hl.Step(ctx)
	}()

	seenConcurrent := map[operator.PlanKey]bool{}
	for range 3 {
		select {
		case pk := <-entered:
			seenConcurrent[pk] = true
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatalf("all 3 plans did not tick concurrently on one host; saw %v", seenConcurrent)
		}
	}
	close(release)
	<-stepDone

	if !seenConcurrent[planA] || !seenConcurrent[planB] || !seenConcurrent[planC] {
		t.Fatalf("expected planA, planB (no operator tab), and planC all ticked concurrently; saw %v", seenConcurrent)
	}

	// 3. Close opTabA -> Plan A loses its Operator Tab, yet stays bound and STILL ticks!
	if _, _, err := host.CloseTab(ctx, opTabA); err != nil {
		t.Fatal(err)
	}
	bA, ok, err := pbSvc.GetBinding(ctx, planA.String())
	if err != nil || !ok || bA.OperatorTabID != "" {
		t.Fatalf("expected Plan A preserved with cleared OperatorTabID, got (%+v, %v, %v)", bA, ok, err)
	}

	// 4. Scoped unbind of Plan B -> only Plan A and Plan C enumerate and tick!
	cur, err := pbSvc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pbSvc.Unbind(ctx, gridv2.UnbindPlanReq{ExpectedRev: cur.Rev, PlanKey: planB.String()}); err != nil {
		t.Fatal(err)
	}
	_ = r3

	tickMu.Lock()
	barrierEnabled = false
	ticked = map[operator.PlanKey]int{}
	tickMu.Unlock()

	hl.Step(ctx)

	tickMu.Lock()
	defer tickMu.Unlock()
	if ticked[planA] != 1 || ticked[planC] != 1 || ticked[planB] != 0 {
		t.Fatalf("after close(opTabA)+unbind(planB) ticks = %v, want planA=1 planB=0 planC=1", ticked)
	}
}

func TestPlanScopedIssueLinksAndOperatorRootIsolation(t *testing.T) {
	ctx := context.Background()
	hostID := "host_y8m4k2qx7n3p"
	host, err := planbindings.OpenSQLiteHost(filepath.Join(t.TempDir(), "state.db"), planbindings.WithHostID(hostID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	pbSvc := planbindings.NewService(host)

	pageA := "pg_3mx8k4qp9w2d"
	pane1 := "pane_01JXYZ00000000000000000001"
	tabA := "tab_7kf3m9x2qp4d"
	tabB := "tab_4vn8p2w6ry9z"
	if err := host.AddTab(ctx, tabA, pageA, pane1); err != nil {
		t.Fatal(err)
	}
	if err := host.AddTab(ctx, tabB, pageA, pane1); err != nil {
		t.Fatal(err)
	}

	planA := operator.PlanKey{Org: "org-a", Project: "same-slug"}
	planB := operator.PlanKey{Org: "org-b", Project: "same-slug"}

	r1, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: 1, PlanKey: planA.String(), OperatorRoot: "/repo/org-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pbSvc.Bind(ctx, gridv2.BindPlanReq{ExpectedRev: r1.Rev, PlanKey: planB.String(), OperatorRoot: "/repo/org-b"}); err != nil {
		t.Fatal(err)
	}

	if err := StampPlanIssueTabWithCAS(ctx, pbSvc, planA, tabA, "ENG-42", "worker"); err != nil {
		t.Fatal(err)
	}
	if err := StampPlanIssueTabWithCAS(ctx, pbSvc, planB, tabB, "ENG-42", "worker"); err != nil {
		t.Fatal(err)
	}

	rootA, err := ResolvePlanOperatorRoot(ctx, pbSvc, planA)
	if err != nil || rootA != "/repo/org-a" {
		t.Fatalf("rootA = (%q, %v)", rootA, err)
	}
	rootB, err := ResolvePlanOperatorRoot(ctx, pbSvc, planB)
	if err != nil || rootB != "/repo/org-b" {
		t.Fatalf("rootB = (%q, %v)", rootB, err)
	}

	winsA, err := ListPlanIssueWindowsFromBindings(ctx, pbSvc, hostID, planA)
	if err != nil || len(winsA) != 1 || winsA[0].WindowID != tabA || winsA[0].IssueKey != "ENG-42" {
		t.Fatalf("winsA = (%+v, %v)", winsA, err)
	}
	winsB, err := ListPlanIssueWindowsFromBindings(ctx, pbSvc, hostID, planB)
	if err != nil || len(winsB) != 1 || winsB[0].WindowID != tabB || winsB[0].IssueKey != "ENG-42" {
		t.Fatalf("winsB = (%+v, %v)", winsB, err)
	}
}
