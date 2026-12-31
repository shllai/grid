package autopilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
)

// Reconcile runs spawning/committed-op reconciliation against state.db and git
// worktrees without advancing or spawning any new queue items. Callers (such as
// plan retry handlers) invoke this before inspecting or dropping an attempt.
func Reconcile(ctx context.Context, env Env) (*StepResult, error) {
	return passLocked(env, func() (*StepResult, error) {
		e := newEngine(env)
		st, f, err := e.observe(ctx)
		if err != nil {
			return e.res, err
		}
		if !e.env.DryRun && e.env.GridService != nil {
			e.reconcileSpawning(ctx, st, f)
		}
		return e.res, nil
	})
}

// reconcileSpawning reconciles attempts interrupted mid-dispatch (Spawning != ""
// && Pane == "") against schema v3 state.db and git worktrees before Q1-Q5 decide runs.
// Returns true if any attempt in state.yaml was updated.
func (e *engine) reconcileSpawning(ctx context.Context, st *operator.State, f *facts) bool {
	svc := e.env.GridService
	if svc == nil || svc.Store() == nil || st == nil {
		return false
	}
	var targets []operator.Attempt
	for _, a := range st.Attempts {
		if !e.ownsAttempt(a) || a.Spawning == "" || a.Pane != "" || a.Paused || a.Skipped || a.IsDone() {
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		return false
	}

	wsDoc, err := svc.Store().ReadWorkspace(ctx)
	if err != nil {
		// Unreadable or incompatible store: leave Spawning intact for Q3 fail-closed.
		return false
	}

	changedAny := false
	for _, a := range targets {
		if e.reconcileOneSpawning(ctx, svc, wsDoc, f, a) {
			changedAny = true
		}
	}
	return changedAny
}

func (e *engine) reconcileOneSpawning(
	ctx context.Context,
	svc *gridpages.Service,
	wsDoc gridv2.WorkspaceDoc,
	f *facts,
	a operator.Attempt,
) bool {
	// Case A1: Look up durable DispatchOpID receipt in state.db's idempotency table.
	if a.DispatchOpID != "" {
		entry, err := svc.Store().LookupCommittedOp(ctx, a.DispatchOpID)
		if err != nil {
			return false
		}
		if entry.Status == gridv2.OpStatusCommitted {
			tabID, wtPath, branch := decodeCommittedTabReceipt(entry.Result)
			if tabID == "" {
				return false
			}
			return e.resumeCommittedTab(ctx, svc, wsDoc, f, a, tabID, wtPath, branch)
		}
	}

	// Case A2: Fallback match on committed operator Tab in state.db when DispatchOpID
	// is absent or did not record a receipt.
	matches := findMatchingOperatorTabs(wsDoc, a)
	if len(matches) > 1 {
		// Ambiguous multiple Tabs: leave Spawning intact for fail-closed Q3 escalation.
		return false
	}
	if len(matches) == 1 {
		tab := matches[0]
		wtPath, branch := tabWorktreeAndBranch(ctx, e, tab)
		return e.resumeCommittedTab(ctx, svc, wsDoc, f, a, tab.ID, wtPath, branch)
	}

	// Case B: No committed Tab exists in state.db. Probe candidate git worktree paths.
	candidates := spawningWorktreeCandidates(a)
	for _, cand := range candidates {
		info, statErr := os.Stat(cand)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			return false
		}
		if !info.IsDir() {
			return false
		}
		inside, gerr := e.git(ctx, cand, "rev-parse", "--is-inside-work-tree")
		if gerr != nil || inside != "true" {
			return false
		}
		branch, berr := e.git(ctx, cand, "rev-parse", "--abbrev-ref", "HEAD")
		if berr != nil || safeBranch(branch) == "" || branch == "HEAD" {
			return false
		}
		if a.SpawningBranch != "" && branch != a.SpawningBranch {
			return false
		}
		if err := e.patch(a.ID, func(cur *operator.Attempt) {
			cur.ReuseWorktree = cand
			cur.ReuseBranch = branch
			cur.Spawning = ""
			cur.DispatchOpID = ""
			cur.SpawningWorktree = ""
			cur.SpawningBranch = ""
		}); err != nil {
			return false
		}
		return true
	}

	// Case C: Neither committed Tab in state.db nor worktree on disk exists.
	if a.DispatchOpID == "" && cleanRepo(a.Repo) == "" {
		return false
	}
	if err := e.patch(a.ID, func(cur *operator.Attempt) {
		cur.Spawning = ""
		cur.DispatchOpID = ""
		cur.SpawningWorktree = ""
		cur.SpawningBranch = ""
	}); err != nil {
		return false
	}
	return true
}

