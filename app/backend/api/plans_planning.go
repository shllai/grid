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

	"github.com/go-chi/chi/v5"

	"grid/internal/linear"
	"grid/internal/planmachine"
	"grid/internal/validate"
)

type planPlanningWriter interface {
	PlanLinear
	ListTeams(ctx context.Context) ([]linear.TeamRef, error)
	Viewer(ctx context.Context) (linear.Viewer, error)
	CreateProject(ctx context.Context, in linear.CreateProjectInput) (linear.Project, error)
	ResolveProjectStatusID(ctx context.Context, statusType linear.ProjectStatusType) (string, error)
	EnsureProjectLabel(ctx context.Context, name, color string) (linear.ProjectLabel, bool, error)
	ListProjectMilestones(ctx context.Context, projectIDOrSlug string) (linear.Project, []linear.ProjectMilestone, error)
	CreateProjectMilestone(ctx context.Context, in linear.CreateProjectMilestoneInput) (linear.ProjectMilestone, error)
	UpdateIssueMilestone(ctx context.Context, issueID string, milestoneID *string) (linear.Issue, error)
	CreateRelatedRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	CreateDuplicateRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	DeleteRelation(ctx context.Context, relationID string) error
}

// --- Shared helpers for planning endpoints ---

func (s *Server) writePlanningError(w http.ResponseWriter, err error) {
	if errors.Is(err, linear.ErrAmbiguousAccount) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":     err.Error(),
			"code":      "ambiguous_account",
			"exit_code": 2,
		})
		return
	}
	s.writePlanError(w, err)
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

func (s *Server) buildTargetContext(ctx context.Context, client PlanLinear, accountKey, projectURL, teamKey, teamName, projectSlug, projectName string) linear.TargetContext {
	orgSlug, orgName := s.planOrgInfo(accountKey, projectURL)
	if orgSlug == "" && accountKey != "" {
		orgSlug = accountKey
	}
	if orgSlug == "" {
		if vClient, ok := client.(interface {
			Viewer(context.Context) (linear.Viewer, error)
		}); ok {
			if v, err := vClient.Viewer(ctx); err == nil && v.Organization != nil {
				orgSlug = v.Organization.URLKey
				orgName = v.Organization.Name
			}
		}
	}
	return linear.TargetContext{
		Account:     orgSlug,
		OrgName:     orgName,
		TeamKey:     teamKey,
		TeamName:    teamName,
		ProjectSlug: projectSlug,
		ProjectName: projectName,
	}
}

func (s *Server) targetForProject(ctx context.Context, client PlanLinear, accountKey string, proj linear.Project) linear.TargetContext {
	var teamKey, teamName string
	if len(proj.Teams) > 0 {
		teamKey = proj.Teams[0].Key
		teamName = proj.Teams[0].Name
	}
	return s.buildTargetContext(ctx, client, accountKey, proj.URL, teamKey, teamName, proj.SlugID, proj.Name)
}

func (s *Server) targetForIssue(ctx context.Context, client PlanLinear, accountKey string, iss linear.Issue) linear.TargetContext {
	return s.buildTargetContext(ctx, client, accountKey, iss.URL, iss.TeamKey, iss.TeamName, iss.ProjectSlug, iss.ProjectName)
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
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		s.invalidatePlanCache(accountKey, slug)
		notify = append(notify, slug)
	}
	if len(notify) == 0 {
		s.invalidatePlanCache(accountKey, "")
		s.NotifyPlansChanged("")
		return
	}
	s.NotifyPlansChanged(notify...)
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

