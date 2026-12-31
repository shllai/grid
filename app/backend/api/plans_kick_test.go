package api

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grid/internal/operator"
)

const statePath = planPath + "/issues/SHL-4/state"

type kickEvent struct {
	server string
	plan   operator.PlanKey
}

// kickRecorder is a tick that notes how many Linear writes existed when it
// started, and then waits for release.
type kickRecorder struct {
	rig     *planRig
	mu      sync.Mutex
	starts  []int
	marked  []bool
	plans   []operator.PlanKey
	started chan kickEvent
	release chan struct{}
}

func newKickRecorder(t *testing.T, rig *planRig) *kickRecorder {
	t.Helper()
	k := &kickRecorder{rig: rig, started: make(chan kickEvent, 16), release: make(chan struct{})}
	rig.srv.plans.cronTicker = func() bool { return true }
	rig.srv.SetPlanKick(context.Background(), k.tick)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		rig.srv.StopPlanKicks(ctx)
	})
	return k
}

func (k *kickRecorder) tick(ctx context.Context, server string, plan operator.PlanKey) {
	_, writes, _ := k.rig.linear.snapshot()
	triggers, _ := operator.ReadHostWake(k.rig.wakePath)
	_, marked := triggers[server]
	k.mu.Lock()
	k.starts = append(k.starts, len(writes))
	k.marked = append(k.marked, marked)
	k.plans = append(k.plans, plan)
	k.mu.Unlock()
	k.started <- kickEvent{server: server, plan: plan}
	select {
	case <-k.release:
	case <-ctx.Done():
	}
}

func (k *kickRecorder) waitStart(t *testing.T) kickEvent {
	t.Helper()
	select {
	case ev := <-k.started:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no tick started")
		return kickEvent{}
	}
}

// waitIdle releases every tick and waits for the kicker to drain.
func (k *kickRecorder) waitIdle(t *testing.T) []int {
	t.Helper()
	close(k.release)
	k.rig.srv.plans.kicker.wg.Wait()
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.starts)
}

func TestPlanKickCoalescesAndDoesNotBlockTheResponse(t *testing.T) {
	rig := newPlanRig(t)
	k := newKickRecorder(t, rig)
	wantPlan := operator.PlanKey{Org: "x", Project: planSlug}

	// The tick stays blocked, so every response below proves no wait.
	if code, out := rig.do(t, http.MethodPost, answerPath, `{"result":"WebGL."}`); code != http.StatusOK {
		t.Fatalf("answer: %d %v", code, out)
	}
	ev := k.waitStart(t)
	if ev.plan != wantPlan || ev.server != "work" {
		t.Fatalf("first kick = %+v, want work / %+v", ev, wantPlan)
	}
	for _, state := range []string{"Backlog", "Ready", "Needs Input"} {
		if code, out := rig.do(t, http.MethodPost, statePath, `{"state":"`+state+`"}`); code != http.StatusOK {
			t.Fatalf("state %s: %d %v", state, code, out)
		}
	}
	_, writes, _ := rig.linear.snapshot()

	starts := k.waitIdle(t)
	if len(starts) != 2 {
		t.Fatalf("ticks = %d, want one running and one queued", len(starts))
	}
	if starts[1] != len(writes) {
		t.Errorf("the queued tick started after %d writes, want all %d", starts[1], len(writes))
	}
	if !k.marked[0] {
		t.Error("the wake marker must be on disk before the tick starts")
	}
}

