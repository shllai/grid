package planmachine

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const wtDeleteTimeout = 15 * time.Second

// RetryWorktreeMode selects how retry handles a retained worker worktree.
type RetryWorktreeMode string

const (
	RetryWorktreeResume RetryWorktreeMode = "resume"
	RetryWorktreeFresh  RetryWorktreeMode = "fresh"
)

// ParseRetryWorktreeMode parses a RetryWorktreeMode wire value (empty defaults
// to resume for backwards compatibility).
func ParseRetryWorktreeMode(raw string) (RetryWorktreeMode, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return RetryWorktreeResume, nil
	}
	switch RetryWorktreeMode(trimmed) {
	case RetryWorktreeResume:
		return RetryWorktreeResume, nil
	case RetryWorktreeFresh:
		return RetryWorktreeFresh, nil
	default:
		return "", fmt.Errorf("invalid worktree_mode %q (valid: resume, fresh)", raw)
	}
}

// PlanWorktreeView describes a worker worktree's on-disk retention, dirty/
// untracked/unpushed state, and whether Safe cleanup is permitted.
type PlanWorktreeView struct {
	Path                 string   `json:"path,omitempty"`
	Name                 string   `json:"name,omitempty"`
	Branch               string   `json:"branch,omitempty"`
	Exists               bool     `json:"exists"`
	Retained             bool     `json:"retained"`
	LiveWorker           bool     `json:"live_worker"`
	Dirty                bool     `json:"dirty"`
	ModifiedCount        int      `json:"modified_count"`
	UntrackedCount       int      `json:"untracked_count"`
	UnpushedCommits      int      `json:"unpushed_commits"`
	HasUpstream          bool     `json:"has_upstream"`
	SampleDirtyFiles     []string `json:"sample_dirty_files,omitempty"`
	CanSafeCleanup       bool     `json:"can_safe_cleanup"`
	CleanupBlockedReason string   `json:"cleanup_blocked_reason,omitempty"`
	Error                string   `json:"error,omitempty"`
}

// WorktreeProtectedError indicates Safe cleanup or Fresh worktree retry was
// refused because the worktree has uncommitted edits, untracked files,
// unpushed commits, unreadable git state, or an active occupying pane.
type WorktreeProtectedError struct {
	Worktree PlanWorktreeView `json:"worktree"`
	Message  string           `json:"message"`
}

func (e *WorktreeProtectedError) Error() string { return e.Message }

// WorktreeCleanupEnv configures SafeCleanupWorktree.
type WorktreeCleanupEnv struct {
	RepoPath        string
	WorktreePath    string
	WorktreeName    string
	Branch          string
	LiveWorker      bool
	InspectWorktree func(ctx context.Context, path string) RetargetWorktreeStatus
	WtDelete        func(ctx context.Context, repoPath, wtName string) error
}

// SafeCleanupResult describes the outcome of SafeCleanupWorktree.
type SafeCleanupResult struct {
	Removed  bool             `json:"removed"`
	Path     string           `json:"path,omitempty"`
	Name     string           `json:"name,omitempty"`
	Branch   string           `json:"branch,omitempty"`
	Worktree PlanWorktreeView `json:"worktree"`
}

// BuildWorktreeView inspects path using DefaultInspectWorktree (or inspectFn)
// and computes CanSafeCleanup and CleanupBlockedReason fail-closed.
func BuildWorktreeView(
	ctx context.Context,
	path string,
	branch string,
	liveWorker bool,
	inspectFn func(context.Context, string) RetargetWorktreeStatus,
) PlanWorktreeView {
	trimmedPath := strings.TrimSpace(path)
	if inspectFn == nil {
		inspectFn = DefaultInspectWorktree
	}
	st := inspectFn(ctx, trimmedPath)
	resolvedPath := cmp.Or(strings.TrimSpace(st.Path), trimmedPath)
	name := ""
	if resolvedPath != "" {
		name = filepath.Base(resolvedPath)
	}
	errMsg := RedactRepoCredentials(strings.TrimSpace(st.Error))

	view := PlanWorktreeView{
		Path:             resolvedPath,
		Name:             name,
		Branch:           cmp.Or(strings.TrimSpace(st.Branch), strings.TrimSpace(branch)),
		Exists:           st.Exists,
		Retained:         st.Exists && !liveWorker,
		LiveWorker:       liveWorker,
		Dirty:            st.Dirty,
		ModifiedCount:    st.ModifiedCount,
		UntrackedCount:   st.UntrackedCount,
		UnpushedCommits:  st.UnpushedCommits,
		HasUpstream:      st.HasUpstream,
		SampleDirtyFiles: append([]string(nil), st.SampleDirtyFiles...),
		Error:            errMsg,
	}

	if !view.Exists {
		return view
	}

	switch {
	case view.LiveWorker:
		view.CleanupBlockedReason = "Live worker or terminal tab occupies this worktree"
	case view.Error != "":
		view.CleanupBlockedReason = "Cannot verify worktree cleanliness: " + view.Error
	case view.ModifiedCount > 0 || view.UntrackedCount > 0 || view.UnpushedCommits > 0 || view.Dirty:
		view.CleanupBlockedReason = formatWorktreeProtectedReason(view)
	default:
		view.CanSafeCleanup = true
	}
	return view
}

