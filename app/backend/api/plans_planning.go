package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"grid/internal/linear"
	"grid/internal/validate"
)

type cachedSchemaPlanningClient struct {
	linear.PlanningClient
	base PlanLinear
	s    *Server
}

func (c cachedSchemaPlanningClient) GetTeamSchema(ctx context.Context, teamID string) (linear.TeamSchema, error) {
	return planAnswerClient{c.base, c.s}.GetTeamSchema(ctx, teamID)
}

func (s *Server) planningClientAdapter(client PlanLinear) (linear.PlanningClient, bool) {
	pc, ok := client.(linear.PlanningClient)
	if !ok {
		return nil, false
	}
	return cachedSchemaPlanningClient{PlanningClient: pc, base: client, s: s}, true
}

func (s *Server) writePlanningError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, linear.ErrAmbiguousAccount):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":     err.Error(),
			"code":      "ambiguous_account",
			"exit_code": 2,
		})
	case errors.Is(err, linear.ErrPlanningInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, linear.ErrPlanningNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		s.writePlanError(w, err)
	}
}

func (s *Server) resolvePlanningAccountParam(w http.ResponseWriter, r *http.Request, bodyAccount string) (string, bool) {
	explicitOrg, ok := planAccountParam(w, r)
	if !ok {
		return "", false
	}
	if bodyAcct := strings.ToLower(strings.TrimSpace(bodyAccount)); bodyAcct != "" {
		if msg := validate.ValidateOrgSlug(bodyAcct); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return "", false
		}
		if explicitOrg != "" && explicitOrg != bodyAcct {
			writeError(w, http.StatusBadRequest, "conflicting account in query and body")
			return "", false
		}
		explicitOrg = bodyAcct
	}
	return explicitOrg, true
}

func (s *Server) resolveAccountPlanningClient(ctx context.Context, explicitOrg string) (string, PlanLinear, error) {
	if !s.useMultiAccountLinear() {
		c, err := s.planClient()
		return "", c, err
	}
	store, err := s.linearAccountStore()
	if err != nil {
		return "", nil, err
	}
	accounts, err := store.ResolveAccounts()
	if err != nil {
		return "", nil, err
	}
	router, err := s.linearRouter()
	if err != nil {
		return "", nil, err
	}
	if explicitOrg != "" {
		c, cerr := router.ClientForAccount(explicitOrg)
		return explicitOrg, c, cerr
	}
	switch len(accounts) {
	case 0:
		return "", nil, linear.ErrNoAPIKey
	case 1:
		key := accounts[0].Metadata.OrgSlug
		c, cerr := router.ClientForAccount(key)
		return key, c, cerr
	default:
		orgs := make([]string, 0, len(accounts))
		for _, a := range accounts {
			orgs = append(orgs, a.Metadata.OrgSlug)
		}
		slices.Sort(orgs)
		return "", nil, &linear.AmbiguousAccountError{Target: "account", Orgs: orgs}
	}
}

func (s *Server) targetAccountInfo(accountKey string) linear.TargetAccountInfo {
	orgSlug, orgName := s.planOrgInfo(accountKey, "")
	if orgSlug == "" {
		orgSlug = accountKey
	}
	return linear.TargetAccountInfo{Account: orgSlug, OrgName: orgName}
}

func parseOptionalPlanOrUnderscore(w http.ResponseWriter, r *http.Request) (string, bool) {
	rawID := strings.TrimSpace(chi.URLParam(r, "id"))
	if rawID == "" || rawID == "_" {
		return "_", true
	}
	return planIDParam(w, r)
}

func (s *Server) invalidatePlanRefs(accountKey string, slugs ...string) {
	seen := make(map[string]bool, len(slugs))
	var notify []string
	for _, raw := range slugs {
		slug := linear.ExtractProjectSlug(raw)
		if slug == "" || slug == "_" || seen[slug] {
			continue
		}
		seen[slug] = true
		s.invalidatePlanCache(accountKey, slug)
		notify = append(notify, slug)
	}
	if len(notify) == 0 {
		s.invalidatePlanCache(accountKey, "")
		return
	}
	s.NotifyPlansChanged(notify...)
}

func lockPairSorted(locks *keyedLocks, a, b string) func() {
	if a == b {
		return locks.lock("issue:" + a)
	}
	first, second := a, b
	if second < first {
		first, second = second, first
	}
	u1 := locks.lock("issue:" + first)
	u2 := locks.lock("issue:" + second)
	return func() {
		u2()
		u1()
	}
}

// --- POST /api/plans/projects/create ---

type planProjectCreateBody struct {
	Name        string `json:"name"`
	Team        string `json:"team,omitempty"`
	Description string `json:"description,omitempty"`
	Content     string `json:"content,omitempty"`
	Status      string `json:"status,omitempty"`
	Authority   string `json:"authority,omitempty"`
	MergeMode   string `json:"merge_mode,omitempty"`
	ReviewCap   *int   `json:"review_cap,omitempty"`
	DefaultRepo string `json:"default_repo,omitempty"`
	BaseBranch  string `json:"base_branch,omitempty"`
	NoLink      bool   `json:"no_link,omitempty"`
	Account     string `json:"account,omitempty"`
	DryRun      bool   `json:"dry_run,omitempty"`
}

