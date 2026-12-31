package autopilot

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/operator"
)

func TestConcurrentMultiWorkspaceAutopilot_RaceSafe(t *testing.T) {
	h := newHarness(t)
	repos := make([]*testRepo, 4)
	for i := range repos {
		repos[i] = newRepo(t, fmt.Sprintf("repo-%d", i))
	}
	statePath := filepath.Join(t.TempDir(), "operator", operator.HostStateFileName)

	ctx := context.Background()
	const workspaces = 4
	var wg sync.WaitGroup
	errs := make(chan error, workspaces*2)

	for i := 0; i < workspaces; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ws := fmt.Sprintf("ws-%d", i+1)
			pk := operator.PlanKey{Org: fmt.Sprintf("org-%d", i+1), Project: fmt.Sprintf("proj-%d", i+1)}
			env := h.env
			env.Server = ws
			env.PlanKey = pk
			env.StatePath = statePath
			env.Spawn = newFakeSpawner(t)

			id := operator.AttemptID(pk, fmt.Sprintf("SHL-%d", i+1))
			rec, err := Enqueue(ctx, env, []Entry{{
				ID:    id,
				Repo:  repos[i].Dir,
				Task:  "parallel task",
				Plain: true,
			}}, QueueOptions{Mode: operator.MergeModeMergeAuto}, "")
			if err != nil {
				errs <- fmt.Errorf("Enqueue(%s): %w", ws, err)
				return
			}
			if len(rec.Items) != 1 || rec.Items[0] != id {
				errs <- fmt.Errorf("Enqueue(%s) items = %v", ws, rec.Items)
				return
			}
			res, err := Step(ctx, env)
			if err != nil {
				errs <- fmt.Errorf("Step(%s): %w", ws, err)
				return
			}
			if res.Busy {
				errs <- fmt.Errorf("Step(%s) reported busy on distinct workspace lock", ws)
				return
			}
			if _, err := Status(ctx, env); err != nil {
				errs <- fmt.Errorf("Status(%s): %w", ws, err)
				return
			}
			if _, err := SnapshotQueue(statePath, ws); err != nil {
				errs <- fmt.Errorf("SnapshotQueue(%s): %w", ws, err)
				return
			}
		}(i)
	}

	// Concurrent lock-free readers on shared state.yaml.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 10; iter++ {
				if _, err := operator.Load(statePath); err != nil {
					errs <- fmt.Errorf("Load: %w", err)
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	st, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Attempts) != workspaces {
		t.Fatalf("Attempts = %d, want %d", len(st.Attempts), workspaces)
	}
	for i := 0; i < workspaces; i++ {
		pk := operator.PlanKey{Org: fmt.Sprintf("org-%d", i+1), Project: fmt.Sprintf("proj-%d", i+1)}
		id := operator.AttemptID(pk, fmt.Sprintf("SHL-%d", i+1))
		idx := operator.IndexOfAttempt(st.Attempts, id)
		if idx < 0 || st.Attempts[idx].Pane == "" {
			t.Errorf("attempt %s missing or unspawned: %+v", id, st.Attempts)
		}
	}
}

type barrierSpawner struct {
	inner     Spawner
	onEnter   func(SpawnRequest)
	proceedCh <-chan struct{}
}

func (b barrierSpawner) Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	if b.onEnter != nil {
		b.onEnter(req)
	}
	if b.proceedCh != nil {
		select {
		case <-b.proceedCh:
		case <-ctx.Done():
			return SpawnResult{}, ctx.Err()
		}
	}
	return b.inner.Spawn(ctx, req)
}

