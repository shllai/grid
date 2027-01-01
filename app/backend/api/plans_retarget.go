package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"grid/internal/config"
	"grid/internal/gitinfo"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
	"grid/internal/prstatus"
	"grid/internal/serverruntime"
)

const planResumeWakePrefix = "plan-resume:"

type planRetargetClientAdapter struct {
	PlanLinear
	s *Server
}

func (a planRetargetClientAdapter) GetTeamSchema(ctx context.Context, teamID string) (linear.TeamSchema, error) {
	return planAnswerClient{a.PlanLinear, a.s}.GetTeamSchema(ctx, teamID)
}

func (a planRetargetClientAdapter) CreateIssue(ctx context.Context, in linear.CreateIssueInput) (linear.Issue, error) {
	w, ok := a.PlanLinear.(interface {
		CreateIssue(ctx context.Context, in linear.CreateIssueInput) (linear.Issue, error)
	})
	if !ok {
		return linear.Issue{}, planErrorf(http.StatusNotImplemented, "linear client does not support issue creation")
	}
	return w.CreateIssue(ctx, in)
}

func (a planRetargetClientAdapter) UpdateIssueMilestone(ctx context.Context, issueID string, milestoneID *string) (linear.Issue, error) {
	w, ok := a.PlanLinear.(interface {
		UpdateIssueMilestone(ctx context.Context, issueID string, milestoneID *string) (linear.Issue, error)
	})
	if !ok {
		return linear.Issue{}, planErrorf(http.StatusNotImplemented, "linear client does not support milestone updates")
	}
	return w.UpdateIssueMilestone(ctx, issueID, milestoneID)
}

func (a planRetargetClientAdapter) CreateBlockRelation(ctx context.Context, issueID, relatedIssueID string) (string, error) {
	w, ok := a.PlanLinear.(interface {
		CreateBlockRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	})
	if !ok {
		return "", planErrorf(http.StatusNotImplemented, "linear client does not support block relations")
	}
	return w.CreateBlockRelation(ctx, issueID, relatedIssueID)
}

func (a planRetargetClientAdapter) CreateRelatedRelation(ctx context.Context, issueID, relatedIssueID string) (string, error) {
	w, ok := a.PlanLinear.(interface {
		CreateRelatedRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	})
	if !ok {
		return "", planErrorf(http.StatusNotImplemented, "linear client does not support related relations")
	}
	return w.CreateRelatedRelation(ctx, issueID, relatedIssueID)
}

func (a planRetargetClientAdapter) DeleteRelation(ctx context.Context, relationID string) error {
	w, ok := a.PlanLinear.(interface {
		DeleteRelation(ctx context.Context, relationID string) error
	})
	if !ok {
		return planErrorf(http.StatusNotImplemented, "linear client does not support relation deletion")
	}
	return w.DeleteRelation(ctx, relationID)
}

func (a planRetargetClientAdapter) UpdateProjectStatus(ctx context.Context, projectID string, statusType linear.ProjectStatusType) error {
	w, ok := a.PlanLinear.(interface {
		UpdateProjectStatus(ctx context.Context, projectID string, statusType linear.ProjectStatusType) error
	})
	if !ok {
		return planErrorf(http.StatusNotImplemented, "linear client does not support project status updates")
	}
	return w.UpdateProjectStatus(ctx, projectID, statusType)
}

type planPauseBody struct {
	Paused bool   `json:"paused"`
	OpID   string `json:"op_id,omitempty"`
}

type planPauseResponse struct {
	ProjectSlug      string     `json:"project_slug"`
	Paused           bool       `json:"paused"`
	ProjectState     string     `json:"project_state"`
	LiveWorkers      int        `json:"live_workers"`
	OpID             string     `json:"op_id,omitempty"`
	IdempotentReplay bool       `json:"idempotent_replay,omitempty"`
	Woke             []planWake `json:"woke"`
	Unreadable       []string   `json:"unreadable,omitempty"`
}