func (s *Server) handlePlanProjectCreate(w http.ResponseWriter, r *http.Request) {
	var body planProjectCreateBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	explicitOrg, ok := s.resolvePlanningAccountParam(w, r, body.Account)
	if !ok {
		return
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveAccountPlanningClient(ctx, explicitOrg)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	pc, pok := s.planningClientAdapter(client)
	if !pok {
		writeError(w, http.StatusNotImplemented, "linear client does not support project creation")
		return
	}

	res, err := linear.PlanProjectCreate(ctx, pc, linear.ProjectCreateWorkflowInput{
		Name:        body.Name,
		Team:        body.Team,
		Description: body.Description,
		Content:     body.Content,
		Status:      body.Status,
		Authority:   body.Authority,
		MergeMode:   body.MergeMode,
		ReviewCap:   body.ReviewCap,
		DefaultRepo: body.DefaultRepo,
		BaseBranch:  body.BaseBranch,
		NoLink:      body.NoLink,
		DryRun:      body.DryRun,
		Account:     s.targetAccountInfo(accountKey),
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if !res.DryRun && res.Project != nil {
		s.invalidatePlanRefs(accountKey, res.Project.SlugID)
	}
	writeJSON(w, http.StatusOK, res)
}

// --- GET /api/plans/{id}/milestones ---

type planMilestonesListResponse struct {
	Target      linear.TargetContext      `json:"target"`
	ProjectSlug string                    `json:"project_slug"`
	ProjectName string                    `json:"project_name"`
	Milestones  []linear.ProjectMilestone `json:"milestones"`
}

func (s *Server) handlePlanMilestonesList(w http.ResponseWriter, r *http.Request) {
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

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	pc, pok := s.planningClientAdapter(client)
	if !pok {
		writeError(w, http.StatusNotImplemented, "linear client does not support milestones")
		return
	}
	proj, milestones, err := pc.ListProjectMilestones(ctx, ref.SlugID)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if milestones == nil {
		milestones = []linear.ProjectMilestone{}
	}
	writeJSON(w, http.StatusOK, planMilestonesListResponse{
		Target:      linear.ProjectTargetContext(ctx, pc, s.targetAccountInfo(accountKey), proj),
		ProjectSlug: proj.SlugID,
		ProjectName: proj.Name,
		Milestones:  milestones,
	})
}

// --- POST /api/plans/{id}/milestones/create ---

type planMilestoneCreateBody struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	TargetDate  string   `json:"target_date,omitempty"`
	SortOrder   *float64 `json:"sort_order,omitempty"`
	Account     string   `json:"account,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
}

func (s *Server) handlePlanMilestoneCreate(w http.ResponseWriter, r *http.Request) {
	slug, ok := planIDParam(w, r)
	if !ok {
		return
	}
	var body planMilestoneCreateBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	explicitOrg, ok := s.resolvePlanningAccountParam(w, r, body.Account)
	if !ok {
		return
	}
	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	pc, pok := s.planningClientAdapter(client)
	if !pok {
		writeError(w, http.StatusNotImplemented, "linear client does not support milestones")
		return
	}
	if !body.DryRun {
		unlock := s.plans.locks.lock("milestones:" + cmp.Or(ref.SlugID, slug))
		defer unlock()
	}

	res, err := linear.PlanMilestoneCreate(ctx, pc, linear.MilestoneCreateWorkflowInput{
		ProjectRef:  ref.SlugID,
		Name:        body.Name,
		Description: body.Description,
		TargetDate:  body.TargetDate,
		SortOrder:   body.SortOrder,
		DryRun:      body.DryRun,
		Account:     s.targetAccountInfo(accountKey),
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if !res.DryRun && res.Created {
		s.invalidatePlanRefs(accountKey, res.Target.ProjectSlug)
	}
	writeJSON(w, http.StatusOK, res)
}

// --- POST /api/plans/{id}/milestones/assign ---

type planMilestoneAssignBody struct {
	Issues    []string `json:"issues"`
	Milestone string   `json:"milestone,omitempty"`
	Clear     bool     `json:"clear,omitempty"`
	Account   string   `json:"account,omitempty"`
	DryRun    bool     `json:"dry_run,omitempty"`
}

func (s *Server) handlePlanMilestoneAssign(w http.ResponseWriter, r *http.Request) {
	rawID, ok := parseOptionalPlanOrUnderscore(w, r)
	if !ok {
		return
	}
	var body planMilestoneAssignBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	explicitOrg, ok := s.resolvePlanningAccountParam(w, r, body.Account)
	if !ok {
		return
	}
	if len(body.Issues) == 0 {
		writeError(w, http.StatusBadRequest, "at least one issue key is required")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, strings.ToUpper(strings.TrimSpace(body.Issues[0])))
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	pc, pok := s.planningClientAdapter(client)
	if !pok {
		writeError(w, http.StatusNotImplemented, "linear client does not support milestone assignment")
		return
	}
	if !body.DryRun && rawID != "_" {
		unlock := s.plans.locks.lock("milestones:" + linear.ExtractProjectSlug(rawID))
		defer unlock()
	}

	res, err := linear.PlanMilestoneAssign(ctx, pc, linear.MilestoneAssignWorkflowInput{
		ProjectRef: rawID,
		Issues:     body.Issues,
		Milestone:  body.Milestone,
		Clear:      body.Clear,
		DryRun:     body.DryRun,
		Account:    s.targetAccountInfo(accountKey),
		OnMutated: func(slugs ...string) {
			s.invalidatePlanRefs(accountKey, slugs...)
		},
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- POST /api/plans/{id}/issues/{key}/{duplicate,supersede} ---

type planIssueConsolidateBody struct {
	Target          string `json:"target"`
	Reason          string `json:"reason,omitempty"`
	NoPreserveLinks bool   `json:"no_preserve_links,omitempty"`
	Account         string `json:"account,omitempty"`
	DryRun          bool   `json:"dry_run,omitempty"`
}

func (s *Server) handlePlanIssueDuplicate(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueConsolidate(w, r, linear.ConsolidationModeDuplicate)
}

func (s *Server) handlePlanIssueSupersede(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueConsolidate(w, r, linear.ConsolidationModeSupersede)
}

func (s *Server) handlePlanIssueConsolidate(w http.ResponseWriter, r *http.Request, mode linear.ConsolidationMode) {
	rawID, ok := parseOptionalPlanOrUnderscore(w, r)
	if !ok {
		return
	}
	sourceKey := strings.ToUpper(strings.TrimSpace(chi.URLParam(r, "key")))
	if msg := validate.ValidateIssueKey(sourceKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var body planIssueConsolidateBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	explicitOrg, ok := s.resolvePlanningAccountParam(w, r, body.Account)
	if !ok {
		return
	}
	targetKey := strings.ToUpper(strings.TrimSpace(body.Target))
	if msg := validate.ValidateIssueKey(targetKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, sourceKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	pc, pok := s.planningClientAdapter(client)
	if !pok {
		writeError(w, http.StatusNotImplemented, "linear client does not support issue consolidation")
		return
	}
	if !body.DryRun {
		defer lockPairSorted(&s.plans.locks, sourceKey, targetKey)()
	}

	res, err := linear.PlanIssueConsolidate(ctx, pc, linear.IssueConsolidateWorkflowInput{
		ProjectRef:      rawID,
		Mode:            mode,
		SourceKey:       sourceKey,
		TargetKey:       targetKey,
		Reason:          body.Reason,
		NoPreserveLinks: body.NoPreserveLinks,
		DryRun:          body.DryRun,
		Account:         s.targetAccountInfo(accountKey),
		OnMutated: func(slugs ...string) {
			s.invalidatePlanRefs(accountKey, append([]string{rawID}, slugs...)...)
		},
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- POST /api/plans/{id}/issues/{key}/{relate,unrelate} ---

type planIssueRelateBody struct {
	Target  string `json:"target"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

func (s *Server) handlePlanIssueRelate(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueRelateEdge(w, r, true)
}

func (s *Server) handlePlanIssueUnrelate(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueRelateEdge(w, r, false)
}

func (s *Server) handlePlanIssueRelateEdge(w http.ResponseWriter, r *http.Request, add bool) {
	rawID, ok := parseOptionalPlanOrUnderscore(w, r)
	if !ok {
		return
	}
	issueAKey := strings.ToUpper(strings.TrimSpace(chi.URLParam(r, "key")))
	if msg := validate.ValidateIssueKey(issueAKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var body planIssueRelateBody
	if !decodePlanBodyStrict(w, r, &body, false) {
		return
	}
	explicitOrg, ok := s.resolvePlanningAccountParam(w, r, body.Account)
	if !ok {
		return
	}
	issueBKey := strings.ToUpper(strings.TrimSpace(body.Target))
	if msg := validate.ValidateIssueKey(issueBKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, issueAKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	pc, pok := s.planningClientAdapter(client)
	if !pok {
		writeError(w, http.StatusNotImplemented, "linear client does not support related issue links")
		return
	}
	if !body.DryRun {
		defer lockPairSorted(&s.plans.locks, issueAKey, issueBKey)()
	}

	res, err := linear.PlanIssueRelateEdge(ctx, pc, linear.IssueRelateWorkflowInput{
		Add:       add,
		IssueKey:  issueAKey,
		TargetKey: issueBKey,
		DryRun:    body.DryRun,
		Account:   s.targetAccountInfo(accountKey),
		OnMutated: func(slugs ...string) {
			s.invalidatePlanRefs(accountKey, append([]string{rawID}, slugs...)...)
		},
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
