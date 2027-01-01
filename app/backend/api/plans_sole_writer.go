package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"grid/internal/autopilot"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/serverruntime"
	"grid/internal/validate"
)

type planIssueWriter interface {
	PlanLinear
	CreateIssue(ctx context.Context, in linear.CreateIssueInput) (linear.Issue, error)
	CreateBlockRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	DeleteRelation(ctx context.Context, relationID string) error
}

type planTickLinearAdapter struct {
	planAnswerClient
}

func (a planTickLinearAdapter) UpdateProjectStatus(ctx context.Context, projectID string, statusType linear.ProjectStatusType) error {
	if updater, ok := a.PlanLinear.(interface {
		UpdateProjectStatus(context.Context, string, linear.ProjectStatusType) error
	}); ok {
		return updater.UpdateProjectStatus(ctx, projectID, statusType)
	}
	return nil
}

func (s *Server) resolveIssueAccountClient(ctx context.Context, explicitOrg, slug, key string) (string, PlanLinear, error) {
	if !s.useMultiAccountLinear() {
		c, err := s.planClient()
		return "", c, err
	}
	router, err := s.linearRouter()
	if err != nil {
		return "", nil, err
	}
	if slug != "" && slug != "_" {
		accountKey, _, rc, err := router.ResolveProjectClient(ctx, explicitOrg, slug)
		return accountKey, rc, err
	}
	accountKey, rc, err := router.ResolveIssueClient(ctx, explicitOrg, key)
	return accountKey, rc, err
}

func (s *Server) resolveWritableGridWorkspace(ctx context.Context, raw string) (gridv2.WorkspaceDoc, error) {
	sv := s.getGridService()
	if sv == nil {
		return gridv2.WorkspaceDoc{}, planErrorf(http.StatusInternalServerError, "grid service unavailable")
	}
	doc, err := sv.Store().ReadWorkspace(ctx)
	if err != nil {
		return gridv2.WorkspaceDoc{}, planErrorf(http.StatusInternalServerError, "read host workspace: %v", err)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && trimmed != doc.HostID && trimmed != doc.Name {
		return gridv2.WorkspaceDoc{}, planErrorf(http.StatusNotFound, "no workspace %q (host workspace is %s)", trimmed, doc.HostID)
	}
	return doc, nil
}

// --- POST /api/plans/unbind ---

type planUnbindBody struct {
	Workspace     string `json:"workspace"`
	Server        string `json:"server"`
	PlanKey       string `json:"plan_key"`
	PreserveOwner bool   `json:"preserve_owner,omitempty"`
}

type planUnbindResponse struct {
	Workspace    string `json:"workspace"`
	Previous     string `json:"previous"`
	OwnerCleared bool   `json:"owner_cleared"`
}

func (s *Server) handlePlanUnbind(w http.ResponseWriter, r *http.Request) {
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planUnbindBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	target := strings.TrimSpace(body.Workspace)
	if target == "" {
		target = strings.TrimSpace(body.Server)
	}
	if rejectDaemonWorkspaceCreate(w, target) {
		return
	}
	doc, err := s.resolveWritableGridWorkspace(r.Context(), target)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	pb := s.PlanBindingsService()
	if pb == nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "plan bindings service unavailable"))
		return
	}
	listed, err := pb.List(r.Context())
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "list bindings: %v", err))
		return
	}
	if len(listed.Bindings) == 0 {
		writeJSON(w, http.StatusOK, planUnbindResponse{Workspace: doc.HostID})
		return
	}
	unbindKey := strings.TrimSpace(body.PlanKey)
	if unbindKey == "" {
		if len(listed.Bindings) > 1 {
			s.writePlanError(w, planErrorf(http.StatusBadRequest, "multiple plans are bound on this host; specify plan_key or use POST /api/grid/plan-bindings/unbind"))
			return
		}
		unbindKey = listed.Bindings[0].PlanKey
	} else {
		wantSlug := linear.ExtractProjectSlug(unbindKey)
		for _, b := range listed.Bindings {
			if b.PlanKey == unbindKey || (wantSlug != "" && linear.ExtractProjectSlug(b.PlanKey) == wantSlug) {
				unbindKey = b.PlanKey
				break
			}
		}
	}

	if _, err := pb.Unbind(r.Context(), gridv2.UnbindPlanReq{
		ExpectedRev: listed.Rev,
		PlanKey:     unbindKey,
	}); err != nil {
		if errors.Is(err, planbindings.ErrNotFound) {
			writeJSON(w, http.StatusOK, planUnbindResponse{Workspace: doc.HostID})
			return
		}
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "unbind plan %s: %v", unbindKey, err))
		return
	}

	previous := unbindKey
	prevSlug := linear.ExtractProjectSlug(previous)
	ownerCleared := false
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	afterList, lerr := pb.List(ctx)
	stillBound := false
	if lerr == nil {
		for _, b := range afterList.Bindings {
			if linear.ExtractProjectSlug(b.PlanKey) == prevSlug {
				stillBound = true
				break
			}
		}
	}
	if !body.PreserveOwner && !stillBound && prevSlug != "" {
		if accountKey, _, client, cerr := s.resolvePlanClient(ctx, explicitOrg, previous); cerr == nil && client != nil {
			unlock := s.plans.locks.lock("content:" + prevSlug)
			proj, gerr := client.GetProject(ctx, prevSlug)
			if gerr == nil {
				_, isSelf := s.selfOwnerIdentity()
				if curOwner := strings.TrimSpace(proj.Policy.OwnerHost); curOwner != "" && isSelf(curOwner) {
					empty := ""
					updated := linear.UpdateProjectPolicy(proj.Content, linear.PolicyPatch{OwnerHost: &empty})
					if uerr := client.UpdateProjectContent(ctx, proj.ID, updated); uerr == nil {
						ownerCleared = true
					}
				}
			}
			s.invalidatePlanCache(accountKey, prevSlug)
			unlock()
		}
	}
	s.NotifyPlansChanged(prevSlug)
	writeJSON(w, http.StatusOK, planUnbindResponse{
		Workspace:    doc.HostID,
		Previous:     previous,
		OwnerCleared: ownerCleared,
	})
}

