package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"grid/internal/autopilot"
	"grid/internal/config"
	"grid/internal/fabconfig"
	"grid/internal/gitinfo"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
	"grid/internal/prstatus"
	"grid/internal/serverruntime"
)

func (s *Server) planAttemptsByKey(ctx context.Context, accountKey string, p linear.Project, workspaces []string) map[string]autopilot.QueueSnapshotItem {
	out := map[string]autopilot.QueueSnapshotItem{}

	if s.plans.operatorAttempts != nil {
		if attempts, err := s.plans.operatorAttempts(); err == nil {
			for _, a := range attempts {
				if a.IssueKey == "" {
					continue
				}
				if a.PlanKey.Project != "" && !strings.EqualFold(a.PlanKey.Project, p.SlugID) {
					continue
				}
				out[a.IssueKey] = autopilot.QueueSnapshotItemFromAttempt(nil, a)
			}
			return out
		}
	}

	hostID := ""
	if len(workspaces) > 0 {
		hostID = workspaces[0]
	}
	statePath := ""
	if sp, err := s.operatorStatePath(ctx, hostID); err == nil && sp != "" {
		statePath = sp
	} else {
		statePath = s.operatorStatePathForHandoff()
	}
	if statePath == "" {
		return out
	}
	pk, err := serverruntime.ResolvePlanKeyFromContext(accountKey, p.URL, "", p.SlugID)
	if err != nil {
		return out
	}
	items, err := autopilot.SnapshotPlanQueue(statePath, pk)
	if err != nil {
		return out
	}
	for _, it := range items {
		if it.IssueKey == "" {
			continue
		}
		out[it.IssueKey] = it
	}
	return out
}

func claimsFromAttempts(attemptsByKey map[string]autopilot.QueueSnapshotItem) map[string]*planOperatorClaimView {
	out := map[string]*planOperatorClaimView{}
	for _, it := range attemptsByKey {
		if it.OperatorTabID == "" && it.ClaimReleasedAt == "" && it.ReportStatus == "" && it.ExecutionMode != string(linear.ExecutionModeOperator) {
			continue
		}
		out[it.IssueKey] = &planOperatorClaimView{
			OperatorTabID:  it.OperatorTabID,
			AttemptSeq:     it.AttemptSeq,
			ClaimedAt:      it.ClaimedAt,
			ReleasedAt:     it.ClaimReleasedAt,
			ReleasedReason: it.ClaimReleasedReason,
			ReportStatus:   it.ReportStatus,
			ReportEvidence: it.ReportEvidence,
			MissingChecks:  append([]string(nil), it.ReportMissingChecks...),
			ReportedAt:     it.ReportedAt,
		}
	}
	return out
}

func (s *Server) isPlanOwnedLocally(p linear.Project) bool {
	owner := strings.TrimSpace(p.Policy.OwnerHost)
	if owner == "" {
		return true
	}
	selfHost, isSelf := s.selfOwnerIdentity()
	if selfHost == "" || isSelf == nil {
		return true
	}
	return isSelf(owner)
}

func (s *Server) buildPlanPreflightEnv(ctx context.Context, g *linear.PlanGraph, workspaces []string) planmachine.Env {
	var boundServer string
	if len(workspaces) > 0 {
		boundServer = workspaces[0]
	}

	type repoKey struct{ repo, def string }
	type repoVal struct {
		path string
		err  error
	}
	var mu sync.Mutex
	repoMemo := make(map[repoKey]repoVal)

	resolveFn := func(rCtx context.Context, repoLabel, defaultRepo string) (string, error) {
		k := repoKey{repo: strings.TrimSpace(repoLabel), def: strings.TrimSpace(defaultRepo)}
		mu.Lock()
		if cached, ok := repoMemo[k]; ok {
			mu.Unlock()
			return cached.path, cached.err
		}
		mu.Unlock()

		var (
			path string
			err  error
		)
		if s.plans.resolveRepo != nil {
			path, err = s.plans.resolveRepo(rCtx, repoLabel, defaultRepo)
		} else {
			path, err = planmachine.ResolveRepoRoot(rCtx, planmachine.RepoSources{
				Host:            s.hostname,
				StrictRepoMatch: true,
				DryRun:          true,
				ListRepos:       s.hopOps().List,
				OperatorRoot: func(oCtx context.Context, srv string) (string, error) {
					target := cmp.Or(srv, boundServer)
					if target == "" {
						return "", errors.New("no bound workspace")
					}
					return s.planOperatorRoot(oCtx, target)
				},
			}, boundServer, repoLabel, defaultRepo)
		}

		mu.Lock()
		repoMemo[k] = repoVal{path: path, err: err}
		mu.Unlock()
		return path, err
	}

	hasFabFn := s.plans.hasFab
	if hasFabFn == nil {
		hasFabFn = fabconfig.IsFabProject
	}

	return planmachine.Env{
		PlanKey:       operator.PlanKey{},
		ResolveRepo:   resolveFn,
		HasFab:        hasFabFn,
		DefaultBranch: s.plans.defaultBranch,
		LookupEnv:     s.plans.lookupEnv,
		Now:           s.now,
	}
}