type planProjectCreateResponse struct {
	DryRun         bool                 `json:"dry_run"`
	Target         linear.TargetContext `json:"target"`
	Project        *linear.Project      `json:"project,omitempty"`
	Linked         bool                 `json:"linked"`
	PlannedActions []string             `json:"planned_actions,omitempty"`
	Warnings       []string             `json:"warnings,omitempty"`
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
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "project name is required")
		return
	}
	if len(name) > 255 {
		writeError(w, http.StatusBadRequest, "project name exceeds maximum length of 255 characters")
		return
	}

	var statusType linear.ProjectStatusType
	if rawStatus := strings.TrimSpace(body.Status); rawStatus != "" {
		parsed, err := linear.ParseProjectStatusType(rawStatus)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		statusType = parsed
	}

	var patch linear.PolicyPatch
	hasPolicy := false
	if v := strings.TrimSpace(body.Authority); v != "" {
		patch.Authority = &v
		hasPolicy = true
	}
	if v := strings.TrimSpace(body.MergeMode); v != "" {
		patch.MergeMode = &v
		hasPolicy = true
	}
	if body.ReviewCap != nil {
		patch.ReviewCap = body.ReviewCap
		hasPolicy = true
	}
	if v := strings.TrimSpace(body.DefaultRepo); v != "" {
		patch.DefaultRepo = &v
		hasPolicy = true
	}
	if v := strings.TrimSpace(body.BaseBranch); v != "" {
		patch.BaseBranch = &v
		hasPolicy = true
	}
	if hasPolicy {
		if err := patch.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	content := body.Content
	if hasPolicy {
		content = linear.UpdateProjectPolicy(content, patch)
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveAccountPlanningClient(ctx, explicitOrg)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writer, wok := client.(planPlanningWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support project creation")
		return
	}

	teams, err := writer.ListTeams(ctx)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if len(teams) == 0 {
		writeError(w, http.StatusBadRequest, "no accessible Linear teams found")
		return
	}
	var team linear.TeamRef
	teamFlag := strings.TrimSpace(body.Team)
	if teamFlag == "" {
		if len(teams) > 1 {
			keys := make([]string, 0, len(teams))
			for _, t := range teams {
				keys = append(keys, t.Key)
			}
			writeError(w, http.StatusBadRequest, fmt.Sprintf("multiple Linear teams available (%s); pass team", strings.Join(keys, ", ")))
			return
		}
		team = teams[0]
	} else {
		found := false
		for _, t := range teams {
			if strings.EqualFold(t.Key, teamFlag) || t.ID == teamFlag {
				team = t
				found = true
				break
			}
		}
		if !found {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Linear team %q not found", teamFlag))
			return
		}
	}

	var statusID string
	if statusType != "" {
		statusID, err = writer.ResolveProjectStatusID(ctx, statusType)
		if err != nil {
			s.writePlanningError(w, err)
			return
		}
	}

	target := s.buildTargetContext(ctx, client, accountKey, "", team.Key, team.Name, "new", name)
	if body.DryRun {
		actions := []string{fmt.Sprintf("create Linear project %q in team %s (%s)", name, team.Key, team.Name)}
		if statusType != "" {
			actions = append(actions, fmt.Sprintf("set project status=%s", statusType))
		}
		if content != "" {
			actions = append(actions, "set project content / ## Policy")
		}
		if !body.NoLink {
			actions = append(actions, fmt.Sprintf("attach workspace project label %q", linear.PlanProjectLabel))
		}
		writeJSON(w, http.StatusOK, planProjectCreateResponse{
			DryRun:         true,
			Target:         target,
			Linked:         !body.NoLink,
			PlannedActions: actions,
		})
		return
	}

	var labelIDs []string
	var warnings []string
	linked := false
	if !body.NoLink {
		lbl, _, lerr := writer.EnsureProjectLabel(ctx, linear.PlanProjectLabel, linear.PlanProjectLabelColor)
		if lerr != nil {
			warnings = append(warnings, fmt.Sprintf("could not attach project label %q: %v", linear.PlanProjectLabel, lerr))
		} else if lbl.ID != "" {
			labelIDs = append(labelIDs, lbl.ID)
			linked = true
		}
	}

	proj, err := writer.CreateProject(ctx, linear.CreateProjectInput{
		Name:        name,
		TeamIDs:     []string{team.ID},
		Description: body.Description,
		Content:     content,
		StatusID:    statusID,
		LabelIDs:    labelIDs,
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}

	target = s.buildTargetContext(ctx, client, accountKey, proj.URL, team.Key, team.Name, proj.SlugID, proj.Name)
	s.invalidatePlanRefs(accountKey, proj.SlugID)
	writeJSON(w, http.StatusOK, planProjectCreateResponse{
		DryRun:   false,
		Target:   target,
		Project:  &proj,
		Linked:   linked,
		Warnings: warnings,
	})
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
	writer, wok := client.(planPlanningWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support milestones")
		return
	}
	proj, milestones, err := writer.ListProjectMilestones(ctx, ref.SlugID)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if milestones == nil {
		milestones = []linear.ProjectMilestone{}
	}
	writeJSON(w, http.StatusOK, planMilestonesListResponse{
		Target:      s.targetForProject(ctx, client, accountKey, proj),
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

type planMilestoneCreateResponse struct {
	DryRun         bool                    `json:"dry_run"`
	Target         linear.TargetContext    `json:"target"`
	Created        bool                    `json:"created"`
	Milestone      linear.ProjectMilestone `json:"milestone"`
	PlannedActions []string                `json:"planned_actions,omitempty"`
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
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "milestone name is required")
		return
	}
	targetDate := strings.TrimSpace(body.TargetDate)
	if targetDate != "" {
		if _, err := time.Parse("2006-01-02", targetDate); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid target_date %q (expected YYYY-MM-DD)", targetDate))
			return
		}
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, ref, client, err := s.resolvePlanClient(ctx, explicitOrg, slug)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writer, wok := client.(planPlanningWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support milestones")
		return
	}

	if !body.DryRun {
		unlock := s.plans.locks.lock("milestones:" + cmp.Or(ref.SlugID, slug))
		defer unlock()
	}

	proj, existing, err := writer.ListProjectMilestones(ctx, ref.SlugID)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	target := s.targetForProject(ctx, client, accountKey, proj)

	for _, m := range existing {
		if strings.EqualFold(strings.TrimSpace(m.Name), name) {
			writeJSON(w, http.StatusOK, planMilestoneCreateResponse{
				DryRun:    body.DryRun,
				Target:    target,
				Created:   false,
				Milestone: m,
			})
			return
		}
	}

	if body.DryRun {
		preview := linear.ProjectMilestone{
			Name:        name,
			Description: strings.TrimSpace(body.Description),
			TargetDate:  targetDate,
		}
		if body.SortOrder != nil {
			preview.SortOrder = *body.SortOrder
		}
		writeJSON(w, http.StatusOK, planMilestoneCreateResponse{
			DryRun:         true,
			Target:         target,
			Created:        true,
			Milestone:      preview,
			PlannedActions: []string{fmt.Sprintf("create milestone %q on project %s (%s)", name, proj.Name, proj.SlugID)},
		})
		return
	}

	ms, err := writer.CreateProjectMilestone(ctx, linear.CreateProjectMilestoneInput{
		ProjectID:   proj.ID,
		Name:        name,
		Description: body.Description,
		TargetDate:  targetDate,
		SortOrder:   body.SortOrder,
	})
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	s.invalidatePlanRefs(accountKey, proj.SlugID)
	writeJSON(w, http.StatusOK, planMilestoneCreateResponse{
		DryRun:    false,
		Target:    target,
		Created:   true,
		Milestone: ms,
	})
}

// --- POST /api/plans/{id}/milestones/assign ---

type planMilestoneAssignBody struct {
	Issues    []string `json:"issues"`
	Milestone string   `json:"milestone,omitempty"`
	Clear     bool     `json:"clear,omitempty"`
	Account   string   `json:"account,omitempty"`
	DryRun    bool     `json:"dry_run,omitempty"`
}

type planMilestoneAssignResponse struct {
	DryRun         bool                     `json:"dry_run"`
	Target         linear.TargetContext     `json:"target"`
	Milestone      *linear.ProjectMilestone `json:"milestone,omitempty"`
	Cleared        bool                     `json:"cleared,omitempty"`
	Updated        []string                 `json:"updated"`
	Skipped        []string                 `json:"skipped"`
	Changed        bool                     `json:"changed"`
	PlannedActions []string                 `json:"planned_actions,omitempty"`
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
	keys, err := normalizePlanEdgeKeys(body.Issues)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(keys) == 0 {
		writeError(w, http.StatusBadRequest, "at least one issue key is required")
		return
	}
	msQuery := strings.TrimSpace(body.Milestone)
	if (msQuery == "" && !body.Clear) || (msQuery != "" && body.Clear) {
		writeError(w, http.StatusBadRequest, "specify exactly one of milestone or clear")
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, keys[0])
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writer, wok := client.(planPlanningWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support milestone assignment")
		return
	}

	issues := make([]linear.Issue, 0, len(keys))
	for _, k := range keys {
		iss, gerr := client.GetIssue(ctx, k)
		if gerr != nil {
			s.writePlanningError(w, gerr)
			return
		}
		issues = append(issues, iss)
	}

	projectRef := rawID
	if projectRef == "_" {
		var inferredRef, inferredLabel string
		for _, iss := range issues {
			ref := cmp.Or(iss.ProjectSlug, iss.ProjectID)
			if ref == "" {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("issue %s has no Linear project; pass project id", iss.Identifier))
				return
			}
			if inferredRef == "" {
				inferredRef = ref
				inferredLabel = cmp.Or(iss.ProjectSlug, iss.ProjectName, iss.ProjectID)
			} else if iss.ProjectSlug != inferredRef && iss.ProjectID != inferredRef && ref != inferredRef {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("issues span multiple Linear projects (%s and %s); specify project id", inferredLabel, cmp.Or(iss.ProjectSlug, iss.ProjectName, iss.ProjectID)))
				return
			}
		}
		projectRef = inferredRef
	}

	proj, milestones, err := writer.ListProjectMilestones(ctx, projectRef)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if rawID != "_" {
		for _, iss := range issues {
			if (iss.ProjectID == "" && iss.ProjectSlug == "") || (iss.ProjectID != proj.ID && iss.ProjectSlug != proj.SlugID) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("issue %s is not in project %s", iss.Identifier, proj.SlugID))
				return
			}
		}
	}

	var resolvedMS *linear.ProjectMilestone
	if !body.Clear {
		for i := range milestones {
			if milestones[i].ID == msQuery || strings.EqualFold(milestones[i].Name, msQuery) {
				cp := milestones[i]
				resolvedMS = &cp
				break
			}
		}
		if resolvedMS == nil {
			s.writePlanningError(w, planErrorf(http.StatusNotFound, "milestone %q not found on project %s", msQuery, proj.SlugID))
			return
		}
	}

	target := s.targetForProject(ctx, client, accountKey, proj)
	if target.TeamKey == "" && len(issues) > 0 {
		target.TeamKey = issues[0].TeamKey
		target.TeamName = issues[0].TeamName
	}

	updated := []string{}
	skipped := []string{}
	var toMutate []linear.Issue
	var planned []string
	for _, iss := range issues {
		if body.Clear {
			if iss.MilestoneID == "" {
				skipped = append(skipped, iss.Identifier)
				continue
			}
			toMutate = append(toMutate, iss)
			updated = append(updated, iss.Identifier)
			planned = append(planned, fmt.Sprintf("clear milestone from %s", iss.Identifier))
			continue
		}
		if iss.MilestoneID == resolvedMS.ID {
			skipped = append(skipped, iss.Identifier)
			continue
		}
		toMutate = append(toMutate, iss)
		updated = append(updated, iss.Identifier)
		planned = append(planned, fmt.Sprintf("assign %s -> milestone %s (%s)", iss.Identifier, resolvedMS.Name, resolvedMS.ID))
	}

	if body.DryRun {
		writeJSON(w, http.StatusOK, planMilestoneAssignResponse{
			DryRun:         true,
			Target:         target,
			Milestone:      resolvedMS,
			Cleared:        body.Clear,
			Updated:        updated,
			Skipped:        skipped,
			Changed:        len(toMutate) > 0,
			PlannedActions: planned,
		})
		return
	}

	if len(toMutate) > 0 {
		unlock := s.plans.locks.lock("milestones:" + proj.SlugID)
		defer unlock()

		var msIDPtr *string
		if resolvedMS != nil {
			msIDPtr = &resolvedMS.ID
		}
		mutatedAny := false
		for _, iss := range toMutate {
			if _, uerr := writer.UpdateIssueMilestone(ctx, iss.ID, msIDPtr); uerr != nil {
				if mutatedAny {
					s.invalidatePlanRefs(accountKey, proj.SlugID)
				}
				s.writePlanningError(w, uerr)
				return
			}
			mutatedAny = true
		}
		s.invalidatePlanRefs(accountKey, proj.SlugID)
	}

	writeJSON(w, http.StatusOK, planMilestoneAssignResponse{
		DryRun:    false,
		Target:    target,
		Milestone: resolvedMS,
		Cleared:   body.Clear,
		Updated:   updated,
		Skipped:   skipped,
		Changed:   len(toMutate) > 0,
	})
}

