package api

// plans_view.go — the read side of the plan routes: the live join of a Linear
// plan graph with workspace bindings, plan tabs and PR status.

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"grid/internal/config"
	"grid/internal/fabstatus"
	"grid/internal/gitinfo"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
	"grid/internal/prstatus"
	"grid/internal/settings"
	"grid/internal/tmux"
)

type planCounts struct {
	NeedsYou        int `json:"needs_you"`
	AIReady         int `json:"ai_ready"`
	Running         int `json:"running"`
	InReview        int `json:"in_review"`
	WaitingCapacity int `json:"waiting_capacity"`
	Blocked         int `json:"blocked"`
	Backlog         int `json:"backlog"`
	Done            int `json:"done"`
}

// planRowSummary is the part of a list row that needs the plan from Linear.
type planRowSummary struct {
	Counts           planCounts `json:"counts"`
	HITLQuiescent    bool       `json:"hitl_quiescent"`
	PlanComplete     bool       `json:"plan_complete"`
	FetchedAt        time.Time  `json:"fetched_at"`
	Stale            bool       `json:"stale,omitempty"`
	StaleReason      string     `json:"stale_reason,omitempty"`
	RateLimitedUntil *time.Time `json:"rate_limited_until,omitempty"`
}

type planRow struct {
	SlugID     string   `json:"slug_id"`
	OrgSlug    string   `json:"org_slug,omitempty"`
	OrgName    string   `json:"org_name,omitempty"`
	Workspaces []string `json:"workspaces"`
	Name       string   `json:"name,omitempty"`
	URL        string   `json:"url,omitempty"`
	*planRowSummary
	Error string `json:"error,omitempty"`
}

type planList struct {
	Configured bool      `json:"configured"`
	Plans      []planRow `json:"plans"`
}

type planProjectView struct {
	SlugID  string               `json:"slug_id"`
	OrgSlug string               `json:"org_slug,omitempty"`
	OrgName string               `json:"org_name,omitempty"`
	Name    string               `json:"name"`
	State   string               `json:"state,omitempty"`
	Paused  bool                 `json:"paused"`
	URL     string               `json:"url"`
	Content string               `json:"content"`
	Policy  linear.ProjectPolicy `json:"policy"`
}

const (
	// stuckPaneTailLines bounds the plain-text pane capture attached to
	// stuck_agent blocker tabs on GET /api/plans/{id}.
	stuckPaneTailLines      = 16
	stuckPaneCaptureTimeout = 2 * time.Second
)

type planTabView struct {
	Server       string          `json:"server"`
	Session      string          `json:"session"`
	WindowID     string          `json:"window_id"`
	Workspace    string          `json:"workspace,omitempty"`
	TabID        string          `json:"tab_id,omitempty"`
	SurfaceID    string          `json:"surface_id,omitempty"`
	URL          string          `json:"url,omitempty"`
	Name         string          `json:"name"`
	AgentState   tmux.AgentState `json:"agent_state"`
	IdleDuration string          `json:"idle_duration,omitempty"`
	PaneTail     string          `json:"pane_tail,omitempty"`
}

type planPRView struct {
	Number             int    `json:"number"`
	URL                string `json:"url"`
	State              string `json:"state"`
	IsDraft            bool   `json:"is_draft"`
	Checks             string `json:"checks"`
	Review             string `json:"review"`
	BaseRefName        string `json:"base_ref_name,omitempty"`
	BaseMismatch       bool   `json:"base_mismatch,omitempty"`
	ExpectedBaseBranch string `json:"expected_base_branch,omitempty"`
}

type planOperatorClaimView struct {
	OperatorTabID  string                        `json:"operator_tab_id,omitempty"`
	AttemptSeq     int                           `json:"attempt_seq,omitempty"`
	ClaimedAt      string                        `json:"claimed_at,omitempty"`
	ReleasedAt     string                        `json:"released_at,omitempty"`
	ReleasedReason string                        `json:"released_reason,omitempty"`
	ReportStatus   operator.OperatorReportStatus `json:"report_status,omitempty"`
	ReportEvidence string                        `json:"report_evidence,omitempty"`
	MissingChecks  []string                      `json:"missing_checks,omitempty"`
	ReportedAt     string                        `json:"reported_at,omitempty"`
}

type planIssueView struct {
	Identifier          string                        `json:"identifier"`
	Title               string                        `json:"title"`
	URL                 string                        `json:"url"`
	Description         string                        `json:"description"`
	Kind                string                        `json:"kind"`
	ExecutionMode       linear.ExecutionMode          `json:"execution_mode,omitempty"`
	ExecutionModeSource linear.ExecutionModeSource    `json:"execution_mode_source,omitempty"`
	Actor               string                        `json:"actor"`
	Repo                string                        `json:"repo"`
	Mode                string                        `json:"mode,omitempty"`
	MilestoneID         string                        `json:"milestone_id,omitempty"`
	MilestoneName       string                        `json:"milestone_name,omitempty"`
	ParentKey           string                        `json:"parent_key,omitempty"`
	HasSubIssues        bool                          `json:"has_sub_issues,omitempty"`
	StateName           string                        `json:"state_name,omitempty"`
	CanonicalState      string                        `json:"canonical_state"`
	SupersededBy        string                        `json:"superseded_by,omitempty"`
	CreatedAt           *time.Time                    `json:"created_at,omitempty"`
	StartedAt           *time.Time                    `json:"started_at,omitempty"`
	CompletedAt         *time.Time                    `json:"completed_at,omitempty"`
	UpdatedAt           time.Time                     `json:"updated_at"`
	DispatchedAt        string                        `json:"dispatched_at,omitempty"`
	Bucket              linear.Bucket                 `json:"bucket"`
	UnlockCount         int                           `json:"unlock_count"`
	Reason              string                        `json:"reason"`
	Explanation         linear.Explanation            `json:"explanation"`
	Blocks              []string                      `json:"blocks"`
	BlockedBy           []string                      `json:"blocked_by"`
	Related             []string                      `json:"related,omitempty"`
	UnmetBlockers       []string                      `json:"unmet_blockers"`
	CanceledBlockers    []string                      `json:"canceled_blockers"`
	Result              *linear.ResultRecord          `json:"result"`
	Tabs                []planTabView                        `json:"tabs"`
	PR                  *planPRView                          `json:"pr"`
	OperatorClaim       *planOperatorClaimView               `json:"operator_claim,omitempty"`
	RepoRecovery        *planmachine.RepoRecoveryView        `json:"repo_recovery,omitempty"`
	DispatchedBase      string                               `json:"dispatched_base,omitempty"`
	BaseBranchMismatch  *planmachine.BaseBranchMismatchView  `json:"base_branch_mismatch,omitempty"`
	Worktree            *planmachine.PlanWorktreeView        `json:"worktree,omitempty"`
	Preflight           *planmachine.PlanLaunchPreflightView `json:"preflight,omitempty"`
	LaunchError         *operator.AttemptError               `json:"launch_error,omitempty"`
	RetryError          *operator.AttemptError               `json:"retry_error,omitempty"`
}