func (s *Server) liveHostPaneCwds(ctx context.Context) []string {
	sv := s.getGridService()
	if sv == nil {
		return nil
	}
	cwds, err := sv.SnapshotHostPaneCwds(ctx)
	if err != nil {
		return nil
	}
	return cwds
}

func worktreeOccupiedByCwds(wtPath string, cwds []string) bool {
	if strings.TrimSpace(wtPath) == "" || len(cwds) == 0 {
		return false
	}
	cleanWT := filepath.Clean(wtPath)
	if resolved, err := filepath.EvalSymlinks(cleanWT); err == nil {
		cleanWT = resolved
	}
	for _, raw := range cwds {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		cleanCwd := filepath.Clean(trimmed)
		if resolved, err := filepath.EvalSymlinks(cleanCwd); err == nil {
			cleanCwd = resolved
		}
		if cleanCwd == cleanWT || strings.HasPrefix(cleanCwd, cleanWT+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func attemptWorktreeAndBranch(issTabs []planTab, att autopilot.QueueSnapshotItem, hasAtt bool) (wtPath, branch string) {
	if hasAtt {
		wtPath = cmp.Or(att.Worktree, att.SpawningWorktree, att.ReuseWorktree, att.FailedWorktree)
		branch = cmp.Or(att.Branch, att.SpawningBranch, att.ReuseBranch)
	}
	if wtPath == "" {
		for _, tab := range issTabs {
			if tab.gridCwd != "" {
				if root := config.FindGitRoot(tab.gridCwd); root != "" && gitinfo.IsLinkedWorktree(root) {
					wtPath = root
					break
				}
			}
			if tab.window != nil && tab.window.GitRoot != "" && gitinfo.IsLinkedWorktree(tab.window.GitRoot) {
				wtPath = tab.window.GitRoot
				break
			}
		}
	}
	return wtPath, branch
}

func (s *Server) populatePlanWorktreesAndPreflights(
	ctx context.Context,
	accountKey string,
	g *linear.PlanGraph,
	detail *planDetail,
	tabs map[string][]planTab,
	attemptsByKey map[string]autopilot.QueueSnapshotItem,
	workspaces []string,
) {
	if g == nil || detail == nil || !s.isPlanOwnedLocally(g.Project) {
		return
	}
	localOwner := len(workspaces) > 0 || strings.TrimSpace(g.Project.Policy.OwnerHost) != ""
	canPreflight := s.plans.resolveRepo != nil || (localOwner && s.getGridService() != nil)

	hostCwds := s.liveHostPaneCwds(ctx)
	panes := map[string]operator.PaneInfo{}
	if sv := s.getGridService(); sv != nil {
		if p, perr := serverruntime.GridSnapshotPanes(ctx, sv); perr == nil && p != nil {
			panes = p
		}
	}

	type wtJob struct {
		idx        int
		wtPath     string
		branch     string
		liveWorker bool
	}
	var wtJobs []wtJob
	for i := range detail.Issues {
		key := detail.Issues[i].Identifier
		att, hasAtt := attemptsByKey[key]
		wtPath, branch := attemptWorktreeAndBranch(tabs[key], att, hasAtt)
		if wtPath != "" {
			live := len(tabs[key]) > 0 || worktreeOccupiedByCwds(wtPath, hostCwds)
			if !live && hasAtt && !att.Done && att.Pane != "" {
				_, live = panes[att.Pane]
			}
			wtJobs = append(wtJobs, wtJob{idx: i, wtPath: wtPath, branch: branch, liveWorker: live})
		}
	}
	if len(wtJobs) > 0 {
		results := make([]planmachine.PlanWorktreeView, len(wtJobs))
		slots := make(chan struct{}, planWorkspaceReads)
		var wg sync.WaitGroup
		for j, job := range wtJobs {
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				results[j] = planmachine.BuildWorktreeView(ctx, job.wtPath, job.branch, job.liveWorker, s.plans.inspectWorktree)
			}()
		}
		wg.Wait()
		for j, job := range wtJobs {
			v := results[j]
			detail.Issues[job.idx].Worktree = &v
		}
	}

	if canPreflight {
		pfEnv := s.buildPlanPreflightEnv(ctx, g, workspaces)
		issByKey := make(map[string]linear.Issue, len(g.Issues))
		for _, iss := range g.Issues {
			issByKey[iss.Identifier] = iss
		}
		for i := range detail.Issues {
			iv := &detail.Issues[i]
			if iv.HasSubIssues {
				continue
			}
			switch iv.CanonicalState {
			case linear.StateDone, linear.StateCanceled, linear.StateDuplicate:
				continue
			}
			iss, ok := issByKey[iv.Identifier]
			if !ok {
				continue
			}
			pf := planmachine.EvaluateLaunchPreflight(ctx, g, iss, pfEnv)
			iv.Preflight = &pf
		}
	}
	_ = accountKey
}

func (s *Server) computePlanQuietSummary(
	ctx context.Context,
	accountKey string,
	g *linear.PlanGraph,
	board planBoard,
	workspaces []string,
	tabs map[string][]planTab,
	attemptsByKey map[string]autopilot.QueueSnapshotItem,
	prViews map[string]*planPRView,
) *planmachine.PlanQuietSummary {
	if g == nil {
		return nil
	}
	var oldBasePRKeys []string
	for _, iss := range g.Issues {
		if pv := prViews[iss.Identifier]; pv != nil && pv.BaseMismatch && isOpenPRState(pv.State) {
			oldBasePRKeys = append(oldBasePRKeys, iss.Identifier)
		}
	}
	slices.Sort(oldBasePRKeys)

	eligibleDeliver := 0
	if g.Project.Policy.Authority == linear.AuthorityBuild {
		deliver := linear.AuthorityDeliver
		previewEnv := s.buildPolicyPreviewEnv(ctx, g, workspaces, tabs, attemptsByKey, prViews, false)
		if prev, err := planmachine.PreviewPolicy(g, linear.PolicyPatch{Authority: &deliver}, previewEnv); err == nil {
			eligibleDeliver = len(prev.AuthorityPreview.EligibleImmediateMerges)
		}
	}

	hasOp, opBusy := s.planOperatorStatus(ctx, accountKey, g.Project)
	summary := planmachine.ComputeQuietSummary(g, board.frontier, planmachine.QuietSummaryOptions{
		HasOwnerHost:       strings.TrimSpace(g.Project.Policy.OwnerHost) != "",
		HostBound:          len(workspaces) > 0,
		HasPlanOperator:    hasOp,
		PlanOperatorBusy:   opBusy,
		EligibleDeliverPRs: eligibleDeliver,
		OldBasePRKeys:      oldBasePRKeys,
	})
	return &summary
}

func (s *Server) planOperatorStatus(ctx context.Context, accountKey string, p linear.Project) (hasOp, busy bool) {
	pb := s.PlanBindingsService()
	sv := s.getGridService()
	if pb == nil {
		return false, false
	}
	pk, err := serverruntime.ResolvePlanKeyFromContext(accountKey, p.URL, "", p.SlugID)
	if err != nil {
		return false, false
	}
	b, ok, err := pb.GetBinding(ctx, pk.String())
	if err != nil || !ok || strings.TrimSpace(b.OperatorTabID) == "" {
		return false, false
	}
	if sv != nil {
		if rt, rerr := sv.ReconcileTab(ctx, strings.TrimSpace(b.OperatorTabID)); rerr == nil && rt.Terminal != nil {
			if rt.Terminal.Agent != nil {
				busy = rt.Terminal.Agent.State == "active" || rt.Terminal.Agent.State == "waiting"
			} else {
				busy = rt.Terminal.ActiveWork
			}
		}
	}
	return true, busy
}

func (s *Server) buildPolicyPreviewEnv(
	ctx context.Context,
	g *linear.PlanGraph,
	workspaces []string,
	tabs map[string][]planTab,
	attemptsByKey map[string]autopilot.QueueSnapshotItem,
	prViews map[string]*planPRView,
	probeMissingBase bool,
) planmachine.PolicyPreviewEnv {
	overlays := make(map[string]planmachine.PolicyPreviewIssueOverlay, len(g.Issues))
	panes := map[string]operator.PaneInfo{}
	panesKnown := false
	hasLivePanes := false
	if sv := s.getGridService(); sv != nil {
		hasLivePanes = true
		if p, perr := serverruntime.GridSnapshotPanes(ctx, sv); perr == nil && p != nil {
			panes = p
			panesKnown = true
		}
	}

	pk, _ := serverruntime.ResolvePlanKeyFromContext("", g.Project.URL, "", g.Project.SlugID)

	for _, iss := range g.Issues {
		att, hasAtt := attemptsByKey[iss.Identifier]
		var attPtr *autopilot.QueueSnapshotItem
		if hasAtt {
			cp := att
			attPtr = &cp
		}

		pv := prViews[iss.Identifier]
		var prInfo *planmachine.PRInfo
		var checks string
		if pv != nil {
			st := planmachine.PRNone
			switch strings.ToLower(strings.TrimSpace(pv.State)) {
			case "open":
				st = planmachine.PROpen
			case "merged":
				st = planmachine.PRMerged
			case "closed":
				st = planmachine.PRClosed
			}
			prInfo = &planmachine.PRInfo{
				Number:      pv.Number,
				URL:         pv.URL,
				State:       st,
				BaseRefName: pv.BaseRefName,
				IsDraft:     pv.IsDraft,
				ChecksGreen: strings.EqualFold(pv.Checks, "pass"),
			}
			checks = pv.Checks
		}

		// Optional PRProbe fallback on explicit policy preview when PR base or
		// checks are missing from prstatus snapshot (R2 / intake §1).
		if probeMissingBase && s.plans.prProbe != nil && (prInfo == nil || (prInfo.State == planmachine.PROpen && prInfo.BaseRefName == "")) && s.isPlanOwnedLocally(g.Project) {
			effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
			if linear.IsPRProducingMode(effMode) {
				repoDir := ""
				if hasAtt && att.Repo != "" {
					repoDir = att.Repo
				}
				branch := ""
				if hasAtt {
					branch = att.Branch
				}
				if probed, perr := s.plans.prProbe.FindIssuePR(ctx, repoDir, pk, branch, iss.Identifier); perr == nil && probed.State != planmachine.PRNone {
					prInfo = &probed
					if probed.ChecksGreen {
						checks = "pass"
					} else {
						checks = "pending"
					}
				}
			}
		}

		live := len(tabs[iss.Identifier]) > 0
		if !live && hasAtt && !att.Done && att.Pane != "" {
			if panesKnown {
				_, live = panes[att.Pane]
			}
		}
		var dispatchedBase, branch string
		if hasAtt {
			dispatchedBase = cmp.Or(att.DispatchedBase, att.Base)
			branch = cmp.Or(att.Branch, att.ReuseBranch)
		}

		overlays[iss.Identifier] = planmachine.PolicyPreviewIssueOverlay{
			Attempt:        attPtr,
			PR:             prInfo,
			PRKnown:        prInfo != nil,
			Checks:         checks,
			LiveWorker:     live,
			DispatchedBase: dispatchedBase,
			Branch:         branch,
		}
	}

	return planmachine.PolicyPreviewEnv{
		PlanKey:      pk,
		Overlays:     overlays,
		Panes:        panes,
		PanesKnown:   panesKnown,
		HasLivePanes: hasLivePanes,
		Now:          s.now(),
	}
}

// --- POST /api/plans/{id}/policy/preview ---

func (s *Server) handlePlanPolicyPreview(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var patch linear.PolicyPatch
	if !decodePlanBodyStrict(w, r, &patch, false) {
		return
	}
	if err := patch.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()

	accountKey, _, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	workspaces, _, err := s.boundWorkspaces(ctx, g.Project)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "%v", err))
		return
	}
	tabs, _, _ := s.planTabs(ctx, workspaces)
	var snapshot map[string]prstatus.PRStatus
	prs := s.planPRs()
	if prs != nil {
		snapshot = prs.Snapshot()
	}
	prViews := make(map[string]*planPRView, len(g.Issues))
	for _, iss := range g.Issues {
		effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
		prViews[iss.Identifier] = planIssuePRForMode(iss.Identifier, effMode, tabs[iss.Identifier], prs, snapshot)
	}
	attemptsByKey := s.planAttemptsByKey(ctx, accountKey, g.Project, workspaces)
	previewEnv := s.buildPolicyPreviewEnv(ctx, g, workspaces, tabs, attemptsByKey, prViews, true)

	res, err := planmachine.PreviewPolicy(g, patch, previewEnv)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- POST /api/plans/{id}/issues/{key}/preflight ---