// --- POST /api/plans/{id}/issues/{key}/{duplicate,supersede} ---

type planIssueConsolidateBody struct {
	Target          string `json:"target"`
	Reason          string `json:"reason,omitempty"`
	NoPreserveLinks bool   `json:"no_preserve_links,omitempty"`
	Account         string `json:"account,omitempty"`
	DryRun          bool   `json:"dry_run,omitempty"`
}

type planIssueConsolidateResponse struct {
	DryRun          bool                 `json:"dry_run"`
	Mode            string               `json:"mode"`
	Target          linear.TargetContext `json:"target"`
	Source          string               `json:"source"`
	Canonical       string               `json:"canonical"`
	State           string               `json:"state"`
	RelationID      string               `json:"relation_id,omitempty"`
	TargetCommentID string               `json:"target_comment_id,omitempty"`
	SourceCommentID string               `json:"source_comment_id,omitempty"`
	PreservedLinks  []string             `json:"preserved_links,omitempty"`
	Warnings        []string             `json:"warnings,omitempty"`
	Changed         bool                 `json:"changed"`
	PlannedActions  []string             `json:"planned_actions,omitempty"`
}

func (s *Server) handlePlanIssueDuplicate(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueConsolidate(w, r, "duplicate")
}

func (s *Server) handlePlanIssueSupersede(w http.ResponseWriter, r *http.Request) {
	s.handlePlanIssueConsolidate(w, r, "supersede")
}

