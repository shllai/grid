package autopilot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grid/internal/operator"
)

func TestSpawn_CanonicalPlanKeyUsesGitSafeWorktreeName(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "960a9fcf1722"}
	h.env.PlanKey = pk
	foo := newRepo(t, "foo")
	id := operator.AttemptID(pk, "SHL-22")
	wantWT := "plan-shllai_960a9fcf1722_shl-22"

	h.queue(operator.MergeModeMergeAuto, Entry{ID: id, Repo: foo.Dir, Task: "implement state.yaml", Plain: true})
	res := h.step()
	if !hasAction(res, ActSpawned, id) {
		t.Fatalf("expected spawned %s, got %+v", id, res)
	}
	if len(h.spawn.reqs) != 1 {
		t.Fatalf("reqs = %+v", h.spawn.reqs)
	}
	req := h.spawn.reqs[0]
	if req.WorktreeName != wantWT {
		t.Fatalf("WorktreeName = %q, want %s", req.WorktreeName, wantWT)
	}
	a := h.attempt(id)
	if a.Branch != wantWT || a.Pane == "" || a.Worktree == "" || a.BaseSHA == "" {
		t.Fatalf("attached attempt = %+v", a)
	}
	if bm := h.state().BranchMap[id]; bm.Branch != wantWT || bm.Workspace != h.env.Server {
		t.Fatalf("BranchMap[%s] = %+v", id, bm)
	}
}

func TestSpawn_CherryPickNeedsCodeFrom(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	foo.branch("dep-branch", "main", "dep.txt", "from upstream\n")
	foo.pushBranch("dep-branch")

	h.queue("", Entry{
		ID:            "child",
		Repo:          foo.Dir,
		Task:          "build on dep",
		Plain:         true,
		StackStrategy: StackStrategyCherryPick,
		NeedsCodeFrom: []string{"dep-branch"},
	})
	res := h.step()
	if !hasAction(res, ActCherryPicked, "child") || !hasAction(res, ActSpawned, "child") {
		t.Fatalf("actions = %+v, escalations = %+v", res.Actions, res.Escalations)
	}
	wt := h.attempt("child").Worktree
	data, err := os.ReadFile(filepath.Join(wt, "dep.txt"))
	if err != nil || string(data) != "from upstream\n" {
		t.Fatalf("dep.txt in worktree = %q, err=%v", data, err)
	}
}

func TestSpawn_StackedNeedsCodeFrom(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	foo.branch("stack-base", "main", "base.txt", "stacked\n")
	foo.pushBranch("stack-base")

	h.queue("", Entry{
		ID:            "top",
		Repo:          foo.Dir,
		Task:          "stack on base",
		Plain:         true,
		StackStrategy: StackStrategyStacked,
		NeedsCodeFrom: []string{"stack-base"},
	})
	res := h.step()
	if !hasAction(res, ActSpawned, "top") {
		t.Fatalf("res = %+v", res)
	}
	if got := h.spawn.reqs[0].BaseRef; got != "origin/stack-base" {
		t.Fatalf("BaseRef = %q, want origin/stack-base", got)
	}
}

func TestSpawn_DeliverableResultCompletionRequiresSustainedIdleOrExit(t *testing.T) {
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj-res"}
	h.env.PlanKey = pk
	h.clock = time.Date(2026, 12, 30, 5, 28, 36, 0, time.UTC)
	foo := newRepo(t, "foo")
	id := operator.AttemptID(pk, "SHL-9")
	h.queue("", Entry{
		ID:          id,
		Repo:        foo.Dir,
		Task:        "research findings",
		Plain:       true,
		Runner:      RunnerPlain,
		Deliverable: DeliverableResult,
	})
	h.step()
	pane := h.attempt(id).Pane

	// Active -> brief idle -> active must not stamp DoneAt.
	h.panes.panes[pane] = operator.PaneInfo{PaneID: pane, WindowID: "@11", AgentState: "active", AgentStateEpoch: h.clock.Unix()}
	if res := h.step(); hasAction(res, ActDone, id) || h.attempt(id).IsDone() {
		t.Fatalf("active pane should not complete: res=%+v attempt=%+v", res, h.attempt(id))
	}

	// Single un-timestamped idle sample must not complete.
	h.panes.panes[pane] = operator.PaneInfo{PaneID: pane, WindowID: "@11", AgentState: "idle"}
	if res := h.step(); hasAction(res, ActDone, id) || h.attempt(id).IsDone() {
		t.Fatalf("un-timestamped idle must not complete: res=%+v attempt=%+v", res, h.attempt(id))
	}

	// Brief timestamped idle (< operator.IdleFloor) must not complete.
	idleAt := h.clock
	h.panes.panes[pane] = operator.PaneInfo{PaneID: pane, WindowID: "@11", AgentState: "idle", AgentStateEpoch: idleAt.Unix()}
	h.clock = idleAt.Add(operator.IdleFloor - time.Second)
	if res := h.step(); hasAction(res, ActDone, id) || h.attempt(id).IsDone() || len(res.Escalations) != 0 {
		t.Fatalf("brief idle should not complete or escalate: res=%+v attempt=%+v", res, h.attempt(id))
	}

	// Returning to active leaves the attempt unfinished with no respawn/duplicate spawn.
	h.panes.panes[pane] = operator.PaneInfo{PaneID: pane, WindowID: "@11", AgentState: "active", AgentStateEpoch: h.clock.Unix()}
	if res := h.step(); hasAction(res, ActDone, id) || h.attempt(id).IsDone() || h.spawn.n != 1 {
		t.Fatalf("resumed active worker should stay running: res=%+v attempt=%+v spawns=%d", res, h.attempt(id), h.spawn.n)
	}

	// Sustained idle (>= operator.IdleFloor) with an active sibling pane in the same window must not complete.
	idleAt = h.clock
	h.panes.panes[pane] = operator.PaneInfo{PaneID: pane, WindowID: "@11", AgentState: "idle", AgentStateEpoch: idleAt.Unix()}
	h.panes.panes["%sibling"] = operator.PaneInfo{PaneID: "%sibling", WindowID: "@11", AgentState: "active", AgentStateEpoch: idleAt.Unix()}
	h.clock = idleAt.Add(operator.IdleFloor)
	if res := h.step(); hasAction(res, ActDone, id) || h.attempt(id).IsDone() {
		t.Fatalf("idle pane with active sibling must not complete: res=%+v attempt=%+v", res, h.attempt(id))
	}

	// Once the sibling stops and idle >= operator.IdleFloor, completion is recorded.
	delete(h.panes.panes, "%sibling")
	res := h.step()
	if !hasAction(res, ActDone, id) || !h.attempt(id).IsDone() || h.attempt(id).PR != nil {
		t.Fatalf("sustained idle completion = %+v, attempt=%+v", res, h.attempt(id))
	}
}

