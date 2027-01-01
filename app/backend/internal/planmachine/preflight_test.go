package planmachine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
)

func TestParsePreflightEnums(t *testing.T) {
	for _, st := range []PreflightStatus{PreflightOK, PreflightWarning, PreflightError} {
		got, err := ParsePreflightStatus(string(st))
		if err != nil || got != st {
			t.Errorf("ParsePreflightStatus(%q) = (%q, %v)", st, got, err)
		}
	}
	if _, err := ParsePreflightStatus("bogus"); err == nil {
		t.Error("expected error for unknown PreflightStatus")
	}

	for _, src := range []WorktreeInitSource{WorktreeInitNone, WorktreeInitRepoEnvrc, WorktreeInitHostEnv} {
		got, err := ParseWorktreeInitSource(string(src))
		if err != nil || got != src {
			t.Errorf("ParseWorktreeInitSource(%q) = (%q, %v)", src, got, err)
		}
	}
	if _, err := ParseWorktreeInitSource("bogus"); err == nil {
		t.Error("expected error for unknown WorktreeInitSource")
	}
}

func TestParseWorktreeInitScriptFromEnvrcAndFabDetection(t *testing.T) {
	cases := []struct {
		name      string
		envrc     string
		wantVal   string
		wantFound bool
		wantFab   bool
	}{
		{
			name:      "exported double quoted",
			envrc:     "# comment\nexport WORKTREE_INIT_SCRIPT=\"fab sync\"\n",
			wantVal:   "fab sync",
			wantFound: true,
			wantFab:   true,
		},
		{
			name:      "unexported single quoted",
			envrc:     "WORKTREE_INIT_SCRIPT='cd app && fab sync'\n",
			wantVal:   "cd app && fab sync",
			wantFound: true,
			wantFab:   true,
		},
		{
			name:      "unquoted with trailing comment",
			envrc:     "export WORKTREE_INIT_SCRIPT=pnpm-init # setup\n",
			wantVal:   "pnpm-init",
			wantFound: true,
			wantFab:   false,
		},
		{
			name:      "unset clears prior assignment",
			envrc:     "export WORKTREE_INIT_SCRIPT=\"fab sync\"\nunset WORKTREE_INIT_SCRIPT\n",
			wantVal:   "",
			wantFound: false,
			wantFab:   false,
		},
		{
			name:      "commented out ignored",
			envrc:     "# export WORKTREE_INIT_SCRIPT=\"fab sync\"\n",
			wantVal:   "",
			wantFound: false,
			wantFab:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found := ParseWorktreeInitScriptFromEnvrc(tc.envrc)
			if found != tc.wantFound || got != tc.wantVal {
				t.Fatalf("ParseWorktreeInitScriptFromEnvrc = (%q, %v), want (%q, %v)", got, found, tc.wantVal, tc.wantFound)
			}
			if ScriptInvokesFab(got) != tc.wantFab {
				t.Fatalf("ScriptInvokesFab(%q) = %v, want %v", got, ScriptInvokesFab(got), tc.wantFab)
			}
		})
	}
}