func TestPlanKickHonorsTheLoopSwitches(t *testing.T) {
	tests := []struct {
		name   string
		ticker bool
		want   int
	}{
		{name: "cron ticker on", ticker: true, want: 1},
		{name: "cron ticker off", ticker: false, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rig := newPlanRig(t)
			k := newKickRecorder(t, rig)
			rig.srv.plans.cronTicker = func() bool { return tc.ticker }
			if code, out := rig.do(t, http.MethodPost, statePath, `{"state":"Ready"}`); code != http.StatusOK {
				t.Fatalf("%d %v", code, out)
			}
			if got := len(k.waitIdle(t)); got != tc.want {
				t.Fatalf("ticks = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestPlanKickIsolatesDistinctPlansOnOneHostAndSerializesSamePlan(t *testing.T) {
	rig := newPlanRig(t)
	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}

	startedA := make(chan struct{}, 4)
	startedB := make(chan struct{}, 4)
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})

	var activeA, maxActiveA atomic.Int32
	var activeBoth, maxActiveBoth atomic.Int32
	var countA, countB atomic.Int32

	rig.srv.plans.cronTicker = func() bool { return true }
	rig.srv.SetPlanKick(context.Background(), func(ctx context.Context, _ string, plan operator.PlanKey) {
		unlock, err := rig.srv.LockPlanTick(ctx, plan)
		if err != nil {
			return
		}
		defer unlock()

		both := activeBoth.Add(1)
		for {
			prev := maxActiveBoth.Load()
			if both <= prev || maxActiveBoth.CompareAndSwap(prev, both) {
				break
			}
		}
		defer activeBoth.Add(-1)

		switch plan {
		case planA:
			cur := activeA.Add(1)
			for {
				prev := maxActiveA.Load()
				if cur <= prev || maxActiveA.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer activeA.Add(-1)
			countA.Add(1)
			startedA <- struct{}{}
			select {
			case <-releaseA:
			case <-ctx.Done():
			}
		case planB:
			countB.Add(1)
			startedB <- struct{}{}
			select {
			case <-releaseB:
			case <-ctx.Done():
			}
		}
	})

	// Kick planA and planB on the SAME host workspace "work" simultaneously.
	rig.srv.kickPlanTick("work", planA, false)
	rig.srv.kickPlanTick("work", planB, false)
	// Competing kicks for planA must coalesce and serialize behind the first.
	rig.srv.kickPlanTick("work", planA, false)
	rig.srv.kickPlanTick("work", planA, false)

	// Both planA and planB must be active simultaneously on the same workspace!
	select {
	case <-startedA:
	case <-time.After(2 * time.Second):
		t.Fatal("planA tick did not start")
	}
	select {
	case <-startedB:
	case <-time.After(2 * time.Second):
		t.Fatal("planB tick blocked on planA on same host workspace")
	}

	// Competing explicit LockPlanTick for planA must block while planA runs,
	// while LockPlanTick for a third plan on the same host succeeds immediately.
	planC := operator.PlanKey{Org: "org-c", Project: "cccc3333cccc"}
	unlockC, err := rig.srv.LockPlanTick(context.Background(), planC)
	if err != nil {
		t.Fatalf("LockPlanTick(planC): %v", err)
	}
	unlockC()

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer shortCancel()
	if _, err := rig.srv.LockPlanTick(shortCtx, planA); err == nil {
		t.Fatal("LockPlanTick(planA) succeeded while planA tick was active")
	}

	close(releaseB)
	close(releaseA)
	rig.srv.plans.kicker.wg.Wait()

	if maxActiveBoth.Load() < 2 {
		t.Fatalf("max concurrent plans = %d, want >= 2", maxActiveBoth.Load())
	}
	if maxActiveA.Load() != 1 {
		t.Fatalf("max concurrent ticks for planA = %d, want 1 (serialized)", maxActiveA.Load())
	}
	if countA.Load() != 2 || countB.Load() != 1 {
		t.Fatalf("tick counts = (A=%d, B=%d), want (2, 1)", countA.Load(), countB.Load())
	}
}

func TestPlanKickSerializesSamePlanAcrossWorkspacesAndStops(t *testing.T) {
	rig := newPlanRig(t)
	rig.tmux.bindings["spare"] = planSlug
	k := newKickRecorder(t, rig)

	rig.do(t, http.MethodPost, statePath, `{"state":"Ready"}`)
	// First tick starts immediately; second workspace for the SAME plan is
	// serialized rather than running concurrently.
	k.waitStart(t)
	select {
	case ev := <-k.started:
		t.Fatalf("same plan started a second concurrent tick: %+v", ev)
	case <-time.After(40 * time.Millisecond):
	}

	// Stopping cancels the blocked tick and returns once it has exited.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rig.srv.StopPlanKicks(ctx)
	if ctx.Err() != nil {
		t.Fatal("kicks still running after the stop")
	}
	rig.do(t, http.MethodPost, statePath, `{"state":"Backlog"}`)
	select {
	case ev := <-k.started:
		t.Fatalf("a tick started for %+v after the stop", ev)
	case <-time.After(50 * time.Millisecond):
	}
}