// --- POST /api/plans/tick & POST /api/plans/{id}/tick ---

type planTickBody struct {
	Workspace  string `json:"workspace"`
	Server     string `json:"server"`
	DryRun     bool   `json:"dry_run"`
	MaxWorkers int    `json:"max_workers"`
}

func (s *Server) handlePlanTick(w http.ResponseWriter, r *http.Request) {
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	rawID := ""
	if rawParam := strings.TrimSpace(chi.URLParam(r, "id")); rawParam != "" {
		rawID = rawParam
	}
	if rawID != "" {
		validated, vok := planIDParam(w, r)
		if !vok {
			return
		}
		rawID = validated
	}

	var body planTickBody
	if !decodePlanBody(w, r, &body, true) {
		return
	}
	if body.MaxWorkers < 0 {
		writeError(w, http.StatusBadRequest, "max_workers must be >= 0")
		return
	}

	sv := s.getGridService()
	if sv == nil {
		writeError(w, http.StatusInternalServerError, "grid service unavailable")
		return
	}

	wsTarget := strings.TrimSpace(body.Workspace)
	if wsTarget == "" {
		wsTarget = strings.TrimSpace(body.Server)
	}
	if rejectDaemonWorkspaceCreate(w, wsTarget) {
		return
	}
	doc, err := s.resolveWritableGridWorkspace(r.Context(), wsTarget)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	pb := s.PlanBindingsService()
	projectRef := rawID
	if projectRef == "" {
		if pb != nil {
			listed, lerr := pb.List(r.Context())
			if lerr != nil {
				s.writePlanError(w, planErrorf(http.StatusInternalServerError, "list bindings: %v", lerr))
				return
			}
			if len(listed.Bindings) == 1 {
				projectRef = listed.Bindings[0].PlanKey
			} else if len(listed.Bindings) > 1 {
				keys := make([]string, 0, len(listed.Bindings))
				for _, b := range listed.Bindings {
					keys = append(keys, b.PlanKey)
				}
				slices.Sort(keys)
				writeError(w, http.StatusBadRequest, fmt.Sprintf("multiple plans bound on this host (%s); specify plan id", strings.Join(keys, ", ")))
				return
			}
		}
		if projectRef == "" {
			writeError(w, http.StatusConflict, fmt.Sprintf("host workspace %q has no bound plan", doc.HostID))
			return
		}
	}

	ctx, cancel := planContext(r, planKickTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, projectRef)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	planKey, kerr := serverruntime.ResolvePlanKeyFromContext(accountKey, "", projectRef, ref.SlugID)
	if kerr != nil || accountKey == "" || accountKey == linear.LegacyOAuthAccountSlug || accountKey == linear.LegacyKeyAccountSlug {
		if proj, perr := client.GetProject(ctx, ref.SlugID); perr == nil {
			if resolved, rerr := serverruntime.ResolvePlanKeyFromContext(accountKey, proj.URL, projectRef, proj.SlugID); rerr == nil {
				planKey = resolved
				kerr = nil
			}
		}
	}
	if kerr != nil {
		s.writePlanError(w, planErrorf(http.StatusBadRequest, "resolve plan key: %v", kerr))
		return
	}

	unlock, err := s.LockPlanTick(ctx, planKey)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusConflict, "%v", err))
		return
	}
	defer unlock()

	if !body.DryRun {
		s.invalidatePlanCache(accountKey, ref.SlugID)
	}
	statePath, err := s.operatorStatePath(ctx, doc.HostID)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "resolve operator state path: %v", err))
		return
	}

	selfHost, isSelf := s.selfOwnerIdentity()
	env, err := serverruntime.BuildGridPlanMachineEnv(ctx, serverruntime.GridPlanEnvOptions{
		Service:      sv,
		PlanBindings: pb,
		Workspace:    doc.HostID,
		PlanKey:      planKey,
		StatePath:    statePath,
		DryRun:       body.DryRun,
		Origin:       s.CanonicalOrigin(),
		Linear:       planTickLinearAdapter{planAnswerClient{client, s}},
		Dedupe:       s.planNotifyDedupe(),
		SelfHost:     selfHost,
		IsSelfHost:   isSelf,
		Notify:       s.Notify,
		Wake: func(_ context.Context, reason string) {
			s.wakePlanWorkspaces([]string{doc.HostID}, reason)
		},
	})
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "build plan env: %v", err))
		return
	}

	maxWorkers := body.MaxWorkers
	if maxWorkers == 0 {
		maxWorkers = s.effectivePlanMaxWorkers()
	}
	res, err := planmachine.Tick(ctx, env, ref.SlugID, planmachine.TickOptions{
		DryRun:     body.DryRun,
		MaxWorkers: maxWorkers,
	})
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if res.Changed && !body.DryRun {
		s.invalidatePlanCache(accountKey, ref.SlugID)
		s.NotifyPlansChanged(ref.SlugID)
	}
	writeJSON(w, http.StatusOK, res)
}

// --- POST /api/plans/{id}/issues/{key}/retry ---

type planRetryBody struct {
	Hint         string `json:"hint"`
	WorktreeMode string `json:"worktree_mode,omitempty"`
	OpID         string `json:"op_id,omitempty"`
}

type planRetryResponse struct {
	Issue            string `json:"issue"`
	State            string `json:"state"`
	WorktreeMode     string `json:"worktree_mode,omitempty"`
	HintCommentID    string `json:"hint_comment_id,omitempty"`
	OpID             string `json:"op_id,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay,omitempty"`
	planWakes
}