func (s *Server) handlePlanPreflight(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	if !decodePlanBodyStrict(w, r, &struct{}{}, true) {
		return
	}

	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()

	_, _, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := findPlanIssue(g, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if !s.isPlanOwnedLocally(g.Project) {
		selfHost, _ := s.selfOwnerIdentity()
		writeError(w, http.StatusConflict, fmt.Sprintf("plan %s is owned by host %q (this host: %q); run preflight on the owning host", g.Project.SlugID, g.Project.Policy.OwnerHost, cmp.Or(selfHost, s.hostname)))
		return
	}

	workspaces, _, err := s.boundWorkspaces(ctx, g.Project)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "%v", err))
		return
	}
	pfEnv := s.buildPlanPreflightEnv(ctx, g, workspaces)
	view := planmachine.EvaluateLaunchPreflight(ctx, g, iss, pfEnv)
	writeJSON(w, http.StatusOK, map[string]any{
		"issue":     iss.Identifier,
		"preflight": view,
	})
}

// --- POST /api/plans/{id}/issues/{key}/worktree/cleanup ---

type planWorktreeCleanupBody struct {
	OpID string `json:"op_id,omitempty"`
}

type planWorktreeCleanupResponse struct {
	Issue            string                       `json:"issue"`
	Removed          bool                         `json:"removed"`
	Path             string                       `json:"path,omitempty"`
	Name             string                       `json:"name,omitempty"`
	Branch           string                       `json:"branch,omitempty"`
	Worktree         planmachine.PlanWorktreeView `json:"worktree"`
	OpID             string                       `json:"op_id,omitempty"`
	IdempotentReplay bool                         `json:"idempotent_replay,omitempty"`
}