func TestEvaluateLaunchPreflight_SHL134Scenarios(t *testing.T) {
	ctx := context.Background()
	g := &linear.PlanGraph{
		Project: linear.Project{
			ID:     "p1",
			SlugID: "proj1",
			Policy: linear.ProjectPolicy{
				Authority:  linear.AuthorityBuild,
				MergeMode:  linear.MergeModeMergeAuto,
				BaseBranch: "main",
			},
		},
	}

	t.Run("non-fab repo with .envrc fab sync fails preflight", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(repoDir, ".envrc"), []byte("export WORKTREE_INIT_SCRIPT=\"fab sync\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		iss := linear.Issue{ID: "i1", Identifier: "SHL-134", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady}
		env := Env{
			ResolveRepo: func(context.Context, string, string) (string, error) { return repoDir, nil },
			LookupEnv:   func(string) (string, bool) { return "", false },
		}
		pf := EvaluateLaunchPreflight(ctx, g, iss, env)
		if pf.Status != PreflightError || pf.Code != "worktree_init_fab_mismatch" {
			t.Fatalf("preflight = %+v, want error worktree_init_fab_mismatch", pf)
		}
		if pf.WorktreeInitSource != WorktreeInitRepoEnvrc || pf.WorktreeInitScript != "fab sync" || pf.HasFab {
			t.Fatalf("unexpected preflight metadata: %+v", pf)
		}
	})

	t.Run("non-fab repo with leaked host env WORKTREE_INIT_SCRIPT warns and flags sanitized", func(t *testing.T) {
		repoDir := t.TempDir()
		iss := linear.Issue{ID: "i2", Identifier: "SHL-135", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady}
		env := Env{
			ResolveRepo: func(context.Context, string, string) (string, error) { return repoDir, nil },
			LookupEnv: func(k string) (string, bool) {
				if k == "WORKTREE_INIT_SCRIPT" {
					return "fab sync", true
				}
				return "", false
			},
		}
		pf := EvaluateLaunchPreflight(ctx, g, iss, env)
		if pf.Status != PreflightWarning || pf.Code != "host_env_worktree_init_leaked" || !pf.HostEnvSanitized {
			t.Fatalf("preflight = %+v, want warning host_env_worktree_init_leaked + HostEnvSanitized", pf)
		}
		if pf.WorktreeInitSource != WorktreeInitHostEnv {
			t.Fatalf("WorktreeInitSource = %q, want host_env", pf.WorktreeInitSource)
		}
	})

	t.Run("fab repo with .envrc fab sync is ok", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, "fab"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, ".envrc"), []byte("export WORKTREE_INIT_SCRIPT=\"fab sync\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		iss := linear.Issue{ID: "i3", Identifier: "SHL-136", ExecutionMode: linear.ExecutionModeFab, CanonicalState: linear.StateReady}
		env := Env{
			ResolveRepo: func(context.Context, string, string) (string, error) { return repoDir, nil },
			LookupEnv:   func(string) (string, bool) { return "", false },
		}
		pf := EvaluateLaunchPreflight(ctx, g, iss, env)
		if pf.Status != PreflightOK || !pf.HasFab || pf.WorktreeInitSource != WorktreeInitRepoEnvrc {
			t.Fatalf("preflight = %+v, want ok", pf)
		}
	})
}

func TestTick_PreflightMismatchBlocksBeforeEnqueueAndRecordsLaunchError(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, ".envrc"), []byte("export WORKTREE_INIT_SCRIPT=\"fab sync\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fl := newFakeLinear(
		linear.ProjectPolicy{Authority: linear.AuthorityBuild, MergeMode: linear.MergeModeMergeAuto, BaseBranch: "main"},
		linear.Issue{ID: "i1", Identifier: "SHL-134", Title: "Non-fab task", ExecutionMode: linear.ExecutionModeCode, CanonicalState: linear.StateReady},
	)
	var enqueued []autopilot.Entry
	var recordedErrs []operator.AttemptError
	env := Env{
		Linear:      fl,
		PlanKey:     testPlanKey,
		Workspace:   "host_1",
		ResolveRepo: func(context.Context, string, string) (string, error) { return repoDir, nil },
		LookupEnv:   func(string) (string, bool) { return "", false },
		Enqueue: func(_ context.Context, entries []autopilot.Entry, _ string) error {
			enqueued = append(enqueued, entries...)
			return nil
		},
		RecordLaunchError: func(_ context.Context, _, _, _ string, err operator.AttemptError) {
			recordedErrs = append(recordedErrs, err)
		},
	}

	res, err := Tick(context.Background(), env, "abc123def456", TickOptions{})
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if len(enqueued) != 0 {
		t.Fatalf("expected 0 enqueues when preflight fails, got %+v", enqueued)
	}
	if len(recordedErrs) != 1 || recordedErrs[0].Phase != operator.LaunchErrorPhasePreflight || recordedErrs[0].Code != "worktree_init_fab_mismatch" {
		t.Fatalf("recorded LaunchErrors = %+v", recordedErrs)
	}
	if alertKind, cm := linear.ActiveAlert(fl.graph.Issues[0].Comments); alertKind != linear.AlertEscalated || cm == nil || !strings.Contains(cm.Body, "worktree_init_fab_mismatch") {
		t.Fatalf("expected escalation comment with worktree_init_fab_mismatch, got kind=%q comment=%+v (actions=%+v)", alertKind, cm, res.Actions)
	}
}