func (s *Server) reconcilePlanIssueBeforeRetry(ctx context.Context, accountKey string, g *linear.PlanGraph, issueKey string) (string, error) {
	planKey, kerr := serverruntime.ResolvePlanKeyFromContext(accountKey, g.Project.URL, "", g.Project.SlugID)
	sv := s.getGridService()
	if sv != nil && kerr == nil {
		hostID, _ := sv.HostID(ctx)
		if statePath, serr := s.operatorStatePath(ctx, hostID); serr == nil && statePath != "" {
			apEnv := serverruntime.NewGridAutopilotEnv(serverruntime.GridAutopilotEnvOptions{
				Service:   sv,
				Workspace: hostID,
				PlanKey:   planKey,
				StatePath: statePath,
			})
			_, _ = autopilot.Reconcile(ctx, apEnv)

			if st, lerr := operator.Load(statePath); lerr == nil {
				panes, perr := serverruntime.GridSnapshotPanes(ctx, sv)
				wantID := planmachine.AutopilotItemID(planKey, issueKey)
				for _, att := range st.Attempts {
					matches := att.ID == wantID ||
						(att.PlanKey.Project != "" && strings.EqualFold(att.PlanKey.Project, g.Project.SlugID) && strings.EqualFold(att.IssueKey, issueKey))
					if !matches || att.IsDone() || att.Skipped || att.Pane == "" {
						continue
					}
					if perr == nil {
						if _, alive := panes[att.Pane]; alive {
							return att.Pane, nil
						}
					}
				}
			}
		}
		if rec, rerr := sv.ReconcileWorkspace(ctx); rerr == nil && rec.StoreState == gridv2.StoreOK {
			for _, tab := range rec.Workspace.Tabs {
				if tab.Owner != "operator" || !strings.EqualFold(tab.PlanIssue, issueKey) {
					continue
				}
				if tab.PlanKey != "" && tab.PlanKey != planKey.String() {
					continue
				}
				if rt, ok := rec.Tabs[tab.ID]; ok && rt.Terminal != nil && rt.Terminal.State == gridv2.TerminalLive {
					return tab.ID, nil
				}
			}
		}
		return "", nil
	}

	if s.plans.operatorAttempts != nil {
		attempts, err := s.plans.operatorAttempts()
		if err != nil {
			return "", err
		}
		for _, att := range attempts {
			if att.IsDone() || att.Skipped || len(att.Escalated) > 0 || att.Pane == "" {
				continue
			}
			if att.PlanKey.Project != "" && !strings.EqualFold(att.PlanKey.Project, g.Project.SlugID) {
				continue
			}
			if strings.EqualFold(att.IssueKey, issueKey) {
				return att.Pane, nil
			}
		}
	}
	return "", nil
}

func (s *Server) writeAttemptAlreadyRunning(w http.ResponseWriter, issueKey, tabID string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"code":   "attempt_already_running",
		"error":  fmt.Sprintf("%s already has a live worker (%s); focus it instead of launching a duplicate", issueKey, tabID),
		"tab_id": tabID,
	})
}

