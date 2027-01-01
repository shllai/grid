package planmachine

import (
	"context"
	"errors"
	"testing"
)

func TestParseRetryWorktreeMode(t *testing.T) {
	if got, err := ParseRetryWorktreeMode(""); err != nil || got != RetryWorktreeResume {
		t.Fatalf("empty = (%q, %v), want resume", got, err)
	}
	if got, err := ParseRetryWorktreeMode(" RESUME "); err != nil || got != RetryWorktreeResume {
		t.Fatalf("resume = (%q, %v)", got, err)
	}
	if got, err := ParseRetryWorktreeMode("fresh"); err != nil || got != RetryWorktreeFresh {
		t.Fatalf("fresh = (%q, %v)", got, err)
	}
	if _, err := ParseRetryWorktreeMode("nuke"); err == nil {
		t.Fatal("expected error for invalid worktree_mode")
	}
}

func TestBuildWorktreeViewAndSafeCleanup(t *testing.T) {
	ctx := context.Background()

	t.Run("clean unoccupied worktree allows safe cleanup and invokes WtDelete", func(t *testing.T) {
		deleted := ""
		res, err := SafeCleanupWorktree(ctx, WorktreeCleanupEnv{
			RepoPath:     "/src/grid",
			WorktreePath: "/src/grid.worktrees/plan-shl-1",
			Branch:       "plan-shl-1",
			LiveWorker:   false,
			InspectWorktree: func(context.Context, string) RetargetWorktreeStatus {
				return RetargetWorktreeStatus{Path: "/src/grid.worktrees/plan-shl-1", Exists: true, Branch: "plan-shl-1"}
			},
			WtDelete: func(_ context.Context, repo, name string) error {
				deleted = repo + ":" + name
				return nil
			},
		})
		if err != nil {
			t.Fatalf("SafeCleanupWorktree: %v", err)
		}
		if !res.Removed || deleted != "/src/grid:plan-shl-1" || res.Worktree.Exists {
			t.Fatalf("unexpected cleanup result: %+v deleted=%q", res, deleted)
		}
	})

	t.Run("protected on modified, untracked, unpushed, live worker, or inspect error", func(t *testing.T) {
		cases := []struct {
			name       string
			live       bool
			status     RetargetWorktreeStatus
			wantReason string
		}{
			{
				name:       "modified",
				status:     RetargetWorktreeStatus{Exists: true, Dirty: true, ModifiedCount: 1, SampleDirtyFiles: []string{"M foo.go"}},
				wantReason: "1 modified file",
			},
			{
				name:       "untracked",
				status:     RetargetWorktreeStatus{Exists: true, Dirty: true, UntrackedCount: 2, SampleDirtyFiles: []string{"?? bar.txt"}},
				wantReason: "2 untracked files",
			},
			{
				name:       "unpushed",
				status:     RetargetWorktreeStatus{Exists: true, UnpushedCommits: 3},
				wantReason: "3 unpushed commits",
			},
			{
				name:       "live worker",
				live:       true,
				status:     RetargetWorktreeStatus{Exists: true},
				wantReason: "Live worker",
			},
			{
				name:       "inspect error",
				status:     RetargetWorktreeStatus{Exists: true, Error: "git status failed"},
				wantReason: "Cannot verify",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				calledDelete := false
				_, err := SafeCleanupWorktree(ctx, WorktreeCleanupEnv{
					RepoPath:        "/src/grid",
					WorktreePath:    "/src/grid.worktrees/plan-shl-1",
					LiveWorker:      tc.live,
					InspectWorktree: func(context.Context, string) RetargetWorktreeStatus { return tc.status },
					WtDelete: func(context.Context, string, string) error {
						calledDelete = true
						return nil
					},
				})
				var prot *WorktreeProtectedError
				if !errors.As(err, &prot) {
					t.Fatalf("expected *WorktreeProtectedError, got %T: %v", err, err)
				}
				if calledDelete {
					t.Fatal("WtDelete must NEVER be called for protected worktree")
				}
				if prot.Worktree.CanSafeCleanup {
					t.Fatal("CanSafeCleanup must be false")
				}
			})
		}
	})
}