func (e *engine) resumeCommittedTab(
	ctx context.Context,
	svc *gridpages.Service,
	wsDoc gridv2.WorkspaceDoc,
	f *facts,
	a operator.Attempt,
	tabID, wtPath, branch string,
) bool {
	tab, ok := wsDoc.Tabs[tabID]
	if !ok {
		return false
	}

	_, liveInSnapshot := f.panes[tabID]
	if !liveInSnapshot {
		recWS, err := svc.ReconcileWorkspace(ctx)
		if err != nil || recWS.StoreState != gridv2.StoreOK {
			return false
		}
		recTab, rOK := recWS.Tabs[tabID]
		if !rOK || recTab.Terminal == nil {
			return false
		}
		//exhaustive:enforce
		switch recTab.Terminal.State {
		case gridv2.TerminalLive:
		case gridv2.TerminalRestorable:
			if _, rerr := svc.RespawnTab(ctx, tabID, gridv2.RespawnTabReq{ExpectedRev: recWS.Workspace.Rev}); rerr != nil {
				return false
			}
		case gridv2.TerminalExited, gridv2.TerminalMissing, gridv2.TerminalDaemonUnavailable:
			return false
		}
	}

	if wtPath == "" || branch == "" {
		fallbackWT, fallbackBranch := tabWorktreeAndBranch(ctx, e, tab)
		if wtPath == "" {
			wtPath = fallbackWT
		}
		if branch == "" {
			branch = fallbackBranch
		}
	}
	if wtPath == "" {
		wtPath = a.SpawningWorktree
	}
	if branch == "" {
		branch = a.SpawningBranch
	}

	session := a.Group
	if session == "" && len(tab.Tags) > 0 {
		session = tab.Tags[0]
	}
	if err := e.attach(ctx, a, cleanRepo(a.Repo), SpawnResult{
		PaneID:       tabID,
		Session:      session,
		WindowID:     tabID,
		WorktreePath: wtPath,
		Branch:       branch,
	}, session); err != nil {
		return false
	}
	_ = e.patch(a.ID, func(cur *operator.Attempt) {
		if len(cur.Escalated) > 0 {
			cur.Escalated = nil
		}
	})
	e.act(ActResumed, a.ID, fmt.Sprintf("%s in %s", tabID, session))
	return true
}

func decodeCommittedTabReceipt(raw []byte) (tabID, worktreePath, branch string) {
	var rec struct {
		TabID    string   `json:"tab_id"`
		TabIDs   []string `json:"tabs"`
		Worktree string   `json:"worktree"`
		Branch   string   `json:"branch"`
		Tab      *struct {
			ID string `json:"id"`
		} `json:"tab"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return "", "", ""
	}
	tabID = rec.TabID
	if tabID == "" && rec.Tab != nil {
		tabID = rec.Tab.ID
	}
	if tabID == "" && len(rec.TabIDs) > 0 {
		tabID = rec.TabIDs[0]
	}
	return tabID, rec.Worktree, rec.Branch
}

func findMatchingOperatorTabs(wsDoc gridv2.WorkspaceDoc, a operator.Attempt) []gridv2.Tab {
	wtName := operator.WorktreeNameFor(a)
	notePrefix := a.ID + " "
	isPlan := !a.PlanKey.IsZero()
	var matches []gridv2.Tab
	for _, pgID := range wsDoc.PageOrder {
		pg, ok := wsDoc.Pages[pgID]
		if !ok {
			continue
		}
		for _, tabID := range gridv2.AllTabIDs(pg.Layout) {
			tab, ok := wsDoc.Tabs[tabID]
			if !ok || tab.Owner != "operator" {
				continue
			}
			if isPlan && tab.PlanKey != "" && tab.PlanKey != a.PlanKey.String() {
				continue
			}
			if wtName != "" && tab.Title == wtName {
				matches = append(matches, tab)
				continue
			}
			if tab.Note != nil && strings.HasPrefix(tab.Note.Text, notePrefix) {
				matches = append(matches, tab)
				continue
			}
			// Never match a plan attempt by bare IssueKey alone: two concurrent
			// plans on the same host Workspace can share identical issue keys.
			if !isPlan && a.IssueKey != "" && tab.PlanIssue == a.IssueKey {
				matches = append(matches, tab)
			}
		}
	}
	return matches
}

func tabWorktreeAndBranch(ctx context.Context, e *engine, tab gridv2.Tab) (string, string) {
	if tab.Terminal == nil || tab.Terminal.Spawn == nil {
		return "", ""
	}
	wtPath := tab.Terminal.Spawn.Cwd
	if wtPath == "" || e == nil || e.env.Run == nil {
		return wtPath, ""
	}
	branch, err := e.git(ctx, wtPath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || branch == "HEAD" {
		return wtPath, ""
	}
	return wtPath, safeBranch(branch)
}

func spawningWorktreeCandidates(a operator.Attempt) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	add(a.SpawningWorktree)
	if repo := cleanRepo(a.Repo); repo != "" {
		if wtName := operator.WorktreeNameFor(a); wtName != "" {
			add(filepath.Join(filepath.Dir(repo), filepath.Base(repo)+".worktrees", wtName))
		}
	}
	return out
}