func (s *Server) handlePlanRetry(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planRetryBody
	if !decodePlanBody(w, r, &body, true) {
		return
	}
	wtMode, modeErr := planmachine.ParseRetryWorktreeMode(body.WorktreeMode)
	if modeErr != nil {
		writeError(w, http.StatusBadRequest, modeErr.Error())
		return
	}

	body.OpID = strings.TrimSpace(body.OpID)
	exec, replayHandled := s.beginPlanOp(w, r, "plan.retry", slug+":"+key, body.OpID, body)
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
	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	// Re-fetch fresh issue state before mutating.
	iss, err := findPlanIssue(g, key)
	if err != nil {
		failOp(err)
		return
	}
	freshIss, ferr := client.GetIssue(ctx, iss.Identifier)
	if ferr == nil {
		iss = freshIss
	}
	effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
	if !linear.IsRetryableMode(effMode) {
		modeLabel := cmp.Or(string(effMode), iss.Kind, "unset")
		failOp(planErrorf(http.StatusConflict, "%s has execution mode %q; only fab, code, agent, or operator issues can be retried", key, modeLabel))
		return
	}
	switch iss.CanonicalState {
	case linear.StateDone, linear.StateCanceled, linear.StateDuplicate:
		failOp(planErrorf(http.StatusConflict, "%s is %s (terminal); cannot retry a closed issue", key, iss.CanonicalState))
		return
	}

	workspaces, _ := func() ([]string, error) {
		ws, _, werr := s.boundWorkspaces(ctx, g.Project)
		return ws, werr
	}()
	tabs, _, _ := s.planTabs(ctx, workspaces)
	attemptsByKey := s.planAttemptsByKey(ctx, accountKey, g.Project, workspaces)
	att, hasAtt := attemptsByKey[iss.Identifier]
	wtPath, branch := attemptWorktreeAndBranch(tabs[iss.Identifier], att, hasAtt)

	recordRetryFailure := func(code, msg string) (*operator.AttemptError, *operator.AttemptError) {
		retryErr := operator.AttemptError{
			Code:         code,
			Phase:        operator.LaunchErrorPhaseRetry,
			Message:      msg,
			OccurredAt:   s.now().UTC().Format(time.RFC3339),
			AttemptSeq:   att.AttemptSeq,
			WorktreePath: wtPath,
			RetryMode:    string(wtMode),
		}
		if hasAtt && att.ID != "" {
			if apEnv, ok := s.gridAutopilotEnvForPlan(ctx, accountKey, g.Project, workspaces); ok {
				_ = autopilot.RecordRetryError(ctx, apEnv, att.ID, retryErr)
			}
		}
		return operator.CloneAttemptError(att.LaunchError), &retryErr
	}

	if liveTabID, _ := s.reconcilePlanIssueBeforeRetry(ctx, accountKey, g, iss.Identifier); liveTabID != "" {
		msg := fmt.Sprintf("%s already has a live worker (%s); focus it instead of launching a duplicate", iss.Identifier, liveTabID)
		launchErr, retryErr := recordRetryFailure("attempt_already_running", msg)
		payload := map[string]any{
			"code":        "attempt_already_running",
			"error":       msg,
			"tab_id":      liveTabID,
			"retry_error": retryErr,
		}
		if launchErr != nil {
			payload["launch_error"] = launchErr
		}
		exec.abort(&planStructuredError{
			status:  http.StatusConflict,
			payload: payload,
			err:     errors.New(msg),
		})
		writeJSON(w, http.StatusConflict, payload)
		return
	}

	if wtMode == planmachine.RetryWorktreeFresh && wtPath != "" {
		hostCwds := s.liveHostPaneCwds(ctx)
		liveWorker := len(tabs[iss.Identifier]) > 0 || worktreeOccupiedByCwds(wtPath, hostCwds)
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
		_, cerr := planmachine.SafeCleanupWorktree(ctx, planmachine.WorktreeCleanupEnv{
			RepoPath:        repoPath,
			WorktreePath:    wtPath,
			WorktreeName:    filepath.Base(wtPath),
			Branch:          branch,
			LiveWorker:      liveWorker,
			InspectWorktree: s.plans.inspectWorktree,
			WtDelete:        s.plans.wtDelete,
		})
		if cerr != nil {
			var prot *planmachine.WorktreeProtectedError
			if errors.As(cerr, &prot) {
				launchErr, retryErr := recordRetryFailure("worktree_protected", prot.Error())
				payload := map[string]any{
					"code":        "worktree_protected",
					"error":       prot.Error(),
					"issue":       iss.Identifier,
					"worktree":    prot.Worktree,
					"retry_error": retryErr,
				}
				if launchErr != nil {
					payload["launch_error"] = launchErr
				}
				exec.abort(&planStructuredError{
					status:  http.StatusConflict,
					payload: payload,
					err:     prot,
				})
				writeJSON(w, http.StatusConflict, payload)
				return
			}
			launchErr, retryErr := recordRetryFailure("worktree_cleanup_failed", cerr.Error())
			exec.abort(cerr)
			payload := map[string]any{
				"code":        "worktree_cleanup_failed",
				"error":       cerr.Error(),
				"retry_error": retryErr,
			}
			if launchErr != nil {
				payload["launch_error"] = launchErr
			}
			writeJSON(w, http.StatusInternalServerError, payload)
			return
		}
		if hasAtt && att.ID != "" {
			if apEnv, ok := s.gridAutopilotEnvForPlan(ctx, accountKey, g.Project, workspaces); ok {
				_ = autopilot.ClearAttemptWorktreePointers(ctx, apEnv, att.ID)
			}
		}
	}

	var hintCommentID string
	hint := strings.TrimSpace(body.Hint)
	commentBody := linear.RetryCommentPrefix + "."
	if hint != "" {
		commentBody = linear.RetryHintCommentPrefix + " " + hint
	}
	cm, cerr := client.CreateComment(ctx, iss.ID, commentBody)
	if cerr != nil {
		recordRetryFailure("linear_retry_failed", cerr.Error())
		failOp(cerr)
		return
	}
	if hint != "" {
		hintCommentID = cm.ID
	}

	err = planmachine.MoveIssue(ctx, planAnswerClient{client, s}, iss, linear.StateReady)
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		recordRetryFailure("linear_retry_failed", err.Error())
		failOp(err)
		return
	}
	woke := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, "plan-retry:"+iss.Identifier)
	s.NotifyPlansChanged(g.Project.SlugID)

	resp := planRetryResponse{
		Issue:         iss.Identifier,
		State:         linear.StateReady,
		WorktreeMode:  string(wtMode),
		HintCommentID: hintCommentID,
		OpID:          execOpID(exec),
		planWakes:     woke,
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- POST /api/plans/{id}/issues/{key}/clone-and-retry ---

type planCloneAndRetryBody struct {
	Repo  string `json:"repo,omitempty"`
	URL   string `json:"url,omitempty"`
	Group string `json:"group,omitempty"`
	Hint  string `json:"hint,omitempty"`
	OpID  string `json:"op_id,omitempty"`
}

type planCloneAndRetryResponse struct {
	Issue            string `json:"issue"`
	State            string `json:"state"`
	ClonedRepo       string `json:"cloned_repo"`
	ClonedPath       string `json:"cloned_path,omitempty"`
	HintCommentID    string `json:"hint_comment_id,omitempty"`
	OpID             string `json:"op_id,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay,omitempty"`
	planWakes
}

func classifyCloneAndRetryError(err error, repoName, hostLabel string) (status int, recErr *planmachine.RepoResolutionError) {
	if hostLabel == "" {
		hostLabel = "owner host"
	}
	safeErr := ""
	if err != nil {
		safeErr = planmachine.RedactRepoCredentials(err.Error())
	}
	switch {
	case errors.Is(err, hop.ErrHopMissing):
		return http.StatusUnprocessableEntity, &planmachine.RepoResolutionError{
			Reason:      planmachine.RepoMissingHopMissing,
			RepoName:    repoName,
			Host:        hostLabel,
			Missing:     fmt.Sprintf("`hop` binary is not installed on %s", hostLabel),
			Remediation: fmt.Sprintf("Install `hop` on %s and configure ~/.config/hop/hop.yaml, then retry.", hostLabel),
			Cause:       err,
		}
	case errors.Is(err, hop.ErrRepoNotFound):
		return http.StatusUnprocessableEntity, &planmachine.RepoResolutionError{
			Reason:      planmachine.RepoMissingUnregistered,
			RepoName:    repoName,
			Host:        hostLabel,
			Missing:     fmt.Sprintf("repo %q is not registered in hop on %s", repoName, hostLabel),
			CanClone:    true,
			Remediation: fmt.Sprintf("Provide a git URL in Clone & Retry (or run `hop clone <url>` / `hop add <dir>` on %s).", hostLabel),
			Cause:       err,
		}
	case planmachine.IsCloneAuthError(err):
		return http.StatusUnprocessableEntity, &planmachine.RepoResolutionError{
			Reason:      planmachine.RepoMissingCloneAuthFailed,
			RepoName:    repoName,
			Host:        hostLabel,
			Missing:     fmt.Sprintf("git SSH/HTTPS credentials failed cloning %q on %s: %s", repoName, hostLabel, safeErr),
			CanClone:    true,
			Remediation: fmt.Sprintf("Configure SSH keys or git credentials on %s, then retry.", hostLabel),
			Cause:       errors.New(safeErr),
		}
	default:
		return http.StatusUnprocessableEntity, &planmachine.RepoResolutionError{
			Reason:      planmachine.RepoMissingCloneFailed,
			RepoName:    repoName,
			Host:        hostLabel,
			Missing:     fmt.Sprintf("hop clone %s failed on %s: %s", repoName, hostLabel, safeErr),
			CanClone:    true,
			Remediation: fmt.Sprintf("Verify the git URL, network, and hop configuration on %s, then retry.", hostLabel),
			Cause:       errors.New(safeErr),
		}
	}
}

func writeStructuredRepoError(w http.ResponseWriter, status int, recErr *planmachine.RepoResolutionError) {
	writeJSON(w, status, map[string]any{
		"code":        string(recErr.Reason),
		"reason":      string(recErr.Reason),
		"repo":        recErr.RepoName,
		"host":        recErr.Host,
		"missing":     recErr.Missing,
		"remediation": recErr.Remediation,
		"can_clone":   recErr.CanClone,
		"error":       recErr.Error(),
	})
}

func (s *Server) handlePlanCloneAndRetry(w http.ResponseWriter, r *http.Request) {
	slug, key, ok := planIssueParams(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planCloneAndRetryBody
	if !decodePlanBodyStrict(w, r, &body, true) {
		return
	}

	body.Repo = strings.TrimSpace(body.Repo)
	body.URL = strings.TrimSpace(body.URL)
	body.Group = strings.TrimSpace(body.Group)
	body.Hint = strings.TrimSpace(body.Hint)
	body.OpID = strings.TrimSpace(body.OpID)

	if body.URL != "" {
		if err := hop.ValidateCloneURL(body.URL); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_clone_url", err.Error())
			return
		}
	}
	if body.Group != "" {
		if err := hop.ValidateGroupName(body.Group); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_group", err.Error())
			return
		}
	}
	if body.Repo != "" {
		if err := hop.ValidateOverrideName(body.Repo); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "invalid_repo_name", err.Error())
			return
		}
	}

	exec, replayHandled := s.beginPlanOp(w, r, "plan.clone_and_retry", slug+":"+key, body.OpID, body)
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

	// Enforce owner_host fencing against fresh Linear policy before touching hop or Linear.
	if freshProj, perr := client.GetProject(ctx, g.Project.SlugID); perr == nil {
		g.Project = freshProj
	}
	selfHost, isSelf := s.selfOwnerIdentity()
	hostLabel := cmp.Or(selfHost, s.hostname, "owner host")
	if owner := strings.TrimSpace(g.Project.Policy.OwnerHost); owner != "" && selfHost != "" && !isSelf(owner) {
		failOp(planErrorf(
			http.StatusConflict,
			"plan %s is owned by host %q (this host: %q); run clone-and-retry on the owning host",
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
	freshIss, ferr := client.GetIssue(ctx, iss.Identifier)
	if ferr == nil {
		iss = freshIss
	}
	effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
	if !linear.IsRetryableMode(effMode) {
		modeLabel := cmp.Or(string(effMode), iss.Kind, "unset")
		failOp(planErrorf(http.StatusConflict, "%s has execution mode %q; only fab, code, agent, or operator issues can be retried", key, modeLabel))
		return
	}
	switch iss.CanonicalState {
	case linear.StateDone, linear.StateCanceled, linear.StateDuplicate:
		failOp(planErrorf(http.StatusConflict, "%s is %s (terminal); cannot retry a closed issue", key, iss.CanonicalState))
		return
	}

	if liveTabID, _ := s.reconcilePlanIssueBeforeRetry(ctx, accountKey, g, iss.Identifier); liveTabID != "" {
		exec.abort(fmt.Errorf("%s already has live worker %s", iss.Identifier, liveTabID))
		s.writeAttemptAlreadyRunning(w, iss.Identifier, liveTabID)
		return
	}

	targetRepo := cmp.Or(body.Repo, iss.Repo, g.Project.Policy.DefaultRepo)
	hopClient := s.hopOps()
	var clonedRepo, clonedPath string

	if body.URL != "" {
		res, cerr := hopClient.CloneURL(ctx, body.URL, body.Group, body.Repo)
		if cerr != nil {
			status, recErr := classifyCloneAndRetryError(cerr, cmp.Or(targetRepo, hop.DeriveRepoNameFromURL(body.URL)), hostLabel)
			exec.abort(recErr)
			writeStructuredRepoError(w, status, recErr)
			return
		}
		clonedRepo = cmp.Or(res.Repo.Name, body.Repo, hop.DeriveRepoNameFromURL(body.URL))
		clonedPath = res.Repo.Path
	} else {
		if targetRepo == "" {
			recErr := &planmachine.RepoResolutionError{
				Reason:      planmachine.RepoMissingNoRepoConfigured,
				Host:        hostLabel,
				Missing:     fmt.Sprintf("no `repo:<name>` label on %s, no `default_repo` in ## Policy, and no `url` supplied", iss.Identifier),
				Remediation: "Provide a git `url` or `repo` name, or add a `repo:<name>` label in Linear.",
			}
			exec.abort(recErr)
			writeStructuredRepoError(w, http.StatusUnprocessableEntity, recErr)
			return
		}
		list, lerr := hopClient.List(ctx)
		if lerr != nil || list.Status == hop.StatusMissing {
			recErr := &planmachine.RepoResolutionError{
				Reason:      planmachine.RepoMissingHopMissing,
				RepoName:    targetRepo,
				Host:        hostLabel,
				Missing:     fmt.Sprintf("`hop` binary is not installed on %s", hostLabel),
				Remediation: fmt.Sprintf("Install `hop` on %s and configure ~/.config/hop/hop.yaml.", hostLabel),
				Cause:       lerr,
			}
			exec.abort(recErr)
			writeStructuredRepoError(w, http.StatusUnprocessableEntity, recErr)
			return
		}
		if list.Status == hop.StatusUnconfigured {
			recErr := &planmachine.RepoResolutionError{
				Reason:      planmachine.RepoMissingHopUnconfigured,
				RepoName:    targetRepo,
				Host:        hostLabel,
				Missing:     fmt.Sprintf("hop is not configured (~/.config/hop/hop.yaml missing or empty) on %s", hostLabel),
				Remediation: fmt.Sprintf("Configure hop (`hop add <dir>` or clone with a git URL) on %s.", hostLabel),
			}
			exec.abort(recErr)
			writeStructuredRepoError(w, http.StatusUnprocessableEntity, recErr)
			return
		}
		var matched *hop.Repo
		for i := range list.Repos {
			if strings.EqualFold(list.Repos[i].Name, targetRepo) {
				matched = &list.Repos[i]
				break
			}
		}
		if matched == nil {
			recErr := &planmachine.RepoResolutionError{
				Reason:      planmachine.RepoMissingUnregistered,
				RepoName:    targetRepo,
				Host:        hostLabel,
				Missing:     fmt.Sprintf("repo %q is not registered in hop on %s", targetRepo, hostLabel),
				CanClone:    true,
				Remediation: fmt.Sprintf("Provide a git URL to clone and register %q on %s.", targetRepo, hostLabel),
			}
			exec.abort(recErr)
			writeStructuredRepoError(w, http.StatusUnprocessableEntity, recErr)
			return
		}
		alreadyOnDisk := matched.Cloned
		if !alreadyOnDisk && matched.Path != "" {
			if _, serr := os.Stat(filepath.Join(matched.Path, ".git")); serr == nil {
				alreadyOnDisk = true
			}
		}
		if alreadyOnDisk {
			clonedRepo = matched.Name
			clonedPath = matched.Path
		} else {
			res, cerr := hopClient.Clone(ctx, matched.Name)
			if cerr != nil {
				status, recErr := classifyCloneAndRetryError(cerr, matched.Name, hostLabel)
				recErr.CloneURL = planmachine.RedactRepoCredentials(matched.URL)
				exec.abort(recErr)
				writeStructuredRepoError(w, status, recErr)
				return
			}
			clonedRepo = cmp.Or(res.Repo.Name, matched.Name)
			clonedPath = cmp.Or(res.Repo.Path, matched.Path)
		}
	}

	var hintCommentID string
	commentBody := linear.RetryCommentPrefix + "."
	if body.Hint != "" {
		commentBody = linear.RetryHintCommentPrefix + " " + body.Hint
	}
	cm, cerr := client.CreateComment(ctx, iss.ID, commentBody)
	if cerr != nil {
		failOp(cerr)
		return
	}
	if body.Hint != "" {
		hintCommentID = cm.ID
	}

	err = planmachine.MoveIssue(ctx, planAnswerClient{client, s}, iss, linear.StateReady)
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		failOp(err)
		return
	}
	woke := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, "plan-retry:"+iss.Identifier)
	s.NotifyPlansChanged(g.Project.SlugID)

	resp := planCloneAndRetryResponse{
		Issue:         iss.Identifier,
		State:         linear.StateReady,
		ClonedRepo:    clonedRepo,
		ClonedPath:    clonedPath,
		HintCommentID: hintCommentID,
		OpID:          execOpID(exec),
		planWakes:     woke,
	}
	if _, cerr := exec.commit(ctx, resp); cerr != nil {
		writeGridV2Error(w, cerr)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- POST /api/plans/{id}/issues/{key}/result ---

type planResultBody struct {
	Result string `json:"result"`
}

type planResultResponse struct {
	Issue     string `json:"issue"`
	CommentID string `json:"comment_id"`
	Body      string `json:"body"`
	planWakes
}

func (s *Server) handlePlanResult(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, ok := planIDParam(w, r)
		if !ok {
			return
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planResultBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Result) == "" {
		writeError(w, http.StatusBadRequest, "result summary must not be empty")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	unlock := s.plans.locks.lock("issue:" + key)
	defer unlock()

	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	formatted := linear.FormatResultComment(body.Result)
	cm, err := client.CreateComment(ctx, iss.ID, formatted)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	var woke planWakes
	if rawID != "_" {
		s.invalidatePlanCache(accountKey, rawID)
		if proj, perr := client.GetProject(ctx, rawID); perr == nil {
			woke = s.wakeBoundWorkspaces(ctx, accountKey, proj, "plan-result:"+iss.Identifier)
			s.NotifyPlansChanged(proj.SlugID)
		}
	} else {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
	}
	writeJSON(w, http.StatusOK, planResultResponse{
		Issue:     iss.Identifier,
		CommentID: cm.ID,
		Body:      cm.Body,
		planWakes: woke,
	})
}

// --- POST /api/plans/{id}/propose ---

type planProposeBody struct {
	Title     string   `json:"title"`
	Kind      string   `json:"kind"`
	Mode      string   `json:"mode,omitempty"`
	Repo      string   `json:"repo"`
	Parent    string   `json:"parent"`
	Desc      string   `json:"desc"`
	Blocks    []string `json:"blocks"`
	BlockedBy []string `json:"blocked_by"`
}

type planProposeResponse struct {
	Issue       linear.Issue `json:"issue"`
	Parent      string       `json:"parent,omitempty"`
	Blocks      []string     `json:"blocks"`
	BlockedBy   []string     `json:"blocked_by"`
	RelationIDs []string     `json:"relation_ids"`
}

func (s *Server) handlePlanPropose(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planProposeBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Title) == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	normKind := strings.ToLower(strings.TrimSpace(body.Kind))
	if normKind != "" && linear.ActorForKind(normKind) == "" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid kind %q (valid: build, research, prototype, decision, gate)", body.Kind))
		return
	}
	normParent := strings.ToUpper(strings.TrimSpace(body.Parent))
	if normParent != "" {
		if msg := validate.ValidateIssueKey(normParent); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	blocks, err := normalizePlanEdgeKeys(body.Blocks)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	blockedBy, err := normalizePlanEdgeKeys(body.BlockedBy)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, k := range blocks {
		if slices.Contains(blockedBy, k) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("contradictory edges: %s cannot be in both blocks and blocked_by", k))
			return
		}
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support issue creation")
		return
	}
	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if len(proj.Teams) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("project %s has no associated team", proj.SlugID))
		return
	}
	teamID := proj.Teams[0].ID
	schema, err := planAnswerClient{client, s}.GetTeamSchema(ctx, teamID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	backlogID, sok := schema.FindStateID(linear.StateBacklog)
	if !sok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("workflow state %q not found on team %s", linear.StateBacklog, schema.TeamKey))
		return
	}

	in := linear.CreateIssueInput{
		TeamID:      teamID,
		ProjectID:   proj.ID,
		Title:       strings.TrimSpace(body.Title),
		Description: body.Desc,
		StateID:     backlogID,
	}
	if normKind != "" {
		if lID, lok := schema.FindGroupedLabelID("kind", normKind); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label kind:%s not found on team %s", normKind, schema.TeamKey))
			return
		}
	}
	if modeRaw := strings.TrimSpace(body.Mode); modeRaw != "" {
		em, merr := linear.ParseExecutionMode(modeRaw)
		if merr != nil {
			writeError(w, http.StatusBadRequest, merr.Error())
			return
		}
		if lID, lok := schema.FindGroupedLabelID("exec", string(em)); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label exec:%s not found on team %s", em, schema.TeamKey))
			return
		}
	}
	if repo := strings.TrimSpace(body.Repo); repo != "" {
		if lID, lok := schema.FindGroupedLabelID("repo", repo); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label repo:%s not found on team %s", repo, schema.TeamKey))
			return
		}
	}

	resolved := map[string]linear.Issue{}
	resolveIssue := func(key string) (linear.Issue, error) {
		if iss, cached := resolved[key]; cached {
			return iss, nil
		}
		iss, gerr := client.GetIssue(ctx, key)
		if gerr != nil {
			return linear.Issue{}, gerr
		}
		resolved[key] = iss
		return iss, nil
	}
	if normParent != "" {
		pIss, perr := resolveIssue(normParent)
		if perr != nil {
			s.writePlanError(w, perr)
			return
		}
		in.ParentID = pIss.ID
	}
	for _, k := range blocks {
		if _, rerr := resolveIssue(k); rerr != nil {
			s.writePlanError(w, rerr)
			return
		}
	}
	for _, k := range blockedBy {
		if _, rerr := resolveIssue(k); rerr != nil {
			s.writePlanError(w, rerr)
			return
		}
	}

	created, err := writer.CreateIssue(ctx, in)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	relIDs := make([]string, 0, len(blocks)+len(blockedBy))
	for _, k := range blocks {
		relID, rerr := writer.CreateBlockRelation(ctx, created.ID, resolved[k].ID)
		if rerr != nil {
			s.invalidatePlanCache(accountKey, proj.SlugID)
			s.writePlanError(w, rerr)
			return
		}
		relIDs = append(relIDs, relID)
	}
	for _, k := range blockedBy {
		relID, rerr := writer.CreateBlockRelation(ctx, resolved[k].ID, created.ID)
		if rerr != nil {
			s.invalidatePlanCache(accountKey, proj.SlugID)
			s.writePlanError(w, rerr)
			return
		}
		relIDs = append(relIDs, relID)
	}

	s.invalidatePlanCache(accountKey, proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	if blocks == nil {
		blocks = []string{}
	}
	if blockedBy == nil {
		blockedBy = []string{}
	}
	writeJSON(w, http.StatusOK, planProposeResponse{
		Issue:       created,
		Parent:      normParent,
		Blocks:      blocks,
		BlockedBy:   blockedBy,
		RelationIDs: relIDs,
	})
}