type planDetail struct {
	Project       planProjectView           `json:"project"`
	Milestones    []linear.ProjectMilestone `json:"milestones,omitempty"`
	TeamStates    []linear.WorkflowState    `json:"team_states,omitempty"`
	Workspaces    []string                  `json:"workspaces"`
	ExecutionHost *planExecutionHostView    `json:"execution_host,omitempty"`
	MaxWorkers    int                       `json:"max_workers"`
	Issues        []planIssueView           `json:"issues"`
	HumanQueue    []string                  `json:"human_queue"`
	// ClearQueue is HumanQueue as cards, in the same order.
	ClearQueue       []planmachine.BlockerCard    `json:"clear_queue"`
	QuietSummary     *planmachine.PlanQuietSummary `json:"quiet_summary,omitempty"`
	HITLQuiescent    bool                         `json:"hitl_quiescent"`
	PlanComplete     bool                      `json:"plan_complete"`
	FetchedAt        time.Time                 `json:"fetched_at"`
	Stale            bool                      `json:"stale,omitempty"`
	StaleReason      string                    `json:"stale_reason,omitempty"`
	RateLimitedUntil *time.Time                `json:"rate_limited_until,omitempty"`
}

// planBoard is a plan's frontier with capacity holds applied, indexed by issue.
type planBoard struct {
	frontier linear.FrontierSummary
	byKey    map[string]linear.ClassifiedIssue
	held     int
}

func (s *Server) effectivePlanMaxWorkers() int {
	return settings.Load().EffectivePlanMaxWorkers()
}

func classifyPlanWithPRs(g *linear.PlanGraph, openPRKeys map[string]bool, maxWorkers int) planBoard {
	f := linear.ComputeFrontierWithOptions(g, linear.FrontierOptions{OpenPRKeys: openPRKeys})
	board := planBoard{frontier: f, byKey: map[string]linear.ClassifiedIssue{}}
	for _, bucket := range [][]linear.ClassifiedIssue{
		f.HumanFrontier, f.AIFrontier, f.Running, f.InReview, f.Blocked, f.Backlog, f.Containers, f.Done, f.Canceled,
	} {
		for _, ci := range bucket {
			board.byKey[ci.Issue.Identifier] = ci
		}
	}
	for key, reason := range planmachine.WaitingCapacity(f, maxWorkers) {
		ci := board.byKey[key]
		ci.Bucket = linear.BucketWaitingCapacity
		ci.Reason = reason
		ci.Explanation = planmachine.CapacityExplanation(reason)
		board.byKey[key] = ci
		board.held++
	}
	return board
}

func isOpenPRState(state string) bool {
	return strings.EqualFold(strings.TrimSpace(state), "open")
}

func openPRKeysFromSource(g *linear.PlanGraph, prs planPRSource) map[string]bool {
	if g == nil || prs == nil {
		return nil
	}
	var openPRKeys map[string]bool
	for _, iss := range g.Issues {
		effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
		if iss.CanonicalState != linear.StateInProgress || !linear.IsPRProducingMode(effMode) {
			continue
		}
		if st, ok := prs.FindByIssueKey(iss.Identifier); ok && isOpenPRState(st.State) {
			if openPRKeys == nil {
				openPRKeys = map[string]bool{}
			}
			openPRKeys[iss.Identifier] = true
		}
	}
	return openPRKeys
}

func (b planBoard) counts() planCounts {
	f := b.frontier
	return planCounts{
		NeedsYou:        len(f.HumanFrontier),
		AIReady:         len(f.AIFrontier) - b.held,
		Running:         len(f.Running),
		InReview:        len(f.InReview),
		WaitingCapacity: b.held,
		Blocked:         len(f.Blocked),
		Backlog:         len(f.Backlog),
		Done:            len(f.Done),
	}
}