func TestSpawn_ConfidenceGateRefusesLowScore(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	if err := os.MkdirAll(filepath.Join(foo.Dir, "fab", "changes", "260101-low-folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(foo.Dir, "fab", "changes", "260101-low-folder", ".status.yaml"), "confidence:\n  score: 2.5\n")
	h.queue("", Entry{ID: "low", Repo: foo.Dir, Change: "low"})
	res := h.step()
	if !hasEscalation(res, "below confidence gate") || h.attempt("low").Pane != "" {
		t.Fatalf("expected confidence gate refusal, got %+v", res)
	}
}

func TestSpawn_PauseResumeStopRemove(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	h.queue("", Entry{ID: "a", Repo: foo.Dir, Task: "a", Paused: true}, Entry{ID: "b", Repo: foo.Dir, Task: "b"})

	// a is paused, b spawns.
	res := h.step()
	if hasAction(res, ActSpawned, "a") || !hasAction(res, ActSpawned, "b") {
		t.Fatalf("res = %+v", res)
	}

	// Resume a -> spawns.
	res, err := Resume(context.Background(), h.env, "a")
	if err != nil || !hasAction(res, ActResumed, "a") || !hasAction(res, ActSpawned, "a") {
		t.Fatalf("Resume = %+v, %v", res, err)
	}

	// Queue c, Stop -> pauses c.
	h.queue("", Entry{ID: "c", Repo: foo.Dir, Task: "c"})
	res, err = Stop(context.Background(), h.env)
	if err != nil || !hasAction(res, ActPaused, "c") || !h.attempt("c").Paused {
		t.Fatalf("Stop = %+v, %v", res, err)
	}

	// Remove c -> removed cleanly.
	res, err = Remove(context.Background(), h.env, "c")
	if err != nil || !hasAction(res, ActRemoved, "c") || h.has("c") {
		t.Fatalf("Remove = %+v, %v", res, err)
	}
}

func TestSpawn_ExternalWriteBetweenLoadAndWriteAborts(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	h.queue("", Entry{ID: "a", Repo: foo.Dir, Task: "a"})

	// Mutate attempt concurrently during spawn.
	h.spawn.failWith = errors.New("not reached")
	h.spawn.failWith = nil
	e := newEngine(h.env)
	_, d := h.decideFor("a")
	if err := e.patch("a", func(a *operator.Attempt) { a.Repo = "/other" }); err != nil {
		t.Fatal(err)
	}
	_ = e.spawn(context.Background(), d)
	if len(h.spawn.reqs) != 0 || !hasEscalation(e.res, "changed externally") {
		t.Fatalf("expected external-change skip, got reqs=%d res=%+v", len(h.spawn.reqs), e.res)
	}
}

func TestSpawn_WtInitFailureRecordsFailedWorktree(t *testing.T) {
	h := newHarness(t)
	foo := newRepo(t, "foo")
	h.queue("", Entry{ID: "a", Repo: foo.Dir, Task: "a"})
	h.spawn.initFails = true
	res := h.step()
	if !hasEscalation(res, "wt init failed") || h.attempt("a").FailedWorktree == "" {
		t.Fatalf("expected FailedWorktree recorded, got %+v, attempt=%+v", res, h.attempt("a"))
	}
	if !strings.Contains(res.Escalations[0].Reason, "wt delete") {
		t.Errorf("escalation = %q", res.Escalations[0].Reason)
	}
}