func normalizePlanEdgeKeys(raw []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			trimmed := strings.ToUpper(strings.TrimSpace(part))
			if trimmed == "" {
				continue
			}
			if msg := validate.ValidateIssueKey(trimmed); msg != "" {
				return nil, errors.New(msg)
			}
			if !seen[trimmed] {
				seen[trimmed] = true
				out = append(out, trimmed)
			}
		}
	}
	return out, nil
}

// --- POST /api/plans/{id}/issues/create ---

type planIssueCreateBody struct {
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Mode   string `json:"mode,omitempty"`
	Repo   string `json:"repo"`
	State  string `json:"state"`
	Parent string `json:"parent"`
	Desc   string `json:"desc"`
}

func (s *Server) handlePlanIssueCreate(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planIssueCreateBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Title) == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support issue creation")
		return
	}
	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if len(proj.Teams) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("project %s has no associated team", proj.SlugID))
		return
	}
	teamID := proj.Teams[0].ID
	schema, err := planAnswerClient{client, s}.GetTeamSchema(ctx, teamID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	state := strings.TrimSpace(body.State)
	if state == "" {
		state = linear.StateBacklog
	}
	stID, sok := schema.FindStateID(state)
	if !sok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("workflow state %q not found on team %s", state, schema.TeamKey))
		return
	}
	in := linear.CreateIssueInput{
		TeamID:      teamID,
		ProjectID:   proj.ID,
		Title:       strings.TrimSpace(body.Title),
		Description: body.Desc,
		StateID:     stID,
	}
	if kind := strings.ToLower(strings.TrimSpace(body.Kind)); kind != "" {
		if lID, lok := schema.FindGroupedLabelID("kind", kind); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label kind:%s not found on team %s", kind, schema.TeamKey))
			return
		}
	}
	if modeRaw := strings.TrimSpace(body.Mode); modeRaw != "" {
		em, merr := linear.ParseExecutionMode(modeRaw)
		if merr != nil {
			writeError(w, http.StatusBadRequest, merr.Error())
			return
		}
		if lID, lok := schema.FindGroupedLabelID("exec", string(em)); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label exec:%s not found on team %s", em, schema.TeamKey))
			return
		}
	}
	if repo := strings.TrimSpace(body.Repo); repo != "" {
		if lID, lok := schema.FindGroupedLabelID("repo", repo); lok {
			in.LabelIDs = append(in.LabelIDs, lID)
		} else {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label repo:%s not found on team %s", repo, schema.TeamKey))
			return
		}
	}
	if parentKey := strings.ToUpper(strings.TrimSpace(body.Parent)); parentKey != "" {
		if msg := validate.ValidateIssueKey(parentKey); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		parent, perr := client.GetIssue(ctx, parentKey)
		if perr != nil {
			s.writePlanError(w, perr)
			return
		}
		in.ParentID = parent.ID
	}

	created, err := writer.CreateIssue(ctx, in)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	s.invalidatePlanCache(accountKey, proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	writeJSON(w, http.StatusOK, created)
}

