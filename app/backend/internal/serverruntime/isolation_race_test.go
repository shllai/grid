package serverruntime

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/gridstore"
	"grid/internal/operator"
)

func TestRuntimeLockPlanTickIsolatesPlansAndSerializesSamePlan_RaceSafe(t *testing.T) {
	rt := New(Options{})
	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}

	// Prove planA and planB acquire tick locks concurrently without blocking each other.
	entered := make(chan operator.PlanKey, 2)
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	for _, pk := range []operator.PlanKey{planA, planB} {
		go func(plan operator.PlanKey) {
			defer wg.Done()
			unlock, err := rt.lockPlanTick(context.Background(), plan)
			if err != nil {
				t.Errorf("lockPlanTick(%s): %v", plan, err)
				return
			}
			defer unlock()
			entered <- plan
			<-release
		}(pk)
	}
	seen := map[operator.PlanKey]bool{}
	for range 2 {
		select {
		case pk := <-entered:
			seen[pk] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("planA and planB did not hold tick locks concurrently; saw %v", seen)
		}
	}
	if !seen[planA] || !seen[planB] {
		t.Fatalf("unexpected concurrent plans: %v", seen)
	}
	close(release)
	wg.Wait()

	// Prove competing ticks for ONE plan serialize strictly (maxActive == 1).
	var active, maxActive, completed atomic.Int32
	const contenders = 8
	wg.Add(contenders)
	for range contenders {
		go func() {
			defer wg.Done()
			unlock, err := rt.lockPlanTick(context.Background(), planA)
			if err != nil {
				t.Errorf("lockPlanTick contention: %v", err)
				return
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			active.Add(-1)
			completed.Add(1)
			unlock()
		}()
	}
	wg.Wait()
	if maxActive.Load() != 1 || completed.Load() != contenders {
		t.Fatalf("serialization failed: maxActive=%d completed=%d", maxActive.Load(), completed.Load())
	}
}

func TestBuildGridPlanMachineEnvIsolatesTwoPlansAcrossRestart_RaceSafe(t *testing.T) {
	tmp := t.TempDir()
	gridDir := filepath.Join(tmp, "grid")
	statePath := filepath.Join(tmp, "operator", operator.HostStateFileName)

	openService := func() (*gridstore.Store, *gridstore.Service) {
		store := gridstore.NewStore(gridDir)
		svc := gridstore.NewService(store, nil, gridstore.ServiceOptions{})
		return store, svc
	}

	store1, _ := openService()
	wsID := gridstore.NewWorkspaceID()
	if _, _, _, err := store1.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		Rev:           1,
		UpdatedAt:     time.Now().UTC(),
		ID:            wsID,
		Slug:          "aws-01",
		Name:          "aws-01",
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{}); err != nil {
		t.Fatal(err)
	}

	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}
	idA := operator.AttemptID(planA, "SHL-1")
	idB := operator.AttemptID(planB, "SHL-1")

	if err := operator.Mutate(statePath, func(st *operator.State) error {
		st.Attempts = append(st.Attempts,
			operator.Attempt{
				ID: idA, Workspace: "aws-01", PlanKey: planA, IssueKey: "SHL-1",
				Branch: operator.PlanWorktreeName(planA, "SHL-1"),
				Pane:   "sfc_a", Escalated: map[string]interface{}{},
			},
			operator.Attempt{
				ID: idB, Workspace: "aws-01", PlanKey: planB, IssueKey: "SHL-1",
				Branch: operator.PlanWorktreeName(planB, "SHL-1"),
				Pane:   "sfc_b", Escalated: map[string]interface{}{},
			},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate server restart: close store1 and reopen fresh store2 + service2.
	if err := store1.Close(); err != nil {
		t.Fatal(err)
	}
	store2, svc2 := openService()
	t.Cleanup(func() { _ = store2.Close() })

	ctx := context.Background()
	envA, err := BuildGridPlanMachineEnv(ctx, GridPlanEnvOptions{
		Service:   svc2,
		Workspace: "aws-01",
		PlanKey:   planA,
		StatePath: statePath,
	})
	if err != nil {
		t.Fatalf("BuildGridPlanMachineEnv(planA): %v", err)
	}
	envB, err := BuildGridPlanMachineEnv(ctx, GridPlanEnvOptions{
		Service:   svc2,
		Workspace: "aws-01",
		PlanKey:   planB,
		StatePath: statePath,
	})
	if err != nil {
		t.Fatalf("BuildGridPlanMachineEnv(planB): %v", err)
	}

	// Invalid / empty PlanKey must fail closed.
	if _, err := BuildGridPlanMachineEnv(ctx, GridPlanEnvOptions{
		Service:   svc2,
		Workspace: "aws-01",
		StatePath: statePath,
	}); err == nil {
		t.Fatal("expected BuildGridPlanMachineEnv to reject empty PlanKey")
	}

	// Concurrent post-restart queue snapshots must each see ONLY their own plan's SHL-1.
	var snapA, snapB []autopilot.QueueSnapshotItem
	var errA, errB error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); snapA, errA = envA.QueueSnapshot(ctx) }()
	go func() { defer wg.Done(); snapB, errB = envB.QueueSnapshot(ctx) }()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("post-restart QueueSnapshot errors: A=%v B=%v", errA, errB)
	}
	if len(snapA) != 1 || snapA[0].ID != idA || snapA[0].PlanKey != planA {
		t.Fatalf("snapA = %+v, want strictly %s", snapA, idA)
	}
	if len(snapB) != 1 || snapB[0].ID != idB || snapB[0].PlanKey != planB {
		t.Fatalf("snapB = %+v, want strictly %s", snapB, idB)
	}
}