func (s *Server) handlePlanIssueConsolidate(w http.ResponseWriter, r *http.Request, mode string) {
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
	if sourceKey == targetKey {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("cannot mark %s as %s of itself", sourceKey, mode))
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, sourceKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writer, wok := client.(planPlanningWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support issue consolidation")
		return
	}

	if !body.DryRun {
		first, second := sourceKey, targetKey
		if second < first {
			first, second = second, first
		}
		unlock1 := s.plans.locks.lock("issue:" + first)
		defer unlock1()
		unlock2 := s.plans.locks.lock("issue:" + second)
		defer unlock2()
	}

	sourceIss, err := client.GetIssue(ctx, sourceKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	if rawID != "_" {
		slug := linear.ExtractProjectSlug(rawID)
		if sourceIss.ProjectSlug != "" && sourceIss.ProjectSlug != slug && sourceIss.ProjectID != slug {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("issue %s is not in project %s", sourceIss.Identifier, slug))
			return
		}
	}
	targetIss, err := client.GetIssue(ctx, targetKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}

	schema, err := planAnswerClient{client, s}.GetTeamSchema(ctx, sourceIss.TeamID)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	var desiredState, desiredStateID string
	if mode == "duplicate" {
		if id, sok := schema.FindStateID(linear.StateDuplicate); sok {
			desiredState = linear.StateDuplicate
			desiredStateID = id
		}
	}
	if desiredStateID == "" {
		id, sok := schema.FindStateID(linear.StateCanceled)
		if !sok {
			s.writePlanningError(w, &planmachine.MissingStateError{TeamKey: cmp.Or(schema.TeamKey, sourceIss.TeamKey), State: linear.StateCanceled})
			return
		}
		desiredState = linear.StateCanceled
		desiredStateID = id
	}

	var warnings []string
	if len(sourceIss.Blocks) > 0 {
		warnings = append(warnings, fmt.Sprintf("%s currently blocks %s; blocks edges were preserved in comments and NOT rewired automatically",
			sourceIss.Identifier, strings.Join(sourceIss.Blocks, ", ")))
	}

	var preservedLinks []string
	if !body.NoPreserveLinks {
		preservedLinks = linear.PreservedConsolidationURLs(sourceIss, targetIss)
	}

	targetPrefixURL := linear.ConsolidationTargetHeadingPrefix(mode, sourceIss.Identifier, sourceIss.URL)
	targetPrefixBare := linear.ConsolidationTargetHeadingPrefix(mode, sourceIss.Identifier, "")
	_, hasTargetComment := linear.HasCommentPrefix(targetIss.Comments, targetPrefixURL)
	if !hasTargetComment {
		_, hasTargetComment = linear.HasCommentPrefix(targetIss.Comments, targetPrefixBare)
	}
	needTargetComment := !body.NoPreserveLinks && !hasTargetComment

	var existingRelID string
	if mode == "duplicate" {
		for _, rel := range sourceIss.DuplicateRelationIDs {
			if rel.TargetID == targetIss.ID || strings.EqualFold(rel.TargetKey, targetIss.Identifier) {
				existingRelID = rel.ID
				break
			}
		}
	} else {
		for _, rel := range sourceIss.RelatedRelationIDs {
			if rel.TargetID == targetIss.ID || strings.EqualFold(rel.TargetKey, targetIss.Identifier) {
				existingRelID = rel.ID
				break
			}
		}
		if existingRelID == "" && slices.Contains(sourceIss.Related, targetIss.Identifier) {
			existingRelID = "existing"
		}
	}
	needRelation := existingRelID == ""

	sourcePrefixURL := linear.ConsolidationSourceHeadingPrefix(mode, targetIss.Identifier, targetIss.URL)
	sourcePrefixBare := linear.ConsolidationSourceHeadingPrefix(mode, targetIss.Identifier, "")
	_, hasSourceComment := linear.HasCommentPrefix(sourceIss.Comments, sourcePrefixURL)
	if !hasSourceComment {
		_, hasSourceComment = linear.HasCommentPrefix(sourceIss.Comments, sourcePrefixBare)
	}
	needSourceComment := !hasSourceComment

	needStateMove := sourceIss.StateID != desiredStateID && sourceIss.CanonicalState != desiredState

	targetCtx := s.targetForIssue(ctx, client, accountKey, sourceIss)
	var planned []string
	if needTargetComment {
		planned = append(planned, fmt.Sprintf("post link-preserving consolidation comment on %s (%d preserved link(s))", targetIss.Identifier, len(preservedLinks)))
	}
	if needRelation {
		relName := "duplicate"
		if mode == "supersede" {
			relName = "related"
		}
		planned = append(planned, fmt.Sprintf("create %s relation %s -> %s", relName, sourceIss.Identifier, targetIss.Identifier))
	}
	if needSourceComment {
		planned = append(planned, fmt.Sprintf("post audit comment on %s", sourceIss.Identifier))
	}
	if needStateMove {
		planned = append(planned, fmt.Sprintf("transition %s from %s to %s", sourceIss.Identifier, cmp.Or(sourceIss.StateName, sourceIss.CanonicalState), desiredState))
	}

	if body.DryRun {
		writeJSON(w, http.StatusOK, planIssueConsolidateResponse{
			DryRun:         true,
			Mode:           mode,
			Target:         targetCtx,
			Source:         sourceIss.Identifier,
			Canonical:      targetIss.Identifier,
			State:          desiredState,
			PreservedLinks: preservedLinks,
			Warnings:       warnings,
			Changed:        len(planned) > 0,
			PlannedActions: planned,
		})
		return
	}

	changed := false
	invalidateOnErr := func() {
		if changed {
			s.invalidatePlanRefs(accountKey, rawID, sourceIss.ProjectSlug, targetIss.ProjectSlug)
		}
	}

	var targetCommentID, sourceCommentID string
	relID := existingRelID
	if relID == "existing" {
		relID = ""
	}

	if needTargetComment {
		cmBody := linear.FormatConsolidationTargetComment(
			mode,
			sourceIss.Identifier,
			sourceIss.URL,
			sourceIss.Title,
			body.Reason,
			preservedLinks,
			sourceIss.Blocks,
			sourceIss.BlockedBy,
			sourceIss.Related,
		)
		cm, cerr := client.CreateComment(ctx, targetIss.ID, cmBody)
		if cerr != nil {
			invalidateOnErr()
			s.writePlanningError(w, cerr)
			return
		}
		targetCommentID = cm.ID
		changed = true
	}

	if needRelation {
		var rerr error
		if mode == "duplicate" {
			relID, rerr = writer.CreateDuplicateRelation(ctx, sourceIss.ID, targetIss.ID)
		} else {
			relID, rerr = writer.CreateRelatedRelation(ctx, sourceIss.ID, targetIss.ID)
		}
		if rerr != nil {
			invalidateOnErr()
			s.writePlanningError(w, rerr)
			return
		}
		changed = true
	}

	if needSourceComment {
		cmBody := linear.FormatConsolidationSourceComment(
			mode,
			targetIss.Identifier,
			targetIss.URL,
			targetIss.Title,
			body.Reason,
		)
		cm, cerr := client.CreateComment(ctx, sourceIss.ID, cmBody)
		if cerr != nil {
			invalidateOnErr()
			s.writePlanningError(w, cerr)
			return
		}
		sourceCommentID = cm.ID
		changed = true
	}

	if needStateMove {
		if _, serr := client.UpdateIssueState(ctx, sourceIss.ID, desiredStateID); serr != nil {
			invalidateOnErr()
			s.writePlanningError(w, serr)
			return
		}
		changed = true
	}

	if changed {
		s.invalidatePlanRefs(accountKey, rawID, sourceIss.ProjectSlug, targetIss.ProjectSlug)
	}

	writeJSON(w, http.StatusOK, planIssueConsolidateResponse{
		DryRun:          false,
		Mode:            mode,
		Target:          targetCtx,
		Source:          sourceIss.Identifier,
		Canonical:       targetIss.Identifier,
		State:           desiredState,
		RelationID:      relID,
		TargetCommentID: targetCommentID,
		SourceCommentID: sourceCommentID,
		PreservedLinks:  preservedLinks,
		Warnings:        warnings,
		Changed:         changed,
	})
}

