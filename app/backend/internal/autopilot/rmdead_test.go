package autopilot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/operator"
)

func queuedPlanAttempt(t *testing.T) (*harness, string, string) {
	t.Helper()
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj1"}
	h.env.PlanKey = pk
	repo := newRepo(t, "app").Dir
	id := operator.AttemptID(pk, "SHL-1")
	h.queue(operator.MergeModeCherryPickLadder, Entry{ID: id, Repo: repo, Task: "do it", Plain: true})
	h.step()
	if len(h.spawn.reqs) != 1 {
		t.Fatalf("item not spawned: %+v", h.spawn.reqs)
	}
	return h, repo, id
}

func TestRemoveDead(t *testing.T) {
	ctx := context.Background()
	t.Run("dead pane", func(t *testing.T) {
		h, _, id := queuedPlanAttempt(t)
		h.panes.panes = map[string]operator.PaneInfo{}
		recorded := h.attempt(id)
		if recorded.Worktree == "" {
			t.Fatalf("no worktree recorded: %+v", recorded)
		}
		if err := CheckDead(ctx, h.env, id); err != nil || !h.has(id) {
			t.Fatalf("check changed state or refused: %v", err)
		}
		want := Leftover{Worktree: recorded.Worktree, Branch: "plan-shllai_proj1_shl-1"}
		left, err := RemoveDead(ctx, h.env, id)
		if err != nil {
			t.Fatal(err)
		}
		if left != want {
			t.Fatalf("leftover = %+v, want %+v", left, want)
		}
		if h.has(id) {
			t.Fatal("attempt kept")
		}
	})
	t.Run("live pane", func(t *testing.T) {
		h, _, id := queuedPlanAttempt(t)
		h.livePanes()
		if _, err := RemoveDead(ctx, h.env, id); err == nil || !h.has(id) {
			t.Fatalf("live attempt was dropped: %v", err)
		}
		if _, err := Remove(ctx, h.env, id); err == nil {
			t.Fatal("rm must keep refusing a spawned attempt")
		}
	})
	t.Run("unreadable panes", func(t *testing.T) {
		h, _, id := queuedPlanAttempt(t)
		h.env.Panes = faultPanes{Panes: h.panes, snapshotErr: errors.New("tmux hung")}
		if _, err := RemoveDead(ctx, h.env, id); err == nil || !h.has(id) {
			t.Fatalf("unreadable attempt was dropped: %v", err)
		}
	})
	t.Run("interrupted spawn returns StuckError naming safe worktree name", func(t *testing.T) {
		h, _, id := queuedPlanAttempt(t)
		if err := newEngine(h.env).patch(id, func(a *operator.Attempt) {
			a.Pane = ""
			a.Spawning = "2026-12-26T00:00:00Z"
		}); err != nil {
			t.Fatal(err)
		}
		var stuck *StuckError
		if err := CheckDead(ctx, h.env, id); !errors.As(err, &stuck) || !strings.Contains(err.Error(), "wt delete plan-shllai_proj1_shl-1") {
			t.Fatalf("check = %v, want StuckError naming plan-shllai_proj1_shl-1", err)
		}
		if _, err := RemoveDead(ctx, h.env, id); !errors.As(err, &stuck) || !h.has(id) {
			t.Fatalf("interrupted spawn dropped: %v", err)
		}
		if _, err := Remove(ctx, h.env, id); err != nil || h.has(id) {
			t.Fatalf("human could not remove it: %v", err)
		}
	})
	t.Run("finished", func(t *testing.T) {
		h, _, id := queuedPlanAttempt(t)
		h.setDone(id)
		h.panes.panes = map[string]operator.PaneInfo{}
		if _, err := RemoveDead(ctx, h.env, id); err == nil || !h.has(id) {
			t.Fatalf("finished attempt dropped: %v", err)
		}
	})
}

func TestRemoveRetryable(t *testing.T) {
	ctx := context.Background()
	h, _, id := queuedPlanAttempt(t)
	h.setDone(id)
	h.panes.panes = map[string]operator.PaneInfo{}

	if _, err := RemoveDead(ctx, h.env, id); err == nil || !h.has(id) {
		t.Fatalf("RemoveDead must refuse finished attempt: %v", err)
	}
	if err := CheckRetryable(ctx, h.env, id); err != nil || !h.has(id) {
		t.Fatalf("CheckRetryable = %v", err)
	}
	recorded := h.attempt(id)
	want := Leftover{Worktree: recorded.Worktree, Branch: "plan-shllai_proj1_shl-1"}
	left, err := RemoveRetryable(ctx, h.env, id)
	if err != nil {
		t.Fatal(err)
	}
	if left != want || h.has(id) {
		t.Fatalf("leftover=%+v want=%+v has=%v", left, want, h.has(id))
	}
}

