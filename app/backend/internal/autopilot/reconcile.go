package autopilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"grid/internal/gridstore"
	"grid/internal/operator"
)

// reconcileSpawning reconciles attempts interrupted mid-dispatch (Spawning != ""
// && Pane == "") against state.db and git worktrees before Q1-Q5 decide runs.
// Returns true if any attempt in state.yaml was updated.
func (e *engine) reconcileSpawning(ctx context.Context, st *operator.State, f *facts) bool {
	svc := e.env.GridService
	if svc == nil || svc.Store() == nil || st == nil {
		return false
	}
	ws := e.workspace()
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

	wsID, err := svc.Store().ResolveWorkspaceID(ws)
	if err != nil {
		// Unreadable or missing workspace: leave Spawning intact for Q3 fail-closed.
		return false
	}
	wsDoc, err := svc.Store().ReadWorkspace(wsID)
	if err != nil {
		return false
	}

	changedAny := false
	for _, a := range targets {
		if e.reconcileOneSpawning(ctx, svc, wsID, wsDoc, f, a) {
			changedAny = true
		}
	}
	return changedAny
}

func (e *engine) reconcileOneSpawning(
	ctx context.Context,
	svc *gridstore.Service,
	wsID string,
	wsDoc gridstore.WorkspaceDoc,
	f *facts,
	a operator.Attempt,
) bool {
	// Case A1: Look up durable DispatchOpID receipt in state.db's idempotency table.
	if a.DispatchOpID != "" {
		entry, found, err := svc.Store().LookupOp(a.DispatchOpID, wsID)
		if err != nil {
			return false
		}
		if found {
			tabID, sfcID, wtPath, branch := decodeCommittedTabReceipt(wsDoc, entry.ResultJSON)
			if tabID == "" || sfcID == "" {
				return false
			}
			return e.resumeCommittedTab(ctx, svc, wsID, wsDoc, f, a, tabID, sfcID, wtPath, branch)
		}
	}

	// Case A2: Fallback match on committed operator tab in state.db when DispatchOpID
	// is absent or did not record a receipt.
	matches := findMatchingOperatorTabs(wsDoc, a)
	if len(matches) > 1 {
		// Ambiguous multiple tabs: leave Spawning intact for fail-closed Q3 escalation.
		return false
	}
	if len(matches) == 1 {
		tab := matches[0]
		sfcID := primarySurfaceID(tab)
		if sfcID == "" {
			return false
		}
		wtPath, branch := tabWorktreeAndBranch(ctx, e, wsDoc, sfcID)
		return e.resumeCommittedTab(ctx, svc, wsID, wsDoc, f, a, tab.ID, sfcID, wtPath, branch)
	}

	// Case B: No committed tab exists in state.db. Probe candidate git worktree paths.
	candidates := spawningWorktreeCandidates(a)
	for _, cand := range candidates {
		info, statErr := os.Stat(cand)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			// Unreadable path: fail closed via Q3.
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

	// Case C: Neither committed tab in state.db nor worktree on disk exists.
	// Require either a recorded DispatchOpID or a valid Repo so invalid items still fail closed.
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
	svc *gridstore.Service,
	wsID string,
	wsDoc gridstore.WorkspaceDoc,
	f *facts,
	a operator.Attempt,
	tabID, sfcID, wtPath, branch string,
) bool {
	tab, ok := wsDoc.Tabs[tabID]
	if !ok {
		return false
	}
	sfc, sok := wsDoc.Surfaces[sfcID]
	if !sok {
		return false
	}

	_, liveInSnapshot := f.panes[sfcID]
	if !liveInSnapshot {
		recWS, err := svc.ReconcileWorkspace(ctx, wsID)
		if err != nil || recWS.StoreState != gridstore.StoreOK {
			return false
		}
		recSfc, rOK := recWS.Surfaces[sfcID]
		if !rOK || recSfc.Terminal == nil {
			return false
		}
		//exhaustive:enforce
		switch recSfc.Terminal.State {
		case gridstore.TerminalLive:
		case gridstore.TerminalRestorable:
			if _, _, _, rerr := svc.RespawnResource(ctx, wsID, sfc.ResourceID, gridstore.RespawnResourceReq{}); rerr != nil {
				return false
			}
		case gridstore.TerminalExited, gridstore.TerminalMissing, gridstore.TerminalDaemonUnavailable:
			return false
		}
	}

	if wtPath == "" || branch == "" {
		fallbackWT, fallbackBranch := tabWorktreeAndBranch(ctx, e, wsDoc, sfcID)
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

	session := tab.OriginGroup
	if session == "" {
		session = a.Group
	}
	if err := e.attach(ctx, a, cleanRepo(a.Repo), SpawnResult{
		PaneID:       sfcID,
		Session:      session,
		WindowID:     tabID,
		WorktreePath: wtPath,
		Branch:       branch,
	}, session); err != nil {
		return false
	}
	e.act(ActResumed, a.ID, fmt.Sprintf("%s in %s", sfcID, session))
	return true
}

func decodeCommittedTabReceipt(wsDoc gridstore.WorkspaceDoc, raw []byte) (tabID, sfcID, worktreePath, branch string) {
	var rec struct {
		TabID      string   `json:"tab_id"`
		SurfaceIDs []string `json:"surfaces"`
		Worktree   string   `json:"worktree"`
		Branch     string   `json:"branch"`
		Tab        *struct {
			ID string `json:"id"`
		} `json:"tab"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return "", "", "", ""
	}
	tabID = rec.TabID
	if tabID == "" && rec.Tab != nil {
		tabID = rec.Tab.ID
	}
	if tabID == "" {
		return "", "", "", ""
	}
	if len(rec.SurfaceIDs) > 0 {
		sfcID = rec.SurfaceIDs[0]
	} else if tab, ok := wsDoc.Tabs[tabID]; ok {
		sfcID = primarySurfaceID(tab)
	}
	return tabID, sfcID, rec.Worktree, rec.Branch
}

func findMatchingOperatorTabs(wsDoc gridstore.WorkspaceDoc, a operator.Attempt) []gridstore.Tab {
	wtName := operator.WorktreeNameFor(a)
	notePrefix := a.ID + " "
	isPlan := !a.PlanKey.IsZero()
	var matches []gridstore.Tab
	for _, tabID := range wsDoc.TabOrder {
		tab, ok := wsDoc.Tabs[tabID]
		if !ok || tab.Owner != "operator" {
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
		// plans on the same host workspace can share identical issue keys.
		if !isPlan && a.IssueKey != "" && tab.PlanIssue == a.IssueKey {
			matches = append(matches, tab)
		}
	}
	return matches
}

func primarySurfaceID(tab gridstore.Tab) string {
	if tab.Layout == nil {
		return ""
	}
	sfcs := gridstore.DFSSurfaces(tab.Layout)
	if len(sfcs) == 0 {
		return ""
	}
	return sfcs[0]
}

func tabWorktreeAndBranch(ctx context.Context, e *engine, wsDoc gridstore.WorkspaceDoc, sfcID string) (string, string) {
	sfc, ok := wsDoc.Surfaces[sfcID]
	if !ok {
		return "", ""
	}
	res, ok := wsDoc.Resources[sfc.ResourceID]
	if !ok || res.Terminal == nil || res.Terminal.Spawn == nil {
		return "", ""
	}
	wtPath := res.Terminal.Spawn.Cwd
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