// handlePlanList serves GET /api/plans: the plans bound to a live workspace,
// plus non-terminal unbound Linear projects when ?include_unbound=1 (or true).
func (s *Server) handlePlanList(w http.ResponseWriter, r *http.Request) {
	inc := strings.TrimSpace(r.URL.Query().Get("include_unbound"))
	includeUnbound := inc == "1" || strings.EqualFold(inc, "true")
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}

	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()
	byRef, _, err := s.planBindingsByRef(ctx)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "%v", err))
		return
	}
	configured := s.planConfigured()
	out := planList{Configured: configured, Plans: []planRow{}}
	refs := make([]string, 0, len(byRef))
	for ref := range byRef {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	seenBound := make(map[string]bool, len(refs)*2)
	for _, ref := range refs {
		parsed := linear.ParseProjectRef(ref)
		if explicitOrg != "" && parsed.OrgSlug != "" && parsed.OrgSlug != explicitOrg {
			continue
		}
		seenBound[ref] = true
		if parsed.SlugID != "" {
			seenBound[parsed.SlugID] = true
		}
		row := planRow{
			SlugID:     cmp.Or(parsed.SlugID, ref),
			OrgSlug:    parsed.OrgSlug,
			Workspaces: append([]string(nil), byRef[ref]...),
		}
		slices.Sort(row.Workspaces)
		if out.Configured {
			if projID := s.fillPlanRow(ctx, &row, ref, byRef); projID != "" {
				seenBound[projID] = true
			}
			seenBound[row.SlugID] = true
		}
		if explicitOrg != "" && row.OrgSlug != "" && row.OrgSlug != explicitOrg {
			continue
		}
		// A slugId and a UUID bound by different workspaces (or mixed bare and
		// qualified refs when unconfigured) name one plan.
		if idx := slices.IndexFunc(out.Plans, func(p planRow) bool {
			return p.SlugID == row.SlugID && (p.OrgSlug == "" || row.OrgSlug == "" || p.OrgSlug == row.OrgSlug)
		}); idx >= 0 {
			for _, ws := range row.Workspaces {
				if !slices.Contains(out.Plans[idx].Workspaces, ws) {
					out.Plans[idx].Workspaces = append(out.Plans[idx].Workspaces, ws)
				}
			}
			slices.Sort(out.Plans[idx].Workspaces)
			if out.Plans[idx].OrgSlug == "" && row.OrgSlug != "" {
				out.Plans[idx].OrgSlug = row.OrgSlug
			}
		} else {
			out.Plans = append(out.Plans, row)
		}
	}
	if includeUnbound && out.Configured {
		s.appendUnboundPlanRows(ctx, &out, seenBound, explicitOrg)
	}
	writeJSON(w, http.StatusOK, out)
}

func isTerminalProjectState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "canceled", "cancelled":
		return true
	default:
		return false
	}
}

func (s *Server) listCachedProjects(ctx context.Context, explicitOrg, label string) ([]linear.ProjectSummary, error) {
	if !s.useMultiAccountLinear() {
		if label != "" {
			return s.planCache().ListProjectsByLabel(ctx, label)
		}
		return s.planCache().ListProjects(ctx)
	}
	router, err := s.linearRouter()
	if err != nil {
		return nil, err
	}
	if explicitOrg != "" {
		hc, cerr := router.CacheFor(explicitOrg)
		if cerr != nil {
			return nil, cerr
		}
		var projects []linear.ProjectSummary
		if label != "" {
			projects, err = hc.ListProjectsByLabel(ctx, label)
		} else {
			projects, err = hc.ListProjects(ctx)
		}
		if err != nil {
			return nil, err
		}
		for i := range projects {
			oSlug, oName := s.planOrgInfo(explicitOrg, projects[i].URL)
			projects[i].OrgSlug = cmp.Or(projects[i].OrgSlug, oSlug)
			projects[i].OrgName = cmp.Or(projects[i].OrgName, oName)
		}
		return projects, nil
	}
	var res linear.ListProjectsAllResult
	if label != "" {
		res, err = router.ListProjectsByLabelAll(ctx, label)
	} else {
		res, err = router.ListProjectsAll(ctx)
	}
	for acct, aerr := range res.Errors {
		s.logger.Warn("plan list account failed", "account", acct, "err", aerr)
	}
	if err != nil {
		return nil, err
	}
	return res.Projects, nil
}

func (s *Server) appendUnboundPlanRows(ctx context.Context, out *planList, seenBound map[string]bool, explicitOrg string) {
	projects, err := s.listCachedProjects(ctx, explicitOrg, linear.PlanProjectLabel)
	if err != nil {
		s.logger.Warn("unbound plans unavailable", "err", err)
		return
	}
	var candidates []linear.ProjectSummary
	for _, p := range projects {
		if explicitOrg != "" && p.OrgSlug != "" && p.OrgSlug != explicitOrg {
			continue
		}
		if seenBound[p.SlugID] || seenBound[p.ID] || isTerminalProjectState(p.State) {
			continue
		}
		slug := cmp.Or(p.SlugID, p.ID)
		if slug == "" {
			continue
		}
		seenBound[slug] = true
		if p.ID != "" {
			seenBound[p.ID] = true
		}
		candidates = append(candidates, p)
	}
	if len(candidates) == 0 {
		return
	}
	unboundRows := make([]planRow, len(candidates))
	slots := make(chan struct{}, planWorkspaceReads)
	var wg sync.WaitGroup
	for i, proj := range candidates {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			unboundRows[i] = s.buildUnboundPlanRow(ctx, proj)
		}()
	}
	wg.Wait()
	for _, row := range unboundRows {
		if !slices.ContainsFunc(out.Plans, func(p planRow) bool {
			return p.SlugID == row.SlugID && (p.OrgSlug == "" || row.OrgSlug == "" || p.OrgSlug == row.OrgSlug)
		}) {
			out.Plans = append(out.Plans, row)
		}
	}
}