func TestRequeueReusesOnlyTheRecordedLeftover(t *testing.T) {
	repo := newRepo(t, "app").Dir
	pk := operator.PlanKey{Org: "shllai", Project: "proj1"}
	wtName := operator.PlanWorktreeName(pk, "SHL-1")
	wtPath := filepath.Join(t.TempDir(), wtName)
	runGit(t, repo, "worktree", "add", "-b", wtName, wtPath)

	h := newHarness(t)
	h.env.PlanKey = pk
	id := operator.AttemptID(pk, "SHL-1")
	h.queue(operator.MergeModeCherryPickLadder, Entry{
		ID: id, Repo: repo, Task: "do it", Plain: true,
		Leftover: Leftover{Worktree: wtPath, Branch: wtName},
	})
	h.step()
	if len(h.spawn.reqs) != 1 || realPath(h.spawn.reqs[0].ExistingWorktree) != realPath(wtPath) || h.spawn.reqs[0].Prepare != nil {
		t.Fatalf("req = %+v, want reused worktree %s", h.spawn.reqs, wtPath)
	}
}

func TestLaunchAndRetryErrorSeparationAndClearOnDone(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pk := operator.PlanKey{Org: "shllai", Project: "proj1"}
	h.env.PlanKey = pk
	id := operator.AttemptID(pk, "SHL-2")

	// 1. Recording a preflight launch failure on a fresh item creates a paused Attempt.
	if err := RecordLaunchError(ctx, h.env, id, "/tmp/repo", "main", operator.AttemptError{
		Code:       "worktree_init_fab_mismatch",
		Phase:      operator.LaunchErrorPhasePreflight,
		Message:    "init failed",
		AttemptSeq: 1,
	}); err != nil {
		t.Fatalf("RecordLaunchError: %v", err)
	}
	a := h.attempt(id)
	if a.LaunchError == nil || a.LaunchError.Code != "worktree_init_fab_mismatch" || a.LaunchError.Phase != LaunchErrorPhasePreflight {
		t.Fatalf("LaunchError = %+v", a.LaunchError)
	}

	// 2. Subsequent RecordLaunchError must not overwrite original LaunchError.
	if err := RecordLaunchError(ctx, h.env, id, "/tmp/repo", "main", operator.AttemptError{
		Code:    "other",
		Phase:   operator.LaunchErrorPhaseSpawn,
		Message: "should not overwrite",
	}); err != nil {
		t.Fatalf("second RecordLaunchError: %v", err)
	}
	if got := h.attempt(id).LaunchError.Code; got != "worktree_init_fab_mismatch" {
		t.Fatalf("LaunchError overwritten: got %q", got)
	}

	// 3. RecordRetryError writes ONLY RetryError while preserving LaunchError verbatim.
	if err := RecordRetryError(ctx, h.env, id, operator.AttemptError{
		Code:      "worktree_protected",
		Phase:     operator.LaunchErrorPhaseRetry,
		Message:   "1 modified file",
		RetryMode: "fresh",
	}); err != nil {
		t.Fatalf("RecordRetryError: %v", err)
	}
	a = h.attempt(id)
	if a.LaunchError == nil || a.LaunchError.Code != "worktree_init_fab_mismatch" {
		t.Fatalf("LaunchError lost after RecordRetryError: %+v", a.LaunchError)
	}
	if a.RetryError == nil || a.RetryError.Code != "worktree_protected" || a.RetryError.RetryMode != "fresh" {
		t.Fatalf("RetryError = %+v", a.RetryError)
	}

	// 4. Clearing worktree pointers preserves both error records.
	if err := ClearAttemptWorktreePointers(ctx, h.env, id); err != nil {
		t.Fatalf("ClearAttemptWorktreePointers: %v", err)
	}
	a = h.attempt(id)
	if a.LaunchError == nil || a.RetryError == nil {
		t.Fatalf("ClearAttemptWorktreePointers erased errors: launch=%+v retry=%+v", a.LaunchError, a.RetryError)
	}
}