// --- POST /api/plans/{id}/issues/{key}/comment ---

type planCommentBody struct {
	Text string `json:"text"`
}

func (s *Server) handlePlanIssueComment(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, ok := planIDParam(w, r)
		if !ok {
			return
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planCommentBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeError(w, http.StatusBadRequest, "comment text must not be empty")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	cm, err := client.CreateComment(ctx, iss.ID, body.Text)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if rawID != "_" {
		s.invalidatePlanCache(accountKey, rawID)
		s.NotifyPlansChanged(linear.ExtractProjectSlug(rawID))
	} else {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issue":      iss.Identifier,
		"comment_id": cm.ID,
	})
}

// --- POST /api/plans/{id}/issues/{key}/block & unblock ---

type planBlockEdgeBody struct {
	Target string `json:"target"`
}

func (s *Server) handlePlanIssueBlock(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueBlockEdge(w, r, true)
}

func (s *Server) handlePlanIssueUnblock(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueBlockEdge(w, r, false)
}

func (s *Server) handlePlanIssueBlockEdge(w http.ResponseWriter, r *http.Request, add bool) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if rawID == "" {
		rawID = "_"
	}
	if rawID != "_" {
		validated, ok := planIDParam(w, r)
		if !ok {
			return
		}
		rawID = validated
	}
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planBlockEdgeBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	targetKey := strings.ToUpper(strings.TrimSpace(body.Target))
	if msg := validate.ValidateIssueKey(targetKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writer, wok := client.(planIssueWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support block relations")
		return
	}
	src, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	if add {
		dst, derr := client.GetIssue(ctx, targetKey)
		if derr != nil {
			s.writePlanError(w, derr)
			return
		}
		relID, rerr := writer.CreateBlockRelation(ctx, src.ID, dst.ID)
		if rerr != nil {
			s.writePlanError(w, rerr)
			return
		}
		if rawID != "_" {
			s.invalidatePlanCache(accountKey, rawID)
			s.NotifyPlansChanged(linear.ExtractProjectSlug(rawID))
		} else {
			s.invalidatePlanCache(accountKey, "")
			s.NotifyPlansChanged("")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"relation_id": relID,
			"blocker":     src.Identifier,
			"blocked":     dst.Identifier,
		})
		return
	}

	var relID string
	for _, rel := range src.BlockRelationIDs {
		if strings.EqualFold(rel.TargetKey, targetKey) {
			relID = rel.ID
			break
		}
	}
	if relID == "" {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no blocks edge found from %s to %s", src.Identifier, targetKey))
		return
	}
	if err := writer.DeleteRelation(ctx, relID); err != nil {
		s.writePlanError(w, err)
		return
	}
	if rawID != "_" {
		s.invalidatePlanCache(accountKey, rawID)
		s.NotifyPlansChanged(linear.ExtractProjectSlug(rawID))
	} else {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed":     true,
		"relation_id": relID,
		"blocker":     src.Identifier,
		"blocked":     targetKey,
	})
}