func (s *Server) buildUnboundPlanRow(ctx context.Context, proj linear.ProjectSummary) planRow {
	slug := cmp.Or(proj.SlugID, proj.ID)
	row := planRow{
		SlugID:     slug,
		OrgSlug:    proj.OrgSlug,
		OrgName:    proj.OrgName,
		Workspaces: []string{},
		Name:       cmp.Or(proj.Name, slug),
		URL:        proj.URL,
	}
	accountKey, _, g, err := s.loadPlanAccount(ctx, proj.OrgSlug, slug)
	if err != nil {
		s.logger.Warn("unbound plan unavailable", "project", slug, "err", err)
		_, row.Error = planErrorStatus(err)
		return row
	}
	board := classifyPlanWithPRs(g, openPRKeysFromSource(g, s.planPRs()), s.effectivePlanMaxWorkers())
	row.SlugID = cmp.Or(g.Project.SlugID, slug)
	row.Name = cmp.Or(g.Project.Name, row.Name)
	row.URL = cmp.Or(g.Project.URL, row.URL)
	if row.OrgSlug == "" || row.OrgName == "" {
		oSlug, oName := s.planOrgInfo(accountKey, g.Project.URL)
		if row.OrgSlug == "" {
			row.OrgSlug = oSlug
		}
		if row.OrgName == "" {
			row.OrgName = oName
		}
	}
	row.planRowSummary = &planRowSummary{
		Counts:           board.counts(),
		HITLQuiescent:    board.frontier.HITLQuiescent,
		PlanComplete:     board.frontier.PlanComplete,
		FetchedAt:        g.FetchedAt,
		Stale:            g.Stale,
		StaleReason:      g.StaleReason,
		RateLimitedUntil: g.RateLimitedUntil,
	}
	return row
}

func (s *Server) fillPlanRow(ctx context.Context, row *planRow, rawRef string, byRef map[string][]string) string {
	accountKey, _, g, err := s.loadPlanAccount(ctx, row.OrgSlug, rawRef)
	if err != nil {
		s.logger.Warn("plan unavailable", "project", rawRef, "err", err)
		_, row.Error = planErrorStatus(err)
		return ""
	}
	board := classifyPlanWithPRs(g, openPRKeysFromSource(g, s.planPRs()), s.effectivePlanMaxWorkers())
	row.SlugID = g.Project.SlugID
	row.OrgSlug, row.OrgName = s.planOrgInfo(accountKey, g.Project.URL)
	row.Workspaces = planWorkspacesForSummaryByRef(byRef, linear.ProjectSummary{
		ID:      g.Project.ID,
		SlugID:  g.Project.SlugID,
		URL:     g.Project.URL,
		OrgSlug: row.OrgSlug,
	})
	if row.Workspaces == nil {
		row.Workspaces = []string{}
	}
	row.Name = g.Project.Name
	row.URL = g.Project.URL
	row.planRowSummary = &planRowSummary{
		Counts:           board.counts(),
		HITLQuiescent:    board.frontier.HITLQuiescent,
		PlanComplete:     board.frontier.PlanComplete,
		FetchedAt:        g.FetchedAt,
		Stale:            g.Stale,
		StaleReason:      g.StaleReason,
		RateLimitedUntil: g.RateLimitedUntil,
	}
	return g.Project.ID
}