func TestConcurrentPlansSameWorkspaceIdenticalIssueKey_RaceSafe(t *testing.T) {
	h := newHarness(t)
	sharedRepo := newRepo(t, "shared-repo")
	statePath := filepath.Join(t.TempDir(), "operator", operator.HostStateFileName)

	const hostWS = "aws-01"
	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}
	idA := operator.AttemptID(planA, "SHL-1")
	idB := operator.AttemptID(planB, "SHL-1")
	idNonPlan := "adhoc-1"

	// Shared GH stub with distinct PRs for Plan A's and Plan B's distinct branches.
	wtA := operator.PlanWorktreeName(planA, "SHL-1")
	wtB := operator.PlanWorktreeName(planB, "SHL-1")
	h.gh.add(101, wtA)
	h.gh.add(202, wtB)

	makeEnv := func(pk operator.PlanKey, spawner Spawner) Env {
		env := h.env
		env.Server = hostWS
		env.PlanKey = pk
		env.StatePath = statePath
		env.Spawn = spawner
		return env
	}

	ctx := context.Background()

	// Barrier proves Plan A and Plan B execute Spawn CONCURRENTLY on the same workspace.
	entered := make(chan string, 2)
	release := make(chan struct{})
	var bothActive atomic.Int32

	envA := makeEnv(planA, barrierSpawner{
		inner:     newFakeSpawner(t),
		onEnter:   func(req SpawnRequest) { entered <- req.WorktreeName },
		proceedCh: release,
	})
	envB := makeEnv(planB, barrierSpawner{
		inner:     newFakeSpawner(t),
		onEnter:   func(req SpawnRequest) { entered <- req.WorktreeName },
		proceedCh: release,
	})
	envNonPlan := makeEnv(operator.PlanKey{}, newFakeSpawner(t))

	var wg sync.WaitGroup
	errs := make(chan error, 8)

	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, err := Enqueue(ctx, envA, []Entry{{
			ID: idA, Repo: sharedRepo.Dir, Task: "org-a SHL-1", Plain: true,
		}}, QueueOptions{Mode: operator.MergeModeMergeAuto}, ""); err != nil {
			errs <- fmt.Errorf("planA enqueue: %w", err)
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := Enqueue(ctx, envB, []Entry{{
			ID: idB, Repo: sharedRepo.Dir, Task: "org-b SHL-1", Plain: true,
		}}, QueueOptions{Mode: operator.MergeModeMergeAuto}, ""); err != nil {
			errs <- fmt.Errorf("planB enqueue: %w", err)
		}
	}()

	// Wait until BOTH Plan A and Plan B are simultaneously inside Spawn on aws-01!
	seenWTs := map[string]bool{}
	for range 2 {
		select {
		case wt := <-entered:
			seenWTs[wt] = true
			bothActive.Add(1)
		case <-time.After(5 * time.Second):
			t.Fatalf("plans on same host workspace did not run concurrently; saw %v", seenWTs)
		}
	}
	if !seenWTs[wtA] || !seenWTs[wtB] {
		t.Fatalf("unexpected concurrent worktrees: %v (want %s and %s)", seenWTs, wtA, wtB)
	}

	// While Plan A holds pass-plan.org-a_aaaa1111aaaa.lock, a competing Step for
	// Plan A MUST report Busy (serialized), while non-plan execution on aws-01
	// runs cleanly without blocking!
	competingA, err := Step(ctx, envA)
	if err != nil || !competingA.Busy {
		t.Fatalf("competing planA step = (%+v, %v), want Busy=true", competingA, err)
	}
	if _, err := Enqueue(ctx, envNonPlan, []Entry{{
		ID: idNonPlan, Repo: sharedRepo.Dir, Task: "standalone task", Plain: true,
	}}, QueueOptions{}, ""); err != nil {
		t.Fatalf("non-plan enqueue blocked by active plan locks: %v", err)
	}

	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Mark both plan attempts completed and run concurrent PR tracking passes.
	now := time.Now().UTC().Format(time.RFC3339)
	if err := operator.Mutate(statePath, func(st *operator.State) error {
		for i := range st.Attempts {
			if st.Attempts[i].ID == idA || st.Attempts[i].ID == idB {
				st.Attempts[i].DoneAt = &now
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var prWG sync.WaitGroup
	prWG.Add(2)
	go func() {
		defer prWG.Done()
		if _, err := Step(ctx, makeEnv(planA, newFakeSpawner(t))); err != nil {
			t.Errorf("planA trackPR step: %v", err)
		}
	}()
	go func() {
		defer prWG.Done()
		if _, err := Step(ctx, makeEnv(planB, newFakeSpawner(t))); err != nil {
			t.Errorf("planB trackPR step: %v", err)
		}
	}()
	prWG.Wait()

	// Verify strict isolation of attempts, branches, PR numbers, and snapshots.
	st, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Attempts) != 3 {
		t.Fatalf("attempts = %d, want 3 (planA, planB, non-plan)", len(st.Attempts))
	}
	aA := st.Attempts[operator.IndexOfAttempt(st.Attempts, idA)]
	aB := st.Attempts[operator.IndexOfAttempt(st.Attempts, idB)]
	aNP := st.Attempts[operator.IndexOfAttempt(st.Attempts, idNonPlan)]

	if aA.PlanKey != planA || aA.Branch != wtA || aA.PR == nil || aA.PR.Number != 101 {
		t.Fatalf("planA attempt = %+v, want planA branch=%s PR=#101", aA, wtA)
	}
	if aB.PlanKey != planB || aB.Branch != wtB || aB.PR == nil || aB.PR.Number != 202 {
		t.Fatalf("planB attempt = %+v, want planB branch=%s PR=#202", aB, wtB)
	}
	if !aNP.PlanKey.IsZero() || aNP.Branch != idNonPlan || aNP.Pane == "" {
		t.Fatalf("non-plan attempt = %+v", aNP)
	}

	snapA, err := SnapshotPlanQueue(statePath, planA)
	if err != nil || len(snapA) != 1 || snapA[0].ID != idA {
		t.Fatalf("SnapshotPlanQueue(planA) = %+v, %v", snapA, err)
	}
	snapB, err := SnapshotPlanQueue(statePath, planB)
	if err != nil || len(snapB) != 1 || snapB[0].ID != idB {
		t.Fatalf("SnapshotPlanQueue(planB) = %+v, %v", snapB, err)
	}
}