// SafeCleanupWorktree verifies the worktree is clean and unoccupied, refusing
// protected worktrees with *WorktreeProtectedError, and deletes clean
// worktrees via bounded `wt delete --non-interactive` (Constitution I, III).
func SafeCleanupWorktree(ctx context.Context, env WorktreeCleanupEnv) (SafeCleanupResult, error) {
	view := BuildWorktreeView(ctx, env.WorktreePath, env.Branch, env.LiveWorker, env.InspectWorktree)
	if !view.Exists {
		return SafeCleanupResult{
			Removed:  false,
			Path:     view.Path,
			Name:     cmp.Or(strings.TrimSpace(env.WorktreeName), view.Name),
			Branch:   view.Branch,
			Worktree: view,
		}, nil
	}
	if !view.CanSafeCleanup {
		reason := cmp.Or(view.CleanupBlockedReason, "worktree is protected")
		return SafeCleanupResult{
			Removed:  false,
			Path:     view.Path,
			Name:     cmp.Or(strings.TrimSpace(env.WorktreeName), view.Name),
			Branch:   view.Branch,
			Worktree: view,
		}, &WorktreeProtectedError{Worktree: view, Message: reason}
	}

	wtName := cmp.Or(strings.TrimSpace(env.WorktreeName), view.Name)
	repoDir := strings.TrimSpace(env.RepoPath)
	if repoDir == "" && view.Path != "" {
		repoDir = filepath.Dir(view.Path)
	}
	deleteFn := env.WtDelete
	if deleteFn == nil {
		deleteFn = defaultWtDelete
	}
	if err := deleteFn(ctx, repoDir, wtName); err != nil {
		return SafeCleanupResult{
			Removed:  false,
			Path:     view.Path,
			Name:     wtName,
			Branch:   view.Branch,
			Worktree: view,
		}, err
	}

	after := PlanWorktreeView{
		Path:   view.Path,
		Name:   wtName,
		Branch: view.Branch,
		Exists: false,
	}
	return SafeCleanupResult{
		Removed:  true,
		Path:     view.Path,
		Name:     wtName,
		Branch:   view.Branch,
		Worktree: after,
	}, nil
}

func defaultWtDelete(ctx context.Context, repoDir, wtName string) error {
	if strings.TrimSpace(wtName) == "" {
		return fmt.Errorf("wt delete: worktree name is required")
	}
	cctx, cancel := context.WithTimeout(ctx, wtDeleteTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "wt", "delete", "--non-interactive", wtName)
	if strings.TrimSpace(repoDir) != "" {
		cmd.Dir = repoDir
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("wt delete --non-interactive %s: %s", wtName, RedactRepoCredentials(msg))
	}
	return nil
}

func formatWorktreeProtectedReason(v PlanWorktreeView) string {
	var parts []string
	if v.ModifiedCount > 0 {
		parts = append(parts, pluralCount(v.ModifiedCount, "modified file"))
	}
	if v.UntrackedCount > 0 {
		parts = append(parts, pluralCount(v.UntrackedCount, "untracked file"))
	}
	if v.UnpushedCommits > 0 {
		parts = append(parts, pluralCount(v.UnpushedCommits, "unpushed commit"))
	}
	if len(parts) == 0 && v.Dirty {
		parts = append(parts, "uncommitted changes")
	}
	return "Protected: " + strings.Join(parts, ", ")
}

func pluralCount(n int, singular string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %ss", n, singular)
}