// --- POST /api/plans/{id}/issues/{key}/{relate,unrelate} ---

type planIssueRelateBody struct {
	Target  string `json:"target"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

type planIssueRelateResponse struct {
	DryRun         bool                 `json:"dry_run"`
	Target         linear.TargetContext `json:"target"`
	Issue          string               `json:"issue"`
	RelatedIssue   string               `json:"related_issue"`
	RelationID     string               `json:"relation_id,omitempty"`
	RemovedIDs     []string             `json:"removed_ids,omitempty"`
	Removed        bool                 `json:"removed,omitempty"`
	Changed        bool                 `json:"changed"`
	PlannedActions []string             `json:"planned_actions,omitempty"`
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
	if issueAKey == issueBKey {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("cannot relate %s to itself", issueAKey))
		return
	}

	ctx, cancel := planContext(r, planWriteTimeout)
	defer cancel()

	accountKey, client, err := s.resolveIssueAccountClient(ctx, explicitOrg, rawID, issueAKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	writer, wok := client.(planPlanningWriter)
	if !wok {
		writeError(w, http.StatusNotImplemented, "linear client does not support related issue links")
		return
	}

	if !body.DryRun {
		first, second := issueAKey, issueBKey
		if second < first {
			first, second = second, first
		}
		unlock1 := s.plans.locks.lock("issue:" + first)
		defer unlock1()
		unlock2 := s.plans.locks.lock("issue:" + second)
		defer unlock2()
	}

	issA, err := client.GetIssue(ctx, issueAKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	issB, err := client.GetIssue(ctx, issueBKey)
	if err != nil {
		s.writePlanningError(w, err)
		return
	}
	targetCtx := s.targetForIssue(ctx, client, accountKey, issA)

	if add {
		var existingID string
		for _, rel := range issA.RelatedRelationIDs {
			if rel.TargetID == issB.ID || strings.EqualFold(rel.TargetKey, issB.Identifier) {
				existingID = rel.ID
				break
			}
		}
		alreadyRelated := existingID != "" || slices.Contains(issA.Related, issB.Identifier) || slices.Contains(issB.Related, issA.Identifier)
		if alreadyRelated {
			writeJSON(w, http.StatusOK, planIssueRelateResponse{
				DryRun:       body.DryRun,
				Target:       targetCtx,
				Issue:        issA.Identifier,
				RelatedIssue: issB.Identifier,
				RelationID:   existingID,
				Changed:      false,
			})
			return
		}
		if body.DryRun {
			writeJSON(w, http.StatusOK, planIssueRelateResponse{
				DryRun:         true,
				Target:         targetCtx,
				Issue:          issA.Identifier,
				RelatedIssue:   issB.Identifier,
				Changed:        true,
				PlannedActions: []string{fmt.Sprintf("create related link %s <-> %s", issA.Identifier, issB.Identifier)},
			})
			return
		}
		relID, rerr := writer.CreateRelatedRelation(ctx, issA.ID, issB.ID)
		if rerr != nil {
			s.writePlanningError(w, rerr)
			return
		}
		s.invalidatePlanRefs(accountKey, rawID, issA.ProjectSlug, issB.ProjectSlug)
		writeJSON(w, http.StatusOK, planIssueRelateResponse{
			DryRun:       false,
			Target:       targetCtx,
			Issue:        issA.Identifier,
			RelatedIssue: issB.Identifier,
			RelationID:   relID,
			Changed:      true,
		})
		return
	}

	seen := map[string]bool{}
	var relIDs []string
	collect := func(refs []linear.RelationRef, other linear.Issue) {
		for _, rel := range refs {
			if rel.ID == "" || seen[rel.ID] {
				continue
			}
			if rel.TargetID == other.ID || strings.EqualFold(rel.TargetKey, other.Identifier) {
				seen[rel.ID] = true
				relIDs = append(relIDs, rel.ID)
			}
		}
	}
	collect(issA.RelatedRelationIDs, issB)
	collect(issB.RelatedRelationIDs, issA)

	if len(relIDs) == 0 {
		writeJSON(w, http.StatusOK, planIssueRelateResponse{
			DryRun:       body.DryRun,
			Target:       targetCtx,
			Issue:        issA.Identifier,
			RelatedIssue: issB.Identifier,
			Removed:      false,
			Changed:      false,
		})
		return
	}
	if body.DryRun {
		writeJSON(w, http.StatusOK, planIssueRelateResponse{
			DryRun:         true,
			Target:         targetCtx,
			Issue:          issA.Identifier,
			RelatedIssue:   issB.Identifier,
			RemovedIDs:     relIDs,
			Removed:        true,
			Changed:        true,
			PlannedActions: []string{fmt.Sprintf("delete related link(s) %s <-> %s (%s)", issA.Identifier, issB.Identifier, strings.Join(relIDs, ", "))},
		})
		return
	}

	mutated := false
	for _, id := range relIDs {
		if derr := writer.DeleteRelation(ctx, id); derr != nil {
			if mutated {
				s.invalidatePlanRefs(accountKey, rawID, issA.ProjectSlug, issB.ProjectSlug)
			}
			s.writePlanningError(w, derr)
			return
		}
		mutated = true
	}
	s.invalidatePlanRefs(accountKey, rawID, issA.ProjectSlug, issB.ProjectSlug)
	writeJSON(w, http.StatusOK, planIssueRelateResponse{
		DryRun:       false,
		Target:       targetCtx,
		Issue:        issA.Identifier,
		RelatedIssue: issB.Identifier,
		RemovedIDs:   relIDs,
		Removed:      true,
		Changed:      true,
	})
}