// handlePlanPause serves POST /api/plans/{id}/pause.
func (s *Server) handlePlanPause(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planPauseBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}

	exec, handled := s.beginPlanOp(w, r, "plan_pause", slug, body.OpID, body)
	if handled {
		return
	}
	defer exec.cleanupOnPanic()

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		exec.abort(err)
		s.writePlanError(w, err)
		return
	}
	lockSlug := cmp.Or(ref.SlugID, linear.ExtractProjectSlug(slug), slug)
	unlock := s.plans.locks.lock("content:" + lockSlug)
	defer unlock()

	g, err := client.GetProjectGraph(ctx, lockSlug)
	if err != nil {
		exec.abort(err)
		s.writePlanError(w, err)
		return
	}

	adapter := planRetargetClientAdapter{PlanLinear: client, s: s}
	nextState, nowPaused, err := planmachine.PausePlan(ctx, adapter, g, body.Paused)
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		exec.abort(err)
		s.writePlanError(w, err)
		return
	}

	workspaces, unreadable, _ := s.boundWorkspaces(ctx, g.Project)
	tabs, _, _ := s.planTabs(ctx, workspaces)
	liveWorkers := countPlanLiveWorkers(g, tabs)

	woke := planWakes{Woke: []planWake{}, Unreadable: unreadable}
	if !nowPaused {
		woke = s.wakeBoundWorkspaces(ctx, accountKey, g.Project, planResumeWakePrefix+g.Project.SlugID)
	}
	s.NotifyPlansChanged(g.Project.SlugID)

	resp := planPauseResponse{
		ProjectSlug:  g.Project.SlugID,
		Paused:       nowPaused,
		ProjectState: nextState,
		LiveWorkers:  liveWorkers,
		OpID:         body.OpID,
		Woke:         woke.Woke,
		Unreadable:   woke.Unreadable,
	}
	if resp.Woke == nil {
		resp.Woke = []planWake{}
	}
	if exec != nil {
		if _, cerr := exec.commit(ctx, resp); cerr != nil {
			s.writePlanError(w, cerr)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type planRetargetPreviewBody struct {
	IssueKeys             []string `json:"issue_keys,omitempty"`
	KeepLaterWavesBacklog *bool    `json:"keep_later_waves_backlog,omitempty"`
}

// handlePlanRetargetPreview serves POST /api/plans/{id}/retarget/preview.
func (s *Server) handlePlanRetargetPreview(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planRetargetPreviewBody
	if !decodePlanBodyStrict(w, r, &body, true) {
		return
	}
	keepLater := true
	if body.KeepLaterWavesBacklog != nil {
		keepLater = *body.KeepLaterWavesBacklog
	}

	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()

	accountKey, _, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	env := s.buildRetargetEnv(ctx, accountKey, g)
	preview, err := planmachine.PreviewRetarget(ctx, g, env, planmachine.RetargetPreviewInput{
		IssueKeys:             body.IssueKeys,
		KeepLaterWavesBacklog: keepLater,
	})
	if err != nil {
		s.writeRetargetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

type planRetargetApplyBody struct {
	OpID                  string                            `json:"op_id,omitempty"`
	PauseDispatch         *bool                             `json:"pause_dispatch,omitempty"`
	KeepLaterWavesBacklog *bool                             `json:"keep_later_waves_backlog,omitempty"`
	Targets               []planmachine.RetargetTargetInput `json:"targets"`
}

type planRetargetApplyResponse struct {
	planmachine.RetargetApplyResult
	OpID             string     `json:"op_id,omitempty"`
	IdempotentReplay bool       `json:"idempotent_replay,omitempty"`
	Woke             []planWake `json:"woke,omitempty"`
}

// handlePlanRetarget serves POST /api/plans/{id}/retarget.
func (s *Server) handlePlanRetarget(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	var body planRetargetApplyBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}

	exec, handled := s.beginPlanOp(w, r, "plan_retarget", slug, body.OpID, body)
	if handled {
		return
	}
	defer exec.cleanupOnPanic()

	pauseDispatch := true
	if body.PauseDispatch != nil {
		pauseDispatch = *body.PauseDispatch
	}
	keepLater := true
	if body.KeepLaterWavesBacklog != nil {
		keepLater = *body.KeepLaterWavesBacklog
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		exec.abort(err)
		s.writePlanError(w, err)
		return
	}
	lockSlug := cmp.Or(ref.SlugID, linear.ExtractProjectSlug(slug), slug)
	unlock := s.plans.locks.lock("content:" + lockSlug)
	defer unlock()

	g, err := client.GetProjectGraph(ctx, lockSlug)
	if err != nil {
		exec.abort(err)
		s.writePlanError(w, err)
		return
	}

	env := s.buildRetargetEnv(ctx, accountKey, g)
	adapter := planRetargetClientAdapter{PlanLinear: client, s: s}
	res, err := planmachine.ApplyRetarget(ctx, adapter, g, env, planmachine.RetargetApplyInput{
		PauseDispatch:         pauseDispatch,
		KeepLaterWavesBacklog: keepLater,
		Targets:               body.Targets,
	})
	s.invalidatePlanCache(accountKey, g.Project.SlugID)
	if err != nil {
		exec.abort(err)
		s.writeRetargetError(w, err)
		return
	}

	var woke []planWake
	if !res.Paused {
		w := s.wakeBoundWorkspaces(ctx, accountKey, g.Project, "plan-retarget:"+g.Project.SlugID)
		woke = w.Woke
	}
	s.NotifyPlansChanged(g.Project.SlugID)

	resp := planRetargetApplyResponse{
		RetargetApplyResult: res,
		OpID:                body.OpID,
		Woke:                woke,
	}
	if exec != nil {
		if _, cerr := exec.commit(ctx, resp); cerr != nil {
			s.writePlanError(w, cerr)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) writeRetargetError(w http.ResponseWriter, err error) {
	var staleErr *planmachine.StaleIssueError
	if errors.As(err, &staleErr) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":                    "stale_issue",
			"error":                   staleErr.Error(),
			"issue":                   staleErr.Issue,
			"current_state":           staleErr.CurrentState,
			"current_canonical_state": staleErr.CurrentCanonicalState,
			"current_updated_at":      staleErr.CurrentUpdatedAt.UTC().Format(time.RFC3339Nano),
		})
		return
	}
	var valErr *planmachine.RetargetValidationError
	if errors.As(err, &valErr) {
		status := http.StatusBadRequest
		switch valErr.Code {
		case "not_found":
			status = http.StatusNotFound
		case "retarget_cycle":
			status = http.StatusConflict
		}
		writeErrorCode(w, status, valErr.Code, valErr.Message)
		return
	}
	s.writePlanError(w, err)
}

func (s *Server) buildRetargetEnv(ctx context.Context, accountKey string, g *linear.PlanGraph) planmachine.RetargetEnv {
	overlays := make(map[string]planmachine.RetargetIssueOverlay, len(g.Issues))
	workspaces, _, _ := s.boundWorkspaces(ctx, g.Project)
	tabs, _, _ := s.planTabs(ctx, workspaces)

	var snapshot map[string]prstatus.PRStatus
	prs := s.planPRs()
	if prs != nil {
		snapshot = prs.Snapshot()
	}

	pk, _ := serverruntime.ResolvePlanKeyFromContext(accountKey, g.Project.URL, "", g.Project.SlugID)
	attemptsByKey := make(map[string]operator.Attempt)
	if attempts, err := s.planOperatorAttempts(); err == nil {
		for _, a := range attempts {
			if a.IssueKey == "" {
				continue
			}
			if !a.PlanKey.IsZero() && !pk.IsZero() && a.PlanKey != pk {
				if a.PlanKey.Org != "" || !strings.EqualFold(a.PlanKey.Project, pk.Project) {
					continue
				}
			}
			if !slices.Contains(workspaces, a.Workspace) && len(workspaces) > 0 && a.Workspace != "" {
				// Still match if single host workspace / plan key matches exactly.
				if a.PlanKey != pk {
					continue
				}
			}
			// Keep latest matching attempt in slice order.
			attemptsByKey[strings.ToUpper(a.IssueKey)] = a
		}
	}

	for _, iss := range g.Issues {
		issueTabs := tabs[iss.Identifier]
		var rtTabs []planmachine.RetargetLiveTab
		var wtPath string
		for _, tab := range issueTabs {
			rtTabs = append(rtTabs, planmachine.RetargetLiveTab{
				TabID:      cmp.Or(tab.view.TabID, tab.view.WindowID),
				Name:       tab.view.Name,
				AgentState: string(tab.view.AgentState),
				URL:        tab.view.URL,
			})
			if wtPath == "" && tab.gridCwd != "" {
				if root := config.FindGitRoot(tab.gridCwd); root != "" && gitinfo.IsLinkedWorktree(root) {
					wtPath = root
				}
			}
			if wtPath == "" && tab.window != nil && tab.window.GitRoot != "" && gitinfo.IsLinkedWorktree(tab.window.GitRoot) {
				wtPath = tab.window.GitRoot
			}
		}

		att, hasAtt := attemptsByKey[strings.ToUpper(iss.Identifier)]
		var branch string
		if hasAtt {
			wtPath = cmp.Or(att.Worktree, att.SpawningWorktree, att.ReuseWorktree, att.FailedWorktree, wtPath)
			branch = cmp.Or(att.Branch, att.SpawningBranch, att.ReuseBranch)
		}

		effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
		var prOverlay *planmachine.RetargetPRInfo
		if prView := planIssuePRForMode(iss.Identifier, effMode, issueTabs, prs, snapshot); prView != nil {
			prOverlay = &planmachine.RetargetPRInfo{
				Number:  prView.Number,
				URL:     prView.URL,
				State:   prView.State,
				IsDraft: prView.IsDraft,
				Checks:  prView.Checks,
				Review:  prView.Review,
			}
		} else if hasAtt && att.PR != nil && att.PR.Number > 0 && att.PR.RepoNWO != "" {
			prURL := fmt.Sprintf("https://github.com/%s/pull/%d", att.PR.RepoNWO, att.PR.Number)
			if st, ok := snapshot[prURL]; ok {
				prOverlay = &planmachine.RetargetPRInfo{
					Number:  st.Number,
					URL:     st.URL,
					State:   st.State,
					IsDraft: st.IsDraft,
					Checks:  st.Checks,
					Review:  st.ReviewDecision,
				}
			} else {
				prOverlay = &planmachine.RetargetPRInfo{
					Number: att.PR.Number,
					URL:    prURL,
					State:  "open",
				}
			}
		}

		if len(rtTabs) > 0 || branch != "" || wtPath != "" || prOverlay != nil {
			overlays[iss.Identifier] = planmachine.RetargetIssueOverlay{
				LiveTabs:     rtTabs,
				Branch:       branch,
				WorktreePath: wtPath,
				PR:           prOverlay,
			}
		}
	}

	return planmachine.RetargetEnv{
		Overlays: overlays,
	}
}

func countPlanLiveWorkers(g *linear.PlanGraph, tabs map[string][]planTab) int {
	if g == nil || len(tabs) == 0 {
		return 0
	}
	count := 0
	for _, iss := range g.Issues {
		if len(tabs[iss.Identifier]) > 0 {
			count++
		}
	}
	return count
}