func (s *Server) handlePlanWorktreeCleanup(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planWorktreeCleanupBody
	if !decodePlanBodyStrict(w, r, &body, true) {
		return
	}

	body.OpID = strings.TrimSpace(body.OpID)
	exec, replayHandled := s.beginPlanOp(w, r, "plan.worktree.cleanup", slug+":"+key, body.OpID, body)
	if replayHandled {
		return
	}
	defer exec.cleanupOnPanic()

	failOp := func(err error) {
		exec.abort(err)
		s.writePlanError(w, err)
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		failOp(err)
		return
	}

	// Enforce owner_host fencing against fresh Linear policy before touching disk.
	if freshProj, perr := client.GetProject(ctx, g.Project.SlugID); perr == nil {
		g.Project = freshProj
	}
	selfHost, isSelf := s.selfOwnerIdentity()
	hostLabel := cmp.Or(selfHost, s.hostname, "owner host")
	if owner := strings.TrimSpace(g.Project.Policy.OwnerHost); owner != "" && selfHost != "" && !isSelf(owner) {
		failOp(planErrorf(
			http.StatusConflict,
			"plan %s is owned by host %q (this host: %q); run worktree cleanup on the owning host",
			g.Project.SlugID, owner, hostLabel,
		))
		return
	}

	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	iss, err := findPlanIssue(g, key)
	if err != nil {
		failOp(err)
		return
	}
	workspaces, _, err := s.boundWorkspaces(ctx, g.Project)
	if err != nil {
		failOp(planErrorf(http.StatusInternalServerError, "%v", err))
		return
	}
	tabs, _, _ := s.planTabs(ctx, workspaces)
	attemptsByKey := s.planAttemptsByKey(ctx, accountKey, g.Project, workspaces)
	att, hasAtt := attemptsByKey[iss.Identifier]
	wtPath, branch := attemptWorktreeAndBranch(tabs[iss.Identifier], att, hasAtt)

	hostCwds := s.liveHostPaneCwds(ctx)
	liveWorker := len(tabs[iss.Identifier]) > 0 || worktreeOccupiedByCwds(wtPath, hostCwds)
	if !liveWorker && hasAtt && !att.Done && att.Pane != "" {
		if sv := s.getGridService(); sv != nil {
			if panes, perr := serverruntime.GridSnapshotPanes(ctx, sv); perr == nil {
				_, liveWorker = panes[att.Pane]
			}
		}
	}

	repoPath := ""
	if hasAtt && att.Repo != "" {
		repoPath = att.Repo
	}
	if repoPath == "" {
		pfEnv := s.buildPlanPreflightEnv(ctx, g, workspaces)
		if resolved, rerr := pfEnv.ResolveRepo(ctx, iss.Repo, g.Project.Policy.DefaultRepo); rerr == nil {
			repoPath = resolved
		}
	}

	wtName := ""
	if wtPath != "" {
		wtName = filepath.Base(wtPath)
	}
	cleanRes, cerr := planmachine.SafeCleanupWorktree(ctx, planmachine.WorktreeCleanupEnv{
		RepoPath:        repoPath,
		WorktreePath:    wtPath,
		WorktreeName:    wtName,
		Branch:          branch,
		LiveWorker:      liveWorker,
		InspectWorktree: s.plans.inspectWorktree,
		WtDelete:        s.plans.wtDelete,
	})
	if cerr != nil {
		var prot *planmachine.WorktreeProtectedError
		if errors.As(cerr, &prot) {
			payload := map[string]any{
				"code":     "worktree_protected",
				"error":    prot.Error(),
				"issue":    iss.Identifier,
				"worktree": prot.Worktree,
			}
			exec.abort(&planStructuredError{
				status:  http.StatusConflict,
				payload: payload,
				err:     prot,
			})
			writeJSON(w, http.StatusConflict, payload)
			return
		}
		failOp(planErrorf(http.StatusInternalServerError, "%v", cerr))
		return
	}

	// Clear stale worktree pointers on the non-active attempt in state.yaml.
	if hasAtt && att.ID != "" {
		if apEnv, ok := s.gridAutopilotEnvForPlan(ctx, accountKey, g.Project, workspaces); ok {
			_ = autopilot.ClearAttemptWorktreePointers(ctx, apEnv, att.ID)
		}
	}

	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	s.NotifyPlansChanged(g.Project.SlugID)

	resp := planWorktreeCleanupResponse{
		Issue:    iss.Identifier,
		Removed:  cleanRes.Removed,
		Path:     cleanRes.Path,
		Name:     cleanRes.Name,
		Branch:   cleanRes.Branch,
		Worktree: cleanRes.Worktree,
		OpID:     execOpID(exec),
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) gridAutopilotEnvForPlan(ctx context.Context, accountKey string, p linear.Project, workspaces []string) (autopilot.Env, bool) {
	sv := s.getGridService()
	hostID := ""
	if len(workspaces) > 0 {
		hostID = workspaces[0]
	} else if sv != nil {
		hostID, _ = sv.HostID(ctx)
	}
	statePath := ""
	if sp, err := s.operatorStatePath(ctx, hostID); err == nil && sp != "" {
		statePath = sp
	} else {
		statePath = s.operatorStatePathForHandoff()
	}
	if statePath == "" {
		return autopilot.Env{}, false
	}
	pk, err := serverruntime.ResolvePlanKeyFromContext(accountKey, p.URL, "", p.SlugID)
	if err != nil {
		return autopilot.Env{}, false
	}
	if sv != nil {
		return serverruntime.NewGridAutopilotEnv(serverruntime.GridAutopilotEnvOptions{
			Service:   sv,
			Workspace: hostID,
			PlanKey:   pk,
			StatePath: statePath,
		}), true
	}
	return autopilot.Env{
		Server:    hostID,
		PlanKey:   pk,
		StatePath: statePath,
	}, true
}