// --- POST /api/plans/{id}/map ---

type planMapUpdateBody struct {
	Decision string `json:"decision"`
	Gist     string `json:"gist"`
}

func (s *Server) handlePlanMapUpdate(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planMapUpdateBody
	if !decodePlanBody(w, r, &body, false) {
		return
	}
	decisionKey := strings.ToUpper(strings.TrimSpace(body.Decision))
	if msg := validate.ValidateIssueKey(decisionKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if strings.TrimSpace(body.Gist) == "" {
		writeError(w, http.StatusBadRequest, "gist is required")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()
	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	unlock := s.plans.locks.lock("content:" + ref.SlugID)
	defer unlock()

	proj, err := client.GetProject(ctx, ref.SlugID)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := client.GetIssue(ctx, decisionKey)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	updated := linear.AppendDecisionToMap(proj.Content, iss.Identifier, iss.Title, iss.URL, body.Gist)
	if err := client.UpdateProjectContent(ctx, proj.ID, updated); err != nil {
		s.invalidatePlanCache(accountKey, proj.SlugID)
		s.writePlanError(w, err)
		return
	}
	s.invalidatePlanCache(accountKey, proj.SlugID)
	s.NotifyPlansChanged(proj.SlugID)
	writeJSON(w, http.StatusOK, map[string]any{
		"project_slug": proj.SlugID,
		"decision":     iss.Identifier,
		"updated":      true,
	})
}

// --- GET /api/plans/issues/{key} ---

func (s *Server) handlePlanIssueShow(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if msg := validate.ValidateIssueKey(key); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()
	_, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, "_", key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	iss, err := client.GetIssue(ctx, key)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, iss)
}