type planDiscoverRow struct {
	SlugID          string    `json:"slug_id"`
	Name            string    `json:"name"`
	State           string    `json:"state"`
	URL             string    `json:"url"`
	OrgSlug         string    `json:"org_slug,omitempty"`
	OrgName         string    `json:"org_name,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	Linked          bool      `json:"linked"`
	BoundWorkspaces []string  `json:"bound_workspaces,omitempty"`
}

type planDiscoverResponse struct {
	Configured bool              `json:"configured"`
	Projects   []planDiscoverRow `json:"projects"`
}

// handlePlanDiscover serves GET /api/plans/discover: lightweight cached list of
// active Linear projects across connected orgs with linked status and live
// workspace bindings, without hydrating any project graphs.
func (s *Server) handlePlanDiscover(w http.ResponseWriter, r *http.Request) {
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	if !s.planConfigured() {
		writeJSON(w, http.StatusOK, planDiscoverResponse{
			Configured: false,
			Projects:   []planDiscoverRow{},
		})
		return
	}

	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()

	byRef, _, err := s.planBindingsByRef(ctx)
	if err != nil {
		s.writePlanError(w, planErrorf(http.StatusInternalServerError, "%v", err))
		return
	}

	projects, err := s.listCachedProjects(ctx, explicitOrg, "")
	if err != nil {
		s.writePlanError(w, err)
		return
	}

	rows := []planDiscoverRow{}
	for _, p := range projects {
		if isTerminalProjectState(p.State) {
			continue
		}
		if explicitOrg != "" && p.OrgSlug != "" && p.OrgSlug != explicitOrg {
			continue
		}
		slug := cmp.Or(p.SlugID, p.ID)
		if slug == "" {
			continue
		}
		if query != "" &&
			!strings.Contains(strings.ToLower(p.Name), query) &&
			!strings.Contains(strings.ToLower(slug), query) &&
			!strings.Contains(strings.ToLower(p.OrgSlug), query) {
			continue
		}
		bound := planWorkspacesForSummaryByRef(byRef, p)
		rows = append(rows, planDiscoverRow{
			SlugID:          slug,
			Name:            cmp.Or(p.Name, slug),
			State:           p.State,
			URL:             p.URL,
			OrgSlug:         p.OrgSlug,
			OrgName:         p.OrgName,
			UpdatedAt:       p.UpdatedAt,
			Linked:          p.HasLabel(linear.PlanProjectLabel),
			BoundWorkspaces: bound,
		})
	}
	writeJSON(w, http.StatusOK, planDiscoverResponse{
		Configured: true,
		Projects:   rows,
	})
}

func planWorkspacesForSummaryByRef(byRef map[string][]string, p linear.ProjectSummary) []string {
	var out []string
	pOrg := cmp.Or(p.OrgSlug, linear.ParseProjectRef(p.URL).OrgSlug)
	for raw, targets := range byRef {
		parsed := linear.ParseProjectRef(raw)
		if parsed.OrgSlug != "" && pOrg != "" && parsed.OrgSlug != pOrg {
			continue
		}
		if parsed.SlugID == p.SlugID || (p.ID != "" && parsed.SlugID == p.ID) {
			for _, t := range targets {
				if !slices.Contains(out, t) {
					out = append(out, t)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// handlePlanGet serves GET /api/plans/{id}.
func (s *Server) handlePlanGet(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := planContext(r, planReadTimeout)
	defer cancel()
	accountKey, _, g, err := s.loadPlanAccount(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	detail, err := s.planDetailWithAccount(ctx, accountKey, g)
	if err != nil {
		s.writePlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) planDetailWithAccount(ctx context.Context, accountKey string, g *linear.PlanGraph) (planDetail, error) {
	workspaces, _, err := s.boundWorkspaces(ctx, g.Project)
	if err != nil {
		return planDetail{}, planErrorf(http.StatusInternalServerError, "%v", err)
	}
	tabs, _, _ := s.planTabs(ctx, workspaces)
	var snapshot map[string]prstatus.PRStatus
	prs := s.planPRs()
	if prs != nil {
		snapshot = prs.Snapshot()
	}
	prViews := make(map[string]*planPRView, len(g.Issues))
	var openPRKeys map[string]bool
	for _, iss := range g.Issues {
		effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
		prView := planIssuePRForMode(iss.Identifier, effMode, tabs[iss.Identifier], prs, snapshot)
		if prView != nil && isOpenPRState(prView.State) && g.Project.Policy.BaseBranch != "" && prView.BaseRefName != "" && prView.BaseRefName != g.Project.Policy.BaseBranch {
			prView.BaseMismatch = true
			prView.ExpectedBaseBranch = g.Project.Policy.BaseBranch
		}
		prViews[iss.Identifier] = prView
		if iss.CanonicalState == linear.StateInProgress && linear.IsPRProducingMode(effMode) && prView != nil && isOpenPRState(prView.State) {
			if openPRKeys == nil {
				openPRKeys = map[string]bool{}
			}
			openPRKeys[iss.Identifier] = true
		}
	}
	attemptsByKey := s.planAttemptsByKey(ctx, accountKey, g.Project, workspaces)
	claimsByKey := claimsFromAttempts(attemptsByKey)
	maxWorkers := s.effectivePlanMaxWorkers()
	board := classifyPlanWithPRs(g, openPRKeys, maxWorkers)
	p := g.Project
	orgSlug, orgName := s.planOrgInfo(accountKey, p.URL)
	teamStates := s.planTeamStates(ctx, accountKey, g)
	detail := planDetail{
		Project: planProjectView{
			SlugID:  p.SlugID,
			OrgSlug: orgSlug,
			OrgName: orgName,
			Name:    p.Name,
			State:   p.State,
			Paused:  linear.IsPlanPaused(p),
			URL:     p.URL,
			Content: p.Content,
			Policy:  p.Policy,
		},
		Milestones:       append([]linear.ProjectMilestone(nil), g.Milestones...),
		TeamStates:       teamStates,
		Workspaces:       workspaces,
		ExecutionHost:    s.buildPlanExecutionHostView(accountKey, g, board, workspaces),
		MaxWorkers:       maxWorkers,
		Issues:           make([]planIssueView, 0, len(g.Issues)),
		HumanQueue:       []string{},
		ClearQueue:       planmachine.ClearQueueForFrontier(g, board.frontier),
		HITLQuiescent:    board.frontier.HITLQuiescent,
		PlanComplete:     board.frontier.PlanComplete,
		FetchedAt:        g.FetchedAt,
		Stale:            g.Stale,
		StaleReason:      g.StaleReason,
		RateLimitedUntil: g.RateLimitedUntil,
	}
	for _, ci := range board.frontier.HumanFrontier {
		detail.HumanQueue = append(detail.HumanQueue, ci.Issue.Identifier)
	}
	cardByKey := make(map[string]*planmachine.BlockerCard, len(detail.ClearQueue))
	for i := range detail.ClearQueue {
		cardByKey[detail.ClearQueue[i].Key] = &detail.ClearQueue[i]
	}
	for _, iss := range g.Issues {
		view := planIssue(iss, g.Project.Policy, board.byKey[iss.Identifier])
		issueTabs := tabs[iss.Identifier]
		for _, tab := range issueTabs {
			view.Tabs = append(view.Tabs, tab.view)
		}
		view.PR = prViews[iss.Identifier]
		view.OperatorClaim = claimsByKey[iss.Identifier]
		if att, hasAtt := attemptsByKey[iss.Identifier]; hasAtt {
			view.DispatchedBase = cmp.Or(att.DispatchedBase, att.Base)
			view.DispatchedAt = cmp.Or(strings.TrimSpace(att.DispatchedAt), strings.TrimSpace(att.AddedAt))
			view.LaunchError = operator.CloneAttemptError(att.LaunchError)
			view.RetryError = operator.CloneAttemptError(att.RetryError)
		}
		if view.PR != nil && isOpenPRState(view.PR.State) && view.PR.BaseMismatch {
			view.BaseBranchMismatch = planmachine.BuildBaseBranchMismatchView(
				view.PR.Number,
				view.PR.URL,
				view.PR.BaseRefName,
				view.DispatchedBase,
				p.Policy.BaseBranch,
			)
		}
		if card := cardByKey[iss.Identifier]; card != nil {
			if view.BaseBranchMismatch != nil {
				card.BaseBranchMismatch = view.BaseBranchMismatch
			} else if card.BaseBranchMismatch != nil {
				view.BaseBranchMismatch = card.BaseBranchMismatch
			}
		}
		detail.Issues = append(detail.Issues, view)
	}
	s.populateStuckPaneTails(ctx, &detail, tabs)
	s.populatePlanWorktreesAndPreflights(ctx, accountKey, g, &detail, tabs, attemptsByKey, workspaces)
	detail.QuietSummary = s.computePlanQuietSummary(ctx, accountKey, g, board, workspaces, tabs, attemptsByKey, prViews)
	return detail, nil
}

func (s *Server) planTeamStates(ctx context.Context, accountKey string, g *linear.PlanGraph) []linear.WorkflowState {
	if g == nil {
		return nil
	}
	var teamID string
	if len(g.Project.Teams) > 0 && g.Project.Teams[0].ID != "" {
		teamID = g.Project.Teams[0].ID
	} else {
		for _, iss := range g.Issues {
			if iss.TeamID != "" {
				teamID = iss.TeamID
				break
			}
		}
	}
	if teamID == "" {
		return nil
	}
	var (
		schema linear.TeamSchema
		err    error
	)
	if !s.useMultiAccountLinear() {
		schema, err = s.planCache().GetTeamSchema(ctx, teamID)
	} else {
		router, rerr := s.linearRouter()
		if rerr != nil {
			return nil
		}
		if accountKey != "" {
			if rc, cerr := router.ClientForAccount(accountKey); cerr == nil {
				schema, err = rc.GetTeamSchema(ctx, teamID)
			} else {
				err = cerr
			}
		} else if _, _, rc, cerr := router.ResolveProjectClient(ctx, "", g.Project.SlugID); cerr == nil {
			schema, err = rc.GetTeamSchema(ctx, teamID)
		} else {
			err = cerr
		}
	}
	if err != nil || len(schema.States) == 0 {
		return nil
	}
	return append([]linear.WorkflowState(nil), schema.States...)
}

// populateStuckPaneTails captures the trailing pane lines concurrently for live
// tabs belonging to stuck_agent blocker cards. Capture failures or timeouts
// leave PaneTail empty and never fail GET /api/plans/{id}.
func (s *Server) populateStuckPaneTails(ctx context.Context, detail *planDetail, tabs map[string][]planTab) {
	stuckKeys := make(map[string]bool)
	for _, card := range detail.ClearQueue {
		if card.Type == planmachine.BlockerStuckAgent {
			stuckKeys[card.Key] = true
		}
	}
	if len(stuckKeys) == 0 {
		return
	}

	type captureTarget struct {
		issueIdx   int
		tabIdx     int
		server     string
		paneID     string
		gridTermID uint64
	}
	var targets []captureTarget
	for i, iss := range detail.Issues {
		if !stuckKeys[iss.Identifier] {
			continue
		}
		issueTabs := tabs[iss.Identifier]
		for j, tab := range issueTabs {
			if tab.gridTermID != 0 {
				targets = append(targets, captureTarget{
					issueIdx:   i,
					tabIdx:     j,
					server:     tab.view.Server,
					paneID:     tab.view.TabID,
					gridTermID: tab.gridTermID,
				})
				continue
			}
			if tab.window == nil {
				continue
			}
			paneID, ok := activePaneID(*tab.window)
			if !ok {
				continue
			}
			targets = append(targets, captureTarget{
				issueIdx: i,
				tabIdx:   j,
				server:   tab.view.Server,
				paneID:   paneID,
			})
		}
	}
	if len(targets) == 0 {
		return
	}

	results := make([]string, len(targets))
	slots := make(chan struct{}, planWorkspaceReads)
	var wg sync.WaitGroup
	for idx, target := range targets {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			cctx, cancel := context.WithTimeout(ctx, stuckPaneCaptureTimeout)
			defer cancel()
			var (
				raw string
				err error
			)
			if target.gridTermID != 0 && s.plans.capturePane == nil {
				if sv := s.getGridService(); sv != nil {
					if capResp, cerr := sv.CaptureTerminal(cctx, gridpages.CaptureTerminalReq{
						TabID: target.paneID,
						Lines: stuckPaneTailLines,
					}); cerr == nil {
						raw = capResp.Content
					} else {
						err = cerr
					}
				}
			} else {
				raw, err = s.planCapturePane(cctx, target.paneID, stuckPaneTailLines, target.server)
			}
			if err != nil {
				s.logger.Warn("stuck_agent pane tail capture failed",
					"server", target.server, "pane", target.paneID, "err", err)
				return
			}
			if trimmed := tailLines(raw, stuckPaneTailLines); trimmed != "" {
				results[idx] = trimmed
			}
		}()
	}
	wg.Wait()

	for idx, target := range targets {
		if results[idx] != "" {
			detail.Issues[target.issueIdx].Tabs[target.tabIdx].PaneTail = results[idx]
		}
	}
}

func planIssue(iss linear.Issue, policy linear.ProjectPolicy, ci linear.ClassifiedIssue) planIssueView {
	effMode := ci.EffectiveMode
	modeSource := ci.ModeSource
	if effMode == "" && modeSource == "" {
		effMode, modeSource = linear.ResolveExecutionMode(iss, policy)
	}
	var createdAt *time.Time
	if !iss.CreatedAt.IsZero() {
		t := iss.CreatedAt
		createdAt = &t
	}
	var startedAt *time.Time
	if iss.StartedAt != nil && !iss.StartedAt.IsZero() {
		t := *iss.StartedAt
		startedAt = &t
	}
	var completedAt *time.Time
	if iss.CompletedAt != nil && !iss.CompletedAt.IsZero() {
		t := *iss.CompletedAt
		completedAt = &t
	}
	return planIssueView{
		Identifier:          iss.Identifier,
		Title:               iss.Title,
		URL:                 iss.URL,
		Description:         iss.Description,
		Kind:                iss.Kind,
		ExecutionMode:       effMode,
		ExecutionModeSource: modeSource,
		Actor:               iss.Actor,
		Repo:                iss.Repo,
		Mode:                iss.Mode,
		MilestoneID:         iss.MilestoneID,
		MilestoneName:       iss.MilestoneName,
		ParentKey:           iss.ParentKey,
		HasSubIssues:        iss.HasSubIssues,
		StateName:           iss.StateName,
		CanonicalState:      iss.CanonicalState,
		SupersededBy:        linear.ExtractSupersededBy(iss),
		CreatedAt:           createdAt,
		StartedAt:           startedAt,
		CompletedAt:         completedAt,
		UpdatedAt:           iss.UpdatedAt,
		Bucket:              ci.Bucket,
		UnlockCount:         ci.UnlockCount,
		Reason:              ci.Reason,
		Explanation:         ci.Explanation,
		Blocks:              append([]string{}, iss.Blocks...),
		BlockedBy:           append([]string{}, iss.BlockedBy...),
		Related:             append([]string{}, iss.Related...),
		UnmetBlockers:       append([]string{}, ci.UnmetBlockers...),
		CanceledBlockers:    append([]string{}, ci.CanceledBlockers...),
		Result:              iss.Result,
		Tabs:                []planTabView{},
		RepoRecovery:        planmachine.ExtractRepoRecovery(iss),
	}
}

// planTab is a live tab linked to an issue, with the joined window state.
type planTab struct {
	view       planTabView
	window     *tmux.WindowInfo
	gridTermID uint64
	gridCwd    string
}

// workspaceTabs is one read of a workspace's plan tabs by issue key. A
// workspace that cannot be listed is unlisted and has none; one whose window
// state cannot be read in full is unread and keeps its tabs, with whatever
// state was read.
type workspaceTabs struct {
	tabs             map[string][]planTab
	unlisted, unread bool
}

// readWorkspaceTabs reads the workspaces concurrently; result i is workspace i.
func (s *Server) readWorkspaceTabs(ctx context.Context, workspaces []string) []workspaceTabs {
	reads := make([]workspaceTabs, len(workspaces))
	s.eachWorkspace(ctx, workspaces, func(ctx context.Context, i int, server string) {
		reads[i] = s.readPlanTabs(ctx, server)
	})
	return reads
}

func (s *Server) readPlanTabs(ctx context.Context, server string) workspaceTabs {
	if s.useGridPlans() && s.plans.issueWindows == nil {
		return s.readGridPlanTabs(ctx, server)
	}
	read := workspaceTabs{tabs: map[string][]planTab{}}
	stamped, err := s.planIssueWindows(ctx, server)
	if err != nil {
		s.logger.Warn("plan tabs unreadable", "server", server, "err", err)
		read.unlisted = true
		return read
	}
	if len(stamped) == 0 {
		return read
	}
	windows, err := s.windowsByID(ctx, server)
	if err == nil {
		err = tabStateGap(stamped, windows)
	}
	if err != nil {
		s.logger.Warn("plan tab state unreadable", "server", server, "err", err)
		read.unread = true
	}
	for _, w := range stamped {
		tab := planTab{
			view:   planTabView{Server: server, Session: w.Session, WindowID: w.WindowID, Name: w.Name},
			window: windows[w.WindowID],
		}
		if tab.window != nil {
			tab.view.AgentState = tab.window.AgentState
			tab.view.IdleDuration = tab.window.AgentIdleDuration
		}
		read.tabs[w.IssueKey] = append(read.tabs[w.IssueKey], tab)
	}
	return read
}

func (s *Server) readGridPlanTabs(ctx context.Context, workspace string) workspaceTabs {
	read := workspaceTabs{tabs: map[string][]planTab{}}
	sv := s.getGridService()
	if sv == nil {
		read.unlisted = true
		return read
	}
	pb := s.PlanBindingsService()
	var links []gridv2.PlanIssueLink
	if pb != nil {
		if resp, err := pb.List(ctx); err == nil {
			links = resp.IssueLinks
		}
	}
	rec, rerr := sv.ReconcileWorkspace(ctx)
	if rerr != nil || rec.StoreState != gridv2.StoreOK {
		s.logger.Warn("grid plan tab reconcile incomplete", "workspace", workspace, "err", rerr)
		read.unread = true
		if len(links) == 0 {
			return read
		}
	}
	bindings, _ := sv.Store().ReadAllTerminalBindings(ctx)

	// Collect issue -> tab links from plan_issue_links plus Tab.PlanIssue stamps.
	type issueTabRef struct {
		issueKey string
		tabID    string
	}
	seen := map[issueTabRef]bool{}
	var refs []issueTabRef
	for _, l := range links {
		key := issueTabRef{issueKey: l.IssueKey, tabID: l.TabID}
		if !seen[key] {
			seen[key] = true
			refs = append(refs, key)
		}
	}
	if rerr == nil {
		for _, tab := range rec.Workspace.Tabs {
			if tab.PlanIssue == "" {
				continue
			}
			key := issueTabRef{issueKey: tab.PlanIssue, tabID: tab.ID}
			if !seen[key] {
				seen[key] = true
				refs = append(refs, key)
			}
		}
	}
	if len(refs) == 0 {
		return read
	}

	hostID := rec.Workspace.HostID
	if hostID == "" {
		hostID = workspace
	}
	nowUnix := s.now().Unix()
	for _, ref := range refs {
		tab, ok := rec.Workspace.Tabs[ref.tabID]
		if !ok {
			continue
		}
		var term *gridv2.ReconciledTerminal
		if rerr == nil && rec.Tabs != nil {
			if rt, rok := rec.Tabs[tab.ID]; rok {
				term = rt.Terminal
			}
		}
		tabURL := tab.Address().Display()
		view := planTabView{
			Server:    hostID,
			Session:   hostID,
			WindowID:  tab.ID,
			Workspace: hostID,
			TabID:     tab.ID,
			URL:       tabURL,
			Name:      gridv2.ResolveTabDisplayTitle(tab, term),
		}
		cwd := ""
		if tab.Terminal != nil && tab.Terminal.Spawn != nil {
			cwd = tab.Terminal.Spawn.Cwd
		}
		var termID uint64
		if b, bok := bindings[tab.ID]; bok {
			termID = b.TerminalID
		}
		if rerr == nil && rec.Tabs != nil {
			if rt, rok := rec.Tabs[tab.ID]; rok && rt.Terminal != nil {
				if rt.Terminal.Cwd != "" {
					cwd = rt.Terminal.Cwd
				}
				if rt.Terminal.Agent != nil {
					view.AgentState = mapGridAgentState(rt.Terminal.Agent.State)
					if rt.Terminal.Agent.StateAt > 0 && nowUnix >= rt.Terminal.Agent.StateAt {
						view.IdleDuration = tmux.FormatAgentDuration(nowUnix - rt.Terminal.Agent.StateAt)
					}
				}
			}
		}
		read.tabs[ref.issueKey] = append(read.tabs[ref.issueKey], planTab{
			view:       view,
			gridTermID: termID,
			gridCwd:    cwd,
		})
	}
	return read
}

func mapGridAgentState(raw string) tmux.AgentState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "working", "busy", "running":
		return tmux.AgentStateActive
	default:
		return tmux.ParseAgentState(strings.ToLower(strings.TrimSpace(raw)))
	}
}

// planTabs merges the plan tabs of the workspaces, in their order, and names
// those that were unlisted or unread.
func (s *Server) planTabs(ctx context.Context, workspaces []string) (tabs map[string][]planTab, unlisted, unread []string) {
	tabs = map[string][]planTab{}
	for i, read := range s.readWorkspaceTabs(ctx, workspaces) {
		if read.unlisted {
			unlisted = append(unlisted, workspaces[i])
		}
		if read.unread {
			unread = append(unread, workspaces[i])
		}
		for key, found := range read.tabs {
			tabs[key] = append(tabs[key], found...)
		}
	}
	return tabs, unlisted, unread
}

// tabStateGap reports a listed tab whose window state is missing. tmux helpers
// return most failed reads as an empty result rather than an error, so an
// absent window or one with no pane was not read. A window that closed between
// the two reads looks the same until the next listing drops it.
func tabStateGap(stamped []tmux.PlanIssueWindow, windows map[string]*tmux.WindowInfo) error {
	for _, w := range stamped {
		if state := windows[w.WindowID]; state == nil || len(state.Panes) == 0 {
			return fmt.Errorf("no window state for tab %s", w.WindowID)
		}
	}
	return nil
}

func (s *Server) windowsByID(ctx context.Context, server string) (map[string]*tmux.WindowInfo, error) {
	sessions, err := s.sessions.FetchSessions(ctx, server)
	if err != nil {
		return nil, err
	}
	out := map[string]*tmux.WindowInfo{}
	for si := range sessions {
		for wi := range sessions[si].Windows {
			w := &sessions[si].Windows[wi]
			out[w.WindowID] = w
		}
	}
	return out, nil
}

// planIssuePRForMode resolves an issue's PR without running gh: the PR
// already derived for a live tab, else a cached PR naming the issue key.
// snapshot supplies the freshest status for the URL.
//
// A tab's PR counts only for a PR-producing mode in a linked worktree: a tab in
// the repo checkout, such as a chart tab, carries whatever PR that checkout's
// branch has.
func planIssuePRForMode(key string, mode linear.ExecutionMode, tabs []planTab, prs planPRSource, snapshot map[string]prstatus.PRStatus) *planPRView {
	var view *planPRView
	for _, tab := range tabs {
		if !linear.IsPRProducingMode(mode) {
			continue
		}
		if tab.window != nil {
			if !gitinfo.IsLinkedWorktree(tab.window.GitRoot) {
				continue
			}
			if view = windowPR(tab.window); view != nil {
				break
			}
			continue
		}
		if tab.gridCwd != "" {
			if view = gridTabPR(tab.gridCwd); view != nil {
				break
			}
		}
	}
	if view == nil {
		if prs == nil {
			return nil
		}
		st, ok := prs.FindByIssueKey(key)
		if !ok {
			return nil
		}
		view = &planPRView{
			Number:      st.Number,
			URL:         st.URL,
			State:       st.State,
			IsDraft:     st.IsDraft,
			Checks:      st.Checks,
			Review:      st.ReviewDecision,
			BaseRefName: st.BaseRefName,
		}
	}
	if st, ok := snapshot[view.URL]; ok {
		view.State, view.IsDraft, view.Checks, view.Review = st.State, st.IsDraft, st.Checks, st.ReviewDecision
		if st.BaseRefName != "" {
			view.BaseRefName = st.BaseRefName
		}
	}
	return view
}

func gridTabPR(cwd string) *planPRView {
	gitRoot := config.FindGitRoot(cwd)
	if !gitinfo.IsLinkedWorktree(gitRoot) {
		return nil
	}
	fabSt := fabstatus.NewMemo().Derive(cwd)
	for i := len(fabSt.PRURLs) - 1; i >= 0; i-- {
		rawURL := fabSt.PRURLs[i]
		_, number, ok := prstatus.PRRepoAndNumberFromURL(rawURL)
		if !ok {
			continue
		}
		prstatus.RegisterURL(rawURL)
		view := &planPRView{Number: number, URL: rawURL}
		if br, resolved := prstatus.SnapshotURLPR(rawURL); resolved && br != nil {
			if br.URL != "" {
				view.URL = br.URL
			}
			if br.Number > 0 {
				view.Number = br.Number
			}
			view.State = prstatus.MapBranchState(br.State)
			view.IsDraft = br.IsDraft
		}
		return view
	}
	bctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if branch := gitinfo.ResolveBranches(bctx, []string{gitRoot})[gitRoot]; branch != "" {
		prstatus.Register(gitRoot, branch)
		if br, ok := prstatus.SnapshotBranchPR(gitRoot, branch); ok && br != nil && br.URL != "" && br.Number > 0 {
			return &planPRView{
				Number:  br.Number,
				URL:     br.URL,
				State:   prstatus.MapBranchState(br.State),
				IsDraft: br.IsDraft,
			}
		}
	}
	return nil
}

func windowPR(w *tmux.WindowInfo) *planPRView {
	if w == nil || w.PrURL == nil || *w.PrURL == "" {
		return nil
	}
	view := &planPRView{URL: *w.PrURL, State: w.PrState, IsDraft: w.PrIsDraft}
	if w.PrNumber != nil {
		view.Number = *w.PrNumber
	}
	return view
}
