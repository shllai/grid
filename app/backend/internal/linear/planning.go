package linear

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"grid/internal/validate"
)

var (
	// ErrPlanningInvalidInput marks validation/usage failures in planning
	// workflows (HTTP 400 in api, exit code 2 in CLI).
	ErrPlanningInvalidInput = errors.New("invalid planning input")

	// ErrPlanningNotFound marks missing planning resources such as milestones or
	// workflow states (HTTP 404 in api, exit code 1 in CLI).
	ErrPlanningNotFound = errors.New("planning resource not found")
)

// PlanningError wraps a planning workflow error with ErrPlanningInvalidInput or
// ErrPlanningNotFound for consistent HTTP status and CLI exit-code mapping.
type PlanningError struct {
	Sentinel error
	Msg      string
}

func (e *PlanningError) Error() string { return e.Msg }
func (e *PlanningError) Unwrap() error { return e.Sentinel }

func planningInvalidInput(format string, args ...any) error {
	return &PlanningError{Sentinel: ErrPlanningInvalidInput, Msg: fmt.Sprintf(format, args...)}
}

func planningNotFound(format string, args ...any) error {
	return &PlanningError{Sentinel: ErrPlanningNotFound, Msg: fmt.Sprintf(format, args...)}
}

// PlanningClient is the pure-Linear surface used by shared planning workflows.
// Both *Client and *RoutedAccountClient satisfy this interface.
type PlanningClient interface {
	ListTeams(ctx context.Context) ([]TeamRef, error)
	Viewer(ctx context.Context) (Viewer, error)
	GetTeamSchema(ctx context.Context, teamID string) (TeamSchema, error)
	GetProject(ctx context.Context, idOrSlug string) (Project, error)
	CreateProject(ctx context.Context, in CreateProjectInput) (Project, error)
	ResolveProjectStatusID(ctx context.Context, statusType ProjectStatusType) (string, error)
	EnsureProjectLabel(ctx context.Context, name, color string) (ProjectLabel, bool, error)
	ListProjectMilestones(ctx context.Context, projectIDOrSlug string) (Project, []ProjectMilestone, error)
	CreateProjectMilestone(ctx context.Context, in CreateProjectMilestoneInput) (ProjectMilestone, error)
	GetIssue(ctx context.Context, keyOrID string) (Issue, error)
	UpdateIssueMilestone(ctx context.Context, issueID string, milestoneID *string) (Issue, error)
	UpdateIssueState(ctx context.Context, issueID, stateID string) (Issue, error)
	CreateComment(ctx context.Context, issueID, body string) (Comment, error)
	CreateRelatedRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	CreateDuplicateRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	DeleteRelation(ctx context.Context, relationID string) error
}

// TargetAccountInfo supplies pre-resolved organization metadata for
// TargetContext construction.
type TargetAccountInfo struct {
	Account string
	OrgName string
}

// ResolveTargetContext constructs a TargetContext, consulting Viewer best-effort
// only when Account is absent or a legacy synthetic slug.
func ResolveTargetContext(
	ctx context.Context,
	client PlanningClient,
	acct TargetAccountInfo,
	projectURL, teamKey, teamName, projectSlug, projectName string,
) TargetContext {
	orgSlug := strings.TrimSpace(acct.Account)
	orgName := strings.TrimSpace(acct.OrgName)
	if (orgSlug == "" || orgSlug == LegacyOAuthAccountSlug || orgSlug == LegacyKeyAccountSlug) && client != nil {
		if v, err := client.Viewer(ctx); err == nil && v.Organization != nil {
			if v.Organization.URLKey != "" {
				orgSlug = v.Organization.URLKey
			}
			if v.Organization.Name != "" {
				orgName = v.Organization.Name
			}
		}
	}
	if orgSlug == "" && projectURL != "" {
		if parsed := ParseProjectRef(projectURL); parsed.OrgSlug != "" {
			orgSlug = parsed.OrgSlug
		}
	}
	return TargetContext{
		Account:     orgSlug,
		OrgName:     orgName,
		TeamKey:     teamKey,
		TeamName:    teamName,
		ProjectSlug: projectSlug,
		ProjectName: projectName,
	}
}

// ProjectTargetContext builds a TargetContext from a hydrated Linear Project.
func ProjectTargetContext(ctx context.Context, client PlanningClient, acct TargetAccountInfo, proj Project) TargetContext {
	var teamKey, teamName string
	if len(proj.Teams) > 0 {
		teamKey = proj.Teams[0].Key
		teamName = proj.Teams[0].Name
	}
	return ResolveTargetContext(ctx, client, acct, proj.URL, teamKey, teamName, proj.SlugID, proj.Name)
}

// IssueTargetContext builds a TargetContext from a hydrated Linear Issue.
func IssueTargetContext(ctx context.Context, client PlanningClient, acct TargetAccountInfo, iss Issue) TargetContext {
	return ResolveTargetContext(ctx, client, acct, iss.URL, iss.TeamKey, iss.TeamName, iss.ProjectSlug, iss.ProjectName)
}

func notifyTarget(fn func(TargetContext), target TargetContext) {
	if fn != nil {
		fn(target)
	}
}

func notifyMutated(fn func(...string), slugs ...string) {
	if fn != nil {
		fn(slugs...)
	}
}

// --- 1. Project Create ---

// ProjectCreateWorkflowInput configures PlanProjectCreate.
type ProjectCreateWorkflowInput struct {
	Name        string
	Team        string
	Description string
	Content     string
	Status      string
	Authority   string
	MergeMode   string
	ReviewCap   *int
	DefaultRepo string
	BaseBranch  string
	NoLink      bool
	DryRun      bool
	Account     TargetAccountInfo
	OnTarget    func(TargetContext)
}

// ProjectCreateWorkflowResult is the structured receipt of PlanProjectCreate.
type ProjectCreateWorkflowResult struct {
	DryRun         bool          `json:"dry_run"`
	Target         TargetContext `json:"target"`
	Project        *Project      `json:"project,omitempty"`
	Linked         bool          `json:"linked"`
	PlannedActions []string      `json:"planned_actions,omitempty"`
	Warnings       []string      `json:"warnings,omitempty"`
}

// PlanProjectCreate validates inputs, resolves team & status, emits TargetContext
// before mutating, and creates (or previews) a Linear Project without binding.
func PlanProjectCreate(ctx context.Context, client PlanningClient, in ProjectCreateWorkflowInput) (ProjectCreateWorkflowResult, error) {
	name, statusType, content, err := prepareProjectCreateFields(in)
	if err != nil {
		return ProjectCreateWorkflowResult{}, err
	}
	teams, err := client.ListTeams(ctx)
	if err != nil {
		return ProjectCreateWorkflowResult{}, err
	}
	team, err := selectProjectTeam(teams, in.Team)
	if err != nil {
		return ProjectCreateWorkflowResult{}, err
	}
	var statusID string
	if statusType != "" {
		statusID, err = client.ResolveProjectStatusID(ctx, statusType)
		if err != nil {
			return ProjectCreateWorkflowResult{}, err
		}
	}

	target := ResolveTargetContext(ctx, client, in.Account, "", team.Key, team.Name, "new", name)
	notifyTarget(in.OnTarget, target)

	if in.DryRun {
		return ProjectCreateWorkflowResult{
			DryRun:         true,
			Target:         target,
			Linked:         !in.NoLink,
			PlannedActions: buildProjectCreatePlan(name, team, statusType, content, in.NoLink),
		}, nil
	}
	return executeProjectCreate(ctx, client, in, name, team, statusID, content)
}

func prepareProjectCreateFields(in ProjectCreateWorkflowInput) (name string, statusType ProjectStatusType, content string, err error) {
	name = strings.TrimSpace(in.Name)
	if name == "" {
		return "", "", "", planningInvalidInput("project name is required")
	}
	if len(name) > 255 {
		return "", "", "", planningInvalidInput("project name exceeds maximum length of 255 characters")
	}
	if rawStatus := strings.TrimSpace(in.Status); rawStatus != "" {
		statusType, err = ParseProjectStatusType(rawStatus)
		if err != nil {
			return "", "", "", planningInvalidInput("%s", err.Error())
		}
	}
	patch, hasPolicy := buildProjectPolicyPatch(in)
	if hasPolicy {
		if err := patch.Validate(); err != nil {
			return "", "", "", planningInvalidInput("%s", err.Error())
		}
		return name, statusType, UpdateProjectPolicy(in.Content, patch), nil
	}
	return name, statusType, in.Content, nil
}

func buildProjectPolicyPatch(in ProjectCreateWorkflowInput) (PolicyPatch, bool) {
	var patch PolicyPatch
	hasPolicy := false
	if v := strings.TrimSpace(in.Authority); v != "" {
		patch.Authority = &v
		hasPolicy = true
	}
	if v := strings.TrimSpace(in.MergeMode); v != "" {
		patch.MergeMode = &v
		hasPolicy = true
	}
	if in.ReviewCap != nil {
		patch.ReviewCap = in.ReviewCap
		hasPolicy = true
	}
	if v := strings.TrimSpace(in.DefaultRepo); v != "" {
		patch.DefaultRepo = &v
		hasPolicy = true
	}
	if v := strings.TrimSpace(in.BaseBranch); v != "" {
		patch.BaseBranch = &v
		hasPolicy = true
	}
	return patch, hasPolicy
}

func selectProjectTeam(teams []TeamRef, teamFlag string) (TeamRef, error) {
	if len(teams) == 0 {
		return TeamRef{}, planningInvalidInput("no accessible Linear teams found")
	}
	trimmed := strings.TrimSpace(teamFlag)
	if trimmed == "" {
		if len(teams) > 1 {
			keys := make([]string, 0, len(teams))
			for _, t := range teams {
				keys = append(keys, t.Key)
			}
			return TeamRef{}, planningInvalidInput("multiple Linear teams available (%s); pass team", strings.Join(keys, ", "))
		}
		return teams[0], nil
	}
	for _, t := range teams {
		if strings.EqualFold(t.Key, trimmed) || t.ID == trimmed {
			return t, nil
		}
	}
	return TeamRef{}, planningInvalidInput("Linear team %q not found", trimmed)
}

func buildProjectCreatePlan(name string, team TeamRef, statusType ProjectStatusType, content string, noLink bool) []string {
	actions := []string{fmt.Sprintf("create Linear project %q in team %s (%s)", name, team.Key, team.Name)}
	if statusType != "" {
		actions = append(actions, fmt.Sprintf("set project status=%s", statusType))
	}
	if content != "" {
		actions = append(actions, "set project content / ## Policy")
	}
	if !noLink {
		actions = append(actions, fmt.Sprintf("attach workspace project label %q", PlanProjectLabel))
	}
	return actions
}

func executeProjectCreate(
	ctx context.Context,
	client PlanningClient,
	in ProjectCreateWorkflowInput,
	name string,
	team TeamRef,
	statusID, content string,
) (ProjectCreateWorkflowResult, error) {
	var labelIDs []string
	var warnings []string
	linked := false
	if !in.NoLink {
		lbl, _, lerr := client.EnsureProjectLabel(ctx, PlanProjectLabel, PlanProjectLabelColor)
		if lerr != nil {
			warnings = append(warnings, fmt.Sprintf("could not attach project label %q: %v", PlanProjectLabel, lerr))
		} else if lbl.ID != "" {
			labelIDs = append(labelIDs, lbl.ID)
			linked = true
		}
	}
	proj, err := client.CreateProject(ctx, CreateProjectInput{
		Name:        name,
		TeamIDs:     []string{team.ID},
		Description: in.Description,
		Content:     content,
		StatusID:    statusID,
		LabelIDs:    labelIDs,
	})
	if err != nil {
		return ProjectCreateWorkflowResult{}, err
	}
	target := ResolveTargetContext(ctx, client, in.Account, proj.URL, team.Key, team.Name, proj.SlugID, proj.Name)
	return ProjectCreateWorkflowResult{
		DryRun:   false,
		Target:   target,
		Project:  &proj,
		Linked:   linked,
		Warnings: warnings,
	}, nil
}

// --- 2. Milestone Create ---

// MilestoneCreateWorkflowInput configures PlanMilestoneCreate.
type MilestoneCreateWorkflowInput struct {
	ProjectRef  string
	Name        string
	Description string
	TargetDate  string
	SortOrder   *float64
	DryRun      bool
	Account     TargetAccountInfo
	OnTarget    func(TargetContext)
}

// MilestoneCreateWorkflowResult is the structured receipt of PlanMilestoneCreate.
type MilestoneCreateWorkflowResult struct {
	DryRun         bool             `json:"dry_run"`
	Target         TargetContext    `json:"target"`
	Created        bool             `json:"created"`
	Milestone      ProjectMilestone `json:"milestone"`
	PlannedActions []string         `json:"planned_actions,omitempty"`
}

// ValidateMilestoneCreateInputs checks name and YYYY-MM-DD target date fail-fast.
func ValidateMilestoneCreateInputs(rawName, rawTargetDate string) (name, targetDate string, err error) {
	name = strings.TrimSpace(rawName)
	if name == "" {
		return "", "", planningInvalidInput("milestone name is required")
	}
	targetDate = strings.TrimSpace(rawTargetDate)
	if targetDate != "" {
		if _, perr := time.Parse("2006-01-02", targetDate); perr != nil {
			return "", "", planningInvalidInput("invalid target_date %q (expected YYYY-MM-DD)", targetDate)
		}
	}
	return name, targetDate, nil
}

// PlanMilestoneCreate idempotently creates (or previews) a native Project
// Milestone on ProjectRef.
func PlanMilestoneCreate(ctx context.Context, client PlanningClient, in MilestoneCreateWorkflowInput) (MilestoneCreateWorkflowResult, error) {
	name, targetDate, err := ValidateMilestoneCreateInputs(in.Name, in.TargetDate)
	if err != nil {
		return MilestoneCreateWorkflowResult{}, err
	}
	proj, existing, err := client.ListProjectMilestones(ctx, in.ProjectRef)
	if err != nil {
		return MilestoneCreateWorkflowResult{}, err
	}
	target := ProjectTargetContext(ctx, client, in.Account, proj)
	notifyTarget(in.OnTarget, target)

	for _, m := range existing {
		if strings.EqualFold(strings.TrimSpace(m.Name), name) {
			return MilestoneCreateWorkflowResult{
				DryRun:    in.DryRun,
				Target:    target,
				Created:   false,
				Milestone: m,
			}, nil
		}
	}
	if in.DryRun {
		preview := ProjectMilestone{
			Name:        name,
			Description: strings.TrimSpace(in.Description),
			TargetDate:  targetDate,
		}
		if in.SortOrder != nil {
			preview.SortOrder = *in.SortOrder
		}
		return MilestoneCreateWorkflowResult{
			DryRun:         true,
			Target:         target,
			Created:        true,
			Milestone:      preview,
			PlannedActions: []string{fmt.Sprintf("create milestone %q on project %s (%s)", name, proj.Name, proj.SlugID)},
		}, nil
	}

	ms, err := client.CreateProjectMilestone(ctx, CreateProjectMilestoneInput{
		ProjectID:   proj.ID,
		Name:        name,
		Description: in.Description,
		TargetDate:  targetDate,
		SortOrder:   in.SortOrder,
	})
	if err != nil {
		return MilestoneCreateWorkflowResult{}, err
	}
	return MilestoneCreateWorkflowResult{
		DryRun:    false,
		Target:    target,
		Created:   true,
		Milestone: ms,
	}, nil
}

// --- 3. Milestone Assign ---

// MilestoneAssignWorkflowInput configures PlanMilestoneAssign.
type MilestoneAssignWorkflowInput struct {
	ProjectRef string // "_" or empty infers project from issues
	Issues     []string
	Milestone  string
	Clear      bool
	DryRun     bool
	Account    TargetAccountInfo
	OnTarget   func(TargetContext)
	OnMutated  func(...string)
}

// MilestoneAssignWorkflowResult is the structured receipt of PlanMilestoneAssign.
type MilestoneAssignWorkflowResult struct {
	DryRun         bool              `json:"dry_run"`
	Target         TargetContext     `json:"target"`
	Milestone      *ProjectMilestone `json:"milestone,omitempty"`
	Cleared        bool              `json:"cleared,omitempty"`
	Updated        []string          `json:"updated"`
	Skipped        []string          `json:"skipped"`
	Changed        bool              `json:"changed"`
	PlannedActions []string          `json:"planned_actions,omitempty"`
}

// PlanMilestoneAssign pre-validates all issue keys, single-project membership,
// and milestone existence before mutating any issue.
func PlanMilestoneAssign(ctx context.Context, client PlanningClient, in MilestoneAssignWorkflowInput) (MilestoneAssignWorkflowResult, error) {
	keys, msQuery, err := validateMilestoneAssignInput(in.Issues, in.Milestone, in.Clear)
	if err != nil {
		return MilestoneAssignWorkflowResult{}, err
	}
	issues, err := fetchIssuesByKey(ctx, client, keys)
	if err != nil {
		return MilestoneAssignWorkflowResult{}, err
	}
	proj, milestones, err := resolveAssignProjectAndMilestones(ctx, client, in.ProjectRef, issues)
	if err != nil {
		return MilestoneAssignWorkflowResult{}, err
	}
	resolvedMS, err := resolveMilestoneByQuery(milestones, msQuery, in.Clear, proj.SlugID)
	if err != nil {
		return MilestoneAssignWorkflowResult{}, err
	}

	target := ProjectTargetContext(ctx, client, in.Account, proj)
	if target.TeamKey == "" && len(issues) > 0 {
		target.TeamKey = issues[0].TeamKey
		target.TeamName = issues[0].TeamName
	}
	notifyTarget(in.OnTarget, target)

	toMutate, updated, skipped, planned := partitionMilestoneAssignments(issues, resolvedMS, in.Clear)
	if in.DryRun {
		return MilestoneAssignWorkflowResult{
			DryRun:         true,
			Target:         target,
			Milestone:      resolvedMS,
			Cleared:        in.Clear,
			Updated:        updated,
			Skipped:        skipped,
			Changed:        len(toMutate) > 0,
			PlannedActions: planned,
		}, nil
	}
	if err := applyMilestoneUpdates(ctx, client, proj.SlugID, toMutate, resolvedMS, in.OnMutated); err != nil {
		return MilestoneAssignWorkflowResult{}, err
	}
	return MilestoneAssignWorkflowResult{
		DryRun:    false,
		Target:    target,
		Milestone: resolvedMS,
		Cleared:   in.Clear,
		Updated:   updated,
		Skipped:   skipped,
		Changed:   len(toMutate) > 0,
	}, nil
}

func validateMilestoneAssignInput(rawIssues []string, rawMilestone string, clear bool) (keys []string, msQuery string, err error) {
	seen := make(map[string]bool, len(rawIssues))
	for _, item := range rawIssues {
		for _, part := range strings.Split(item, ",") {
			k := strings.ToUpper(strings.TrimSpace(part))
			if k == "" {
				continue
			}
			if msg := validate.ValidateIssueKey(k); msg != "" {
				return nil, "", planningInvalidInput("%s", msg)
			}
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	if len(keys) == 0 {
		return nil, "", planningInvalidInput("at least one issue key is required")
	}
	msQuery = strings.TrimSpace(rawMilestone)
	if (msQuery == "" && !clear) || (msQuery != "" && clear) {
		return nil, "", planningInvalidInput("specify exactly one of milestone or clear")
	}
	return keys, msQuery, nil
}

func fetchIssuesByKey(ctx context.Context, client PlanningClient, keys []string) ([]Issue, error) {
	issues := make([]Issue, 0, len(keys))
	for _, k := range keys {
		iss, err := client.GetIssue(ctx, k)
		if err != nil {
			return nil, err
		}
		issues = append(issues, iss)
	}
	return issues, nil
}

func resolveAssignProjectAndMilestones(ctx context.Context, client PlanningClient, rawProjectRef string, issues []Issue) (Project, []ProjectMilestone, error) {
	ref := strings.TrimSpace(rawProjectRef)
	inferred := ref == "" || ref == "_"
	if inferred {
		var err error
		ref, err = inferSharedIssueProjectRef(issues)
		if err != nil {
			return Project{}, nil, err
		}
	}
	proj, milestones, err := client.ListProjectMilestones(ctx, ref)
	if err != nil {
		return Project{}, nil, err
	}
	if !inferred {
		for _, iss := range issues {
			if !issueBelongsToProject(iss, proj.ID, proj.SlugID) {
				return Project{}, nil, planningInvalidInput("issue %s is not in project %s", iss.Identifier, proj.SlugID)
			}
		}
	}
	return proj, milestones, nil
}

func inferSharedIssueProjectRef(issues []Issue) (string, error) {
	var inferredRef, inferredLabel string
	for _, iss := range issues {
		ref := cmp.Or(iss.ProjectSlug, iss.ProjectID)
		if ref == "" {
			return "", planningInvalidInput("issue %s has no Linear project; pass project id", iss.Identifier)
		}
		if inferredRef == "" {
			inferredRef = ref
			inferredLabel = cmp.Or(iss.ProjectSlug, iss.ProjectName, iss.ProjectID)
		} else if iss.ProjectSlug != inferredRef && iss.ProjectID != inferredRef && ref != inferredRef {
			return "", planningInvalidInput("issues span multiple Linear projects (%s and %s); specify project id", inferredLabel, cmp.Or(iss.ProjectSlug, iss.ProjectName, iss.ProjectID))
		}
	}
	return inferredRef, nil
}

func issueBelongsToProject(iss Issue, projID, projSlug string) bool {
	if iss.ProjectID == "" && iss.ProjectSlug == "" {
		return false
	}
	if projID != "" && iss.ProjectID == projID {
		return true
	}
	if projSlug != "" && (iss.ProjectSlug == projSlug || iss.ProjectID == projSlug) {
		return true
	}
	return false
}

func resolveMilestoneByQuery(milestones []ProjectMilestone, query string, clear bool, projectSlug string) (*ProjectMilestone, error) {
	if clear {
		return nil, nil
	}
	for i := range milestones {
		if milestones[i].ID == query || strings.EqualFold(milestones[i].Name, query) {
			cp := milestones[i]
			return &cp, nil
		}
	}
	return nil, planningNotFound("milestone %q not found on project %s", query, projectSlug)
}

func partitionMilestoneAssignments(issues []Issue, resolvedMS *ProjectMilestone, clear bool) (toMutate []Issue, updated, skipped, planned []string) {
	updated = []string{}
	skipped = []string{}
	for _, iss := range issues {
		if clear {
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
	return toMutate, updated, skipped, planned
}

func applyMilestoneUpdates(ctx context.Context, client PlanningClient, projSlug string, toMutate []Issue, resolvedMS *ProjectMilestone, onMutated func(...string)) error {
	if len(toMutate) == 0 {
		return nil
	}
	var msIDPtr *string
	if resolvedMS != nil {
		msIDPtr = &resolvedMS.ID
	}
	mutated := false
	for _, iss := range toMutate {
		if _, err := client.UpdateIssueMilestone(ctx, iss.ID, msIDPtr); err != nil {
			if mutated {
				notifyMutated(onMutated, projSlug)
			}
			return err
		}
		mutated = true
	}
	notifyMutated(onMutated, projSlug)
	return nil
}

// --- 4. Issue Consolidate (duplicate / supersede) ---

// IssueConsolidateWorkflowInput configures PlanIssueConsolidate.
type IssueConsolidateWorkflowInput struct {
	ProjectRef      string // optional project slug; "_" or "" skips project check
	Mode            ConsolidationMode
	SourceKey       string
	TargetKey       string
	Reason          string
	NoPreserveLinks bool
	DryRun          bool
	Account         TargetAccountInfo
	OnTarget        func(TargetContext)
	OnMutated       func(...string)
}

// IssueConsolidateWorkflowResult is the structured receipt of PlanIssueConsolidate.
type IssueConsolidateWorkflowResult struct {
	DryRun          bool              `json:"dry_run"`
	Mode            ConsolidationMode `json:"mode"`
	Target          TargetContext     `json:"target"`
	Source          string            `json:"source"`
	Canonical       string            `json:"canonical"`
	State           string            `json:"state"`
	RelationID      string            `json:"relation_id,omitempty"`
	TargetCommentID string            `json:"target_comment_id,omitempty"`
	SourceCommentID string            `json:"source_comment_id,omitempty"`
	PreservedLinks  []string          `json:"preserved_links,omitempty"`
	Warnings        []string          `json:"warnings,omitempty"`
	Changed         bool              `json:"changed"`
	PlannedActions  []string          `json:"planned_actions,omitempty"`
}

type consolidatePlan struct {
	desiredState      string
	desiredStateID    string
	warnings          []string
	preservedLinks    []string
	needTargetComment bool
	existingRelID     string
	needRelation      bool
	needSourceComment bool
	needStateMove     bool
	plannedActions    []string
}

// PlanIssueConsolidate executes or previews duplicate/supersede consolidation
// in crash-safe idempotent order.
func PlanIssueConsolidate(ctx context.Context, client PlanningClient, in IssueConsolidateWorkflowInput) (IssueConsolidateWorkflowResult, error) {
	mode, sourceKey, targetKey, err := validateConsolidateInput(in)
	if err != nil {
		return IssueConsolidateWorkflowResult{}, err
	}
	sourceIss, targetIss, err := fetchConsolidateIssues(ctx, client, in.ProjectRef, sourceKey, targetKey)
	if err != nil {
		return IssueConsolidateWorkflowResult{}, err
	}
	desiredState, desiredStateID, err := resolveConsolidateTargetState(ctx, client, sourceIss, mode)
	if err != nil {
		return IssueConsolidateWorkflowResult{}, err
	}

	plan := buildConsolidationPlan(sourceIss, targetIss, mode, desiredState, desiredStateID, in.NoPreserveLinks)
	targetCtx := IssueTargetContext(ctx, client, in.Account, sourceIss)
	notifyTarget(in.OnTarget, targetCtx)

	if in.DryRun {
		return IssueConsolidateWorkflowResult{
			DryRun:         true,
			Mode:           mode,
			Target:         targetCtx,
			Source:         sourceIss.Identifier,
			Canonical:      targetIss.Identifier,
			State:          desiredState,
			PreservedLinks: plan.preservedLinks,
			Warnings:       plan.warnings,
			Changed:        len(plan.plannedActions) > 0,
			PlannedActions: plan.plannedActions,
		}, nil
	}
	return executeConsolidation(ctx, client, in, mode, sourceIss, targetIss, targetCtx, plan)
}

func validateConsolidateInput(in IssueConsolidateWorkflowInput) (ConsolidationMode, string, string, error) {
	mode, err := ParseConsolidationMode(string(in.Mode))
	if err != nil {
		return "", "", "", planningInvalidInput("%s", err.Error())
	}
	sourceKey := strings.ToUpper(strings.TrimSpace(in.SourceKey))
	if msg := validate.ValidateIssueKey(sourceKey); msg != "" {
		return "", "", "", planningInvalidInput("%s", msg)
	}
	targetKey := strings.ToUpper(strings.TrimSpace(in.TargetKey))
	if msg := validate.ValidateIssueKey(targetKey); msg != "" {
		return "", "", "", planningInvalidInput("%s", msg)
	}
	if sourceKey == targetKey {
		return "", "", "", planningInvalidInput("cannot mark %s as %s of itself", sourceKey, mode)
	}
	return mode, sourceKey, targetKey, nil
}

func fetchConsolidateIssues(ctx context.Context, client PlanningClient, projectRef, sourceKey, targetKey string) (Issue, Issue, error) {
	sourceIss, err := client.GetIssue(ctx, sourceKey)
	if err != nil {
		return Issue{}, Issue{}, err
	}
	if trimmed := strings.TrimSpace(projectRef); trimmed != "" && trimmed != "_" {
		slug := ExtractProjectSlug(trimmed)
		if !issueBelongsToProject(sourceIss, slug, slug) {
			return Issue{}, Issue{}, planningInvalidInput("issue %s is not in project %s", sourceIss.Identifier, slug)
		}
	}
	targetIss, err := client.GetIssue(ctx, targetKey)
	if err != nil {
		return Issue{}, Issue{}, err
	}
	return sourceIss, targetIss, nil
}

func resolveConsolidateTargetState(ctx context.Context, client PlanningClient, sourceIss Issue, mode ConsolidationMode) (string, string, error) {
	schema, err := client.GetTeamSchema(ctx, sourceIss.TeamID)
	if err != nil {
		return "", "", err
	}
	//exhaustive:enforce
	switch mode {
	case ConsolidationModeDuplicate:
		if id, ok := schema.FindStateID(StateDuplicate); ok {
			return StateDuplicate, id, nil
		}
	case ConsolidationModeSupersede:
		// Supersede always closes as Canceled.
	}
	if id, ok := schema.FindStateID(StateCanceled); ok {
		return StateCanceled, id, nil
	}
	return "", "", planningNotFound("team %s has no matching workflow state for %q", cmp.Or(schema.TeamKey, sourceIss.TeamKey), StateCanceled)
}

func buildConsolidationPlan(sourceIss, targetIss Issue, mode ConsolidationMode, desiredState, desiredStateID string, noPreserveLinks bool) consolidatePlan {
	p := consolidatePlan{desiredState: desiredState, desiredStateID: desiredStateID}
	if len(sourceIss.Blocks) > 0 {
		p.warnings = append(p.warnings, fmt.Sprintf("%s currently blocks %s; blocks edges were preserved in comments and NOT rewired automatically",
			sourceIss.Identifier, strings.Join(sourceIss.Blocks, ", ")))
	}
	if !noPreserveLinks {
		p.preservedLinks = PreservedConsolidationURLs(sourceIss, targetIss)
		p.needTargetComment = !hasConsolidationComment(
			targetIss.Comments,
			ConsolidationTargetHeadingPrefix(mode, sourceIss.Identifier, sourceIss.URL),
			ConsolidationTargetHeadingPrefix(mode, sourceIss.Identifier, ""),
		)
	}
	p.existingRelID = findConsolidationRelationID(mode, sourceIss, targetIss)
	p.needRelation = p.existingRelID == ""
	p.needSourceComment = !hasConsolidationComment(
		sourceIss.Comments,
		ConsolidationSourceHeadingPrefix(mode, targetIss.Identifier, targetIss.URL),
		ConsolidationSourceHeadingPrefix(mode, targetIss.Identifier, ""),
	)
	p.needStateMove = sourceIss.StateID != desiredStateID && sourceIss.CanonicalState != desiredState
	p.plannedActions = formatConsolidationPlannedActions(mode, sourceIss, targetIss, p)
	return p
}

func hasConsolidationComment(comments []Comment, prefixURL, prefixBare string) bool {
	if _, ok := HasCommentPrefix(comments, prefixURL); ok {
		return true
	}
	_, ok := HasCommentPrefix(comments, prefixBare)
	return ok
}

func findConsolidationRelationID(mode ConsolidationMode, src, dst Issue) string {
	//exhaustive:enforce
	switch mode {
	case ConsolidationModeDuplicate:
		for _, rel := range src.DuplicateRelationIDs {
			if rel.TargetID == dst.ID || strings.EqualFold(rel.TargetKey, dst.Identifier) {
				return rel.ID
			}
		}
		return ""
	case ConsolidationModeSupersede:
		for _, rel := range src.RelatedRelationIDs {
			if rel.TargetID == dst.ID || strings.EqualFold(rel.TargetKey, dst.Identifier) {
				return rel.ID
			}
		}
		if slices.Contains(src.Related, dst.Identifier) {
			return "existing"
		}
		return ""
	}
	return ""
}

func consolidationRelationName(mode ConsolidationMode) string {
	//exhaustive:enforce
	switch mode {
	case ConsolidationModeDuplicate:
		return "duplicate"
	case ConsolidationModeSupersede:
		return "related"
	}
	return "related"
}

func formatConsolidationPlannedActions(mode ConsolidationMode, src, dst Issue, p consolidatePlan) []string {
	var planned []string
	if p.needTargetComment {
		planned = append(planned, fmt.Sprintf("post link-preserving consolidation comment on %s (%d preserved link(s))", dst.Identifier, len(p.preservedLinks)))
	}
	if p.needRelation {
		planned = append(planned, fmt.Sprintf("create %s relation %s -> %s", consolidationRelationName(mode), src.Identifier, dst.Identifier))
	}
	if p.needSourceComment {
		planned = append(planned, fmt.Sprintf("post audit comment on %s", src.Identifier))
	}
	if p.needStateMove {
		planned = append(planned, fmt.Sprintf("transition %s from %s to %s", src.Identifier, cmp.Or(src.StateName, src.CanonicalState), p.desiredState))
	}
	return planned
}

func executeConsolidation(
	ctx context.Context,
	client PlanningClient,
	in IssueConsolidateWorkflowInput,
	mode ConsolidationMode,
	sourceIss, targetIss Issue,
	targetCtx TargetContext,
	plan consolidatePlan,
) (IssueConsolidateWorkflowResult, error) {
	changed := false
	invalidate := func() {
		if changed {
			notifyMutated(in.OnMutated, sourceIss.ProjectSlug, targetIss.ProjectSlug)
		}
	}
	relID := plan.existingRelID
	if relID == "existing" {
		relID = ""
	}

	var targetCommentID, sourceCommentID string
	if plan.needTargetComment {
		cmBody := FormatConsolidationTargetComment(
			mode, sourceIss.Identifier, sourceIss.URL, sourceIss.Title, in.Reason,
			plan.preservedLinks, sourceIss.Blocks, sourceIss.BlockedBy, sourceIss.Related,
		)
		cm, err := client.CreateComment(ctx, targetIss.ID, cmBody)
		if err != nil {
			invalidate()
			return IssueConsolidateWorkflowResult{}, err
		}
		targetCommentID = cm.ID
		changed = true
	}
	if plan.needRelation {
		var err error
		relID, err = createConsolidationRelation(ctx, client, mode, sourceIss.ID, targetIss.ID)
		if err != nil {
			invalidate()
			return IssueConsolidateWorkflowResult{}, err
		}
		changed = true
	}
	if plan.needSourceComment {
		cmBody := FormatConsolidationSourceComment(mode, targetIss.Identifier, targetIss.URL, targetIss.Title, in.Reason)
		cm, err := client.CreateComment(ctx, sourceIss.ID, cmBody)
		if err != nil {
			invalidate()
			return IssueConsolidateWorkflowResult{}, err
		}
		sourceCommentID = cm.ID
		changed = true
	}
	if plan.needStateMove {
		if _, err := client.UpdateIssueState(ctx, sourceIss.ID, plan.desiredStateID); err != nil {
			invalidate()
			return IssueConsolidateWorkflowResult{}, err
		}
		changed = true
	}
	invalidate()
	return IssueConsolidateWorkflowResult{
		DryRun:          false,
		Mode:            mode,
		Target:          targetCtx,
		Source:          sourceIss.Identifier,
		Canonical:       targetIss.Identifier,
		State:           plan.desiredState,
		RelationID:      relID,
		TargetCommentID: targetCommentID,
		SourceCommentID: sourceCommentID,
		PreservedLinks:  plan.preservedLinks,
		Warnings:        plan.warnings,
		Changed:         changed,
	}, nil
}

func createConsolidationRelation(ctx context.Context, client PlanningClient, mode ConsolidationMode, srcID, dstID string) (string, error) {
	//exhaustive:enforce
	switch mode {
	case ConsolidationModeDuplicate:
		return client.CreateDuplicateRelation(ctx, srcID, dstID)
	case ConsolidationModeSupersede:
		return client.CreateRelatedRelation(ctx, srcID, dstID)
	}
	return "", planningInvalidInput("invalid consolidation mode %q", mode)
}

// --- 5. Issue Relate / Unrelate ---

// IssueRelateWorkflowInput configures PlanIssueRelateEdge.
type IssueRelateWorkflowInput struct {
	Add       bool
	IssueKey  string
	TargetKey string
	DryRun    bool
	Account   TargetAccountInfo
	OnTarget  func(TargetContext)
	OnMutated func(...string)
}

// IssueRelateWorkflowResult is the structured receipt of PlanIssueRelateEdge.
type IssueRelateWorkflowResult struct {
	DryRun         bool          `json:"dry_run"`
	Target         TargetContext `json:"target"`
	Issue          string        `json:"issue"`
	RelatedIssue   string        `json:"related_issue"`
	RelationID     string        `json:"relation_id,omitempty"`
	RemovedIDs     []string      `json:"removed_ids,omitempty"`
	Removed        bool          `json:"removed,omitempty"`
	Changed        bool          `json:"changed"`
	PlannedActions []string      `json:"planned_actions,omitempty"`
}

// PlanIssueRelateEdge idempotently adds or removes a symmetric non-blocking
// `related` link between two issues.
func PlanIssueRelateEdge(ctx context.Context, client PlanningClient, in IssueRelateWorkflowInput) (IssueRelateWorkflowResult, error) {
	keyA, keyB, err := validateRelateInput(in.IssueKey, in.TargetKey)
	if err != nil {
		return IssueRelateWorkflowResult{}, err
	}
	issA, err := client.GetIssue(ctx, keyA)
	if err != nil {
		return IssueRelateWorkflowResult{}, err
	}
	issB, err := client.GetIssue(ctx, keyB)
	if err != nil {
		return IssueRelateWorkflowResult{}, err
	}
	targetCtx := IssueTargetContext(ctx, client, in.Account, issA)
	notifyTarget(in.OnTarget, targetCtx)

	if in.Add {
		return executeRelateAdd(ctx, client, issA, issB, targetCtx, in.DryRun, in.OnMutated)
	}
	return executeRelateRemove(ctx, client, issA, issB, targetCtx, in.DryRun, in.OnMutated)
}

func validateRelateInput(rawA, rawB string) (string, string, error) {
	keyA := strings.ToUpper(strings.TrimSpace(rawA))
	if msg := validate.ValidateIssueKey(keyA); msg != "" {
		return "", "", planningInvalidInput("%s", msg)
	}
	keyB := strings.ToUpper(strings.TrimSpace(rawB))
	if msg := validate.ValidateIssueKey(keyB); msg != "" {
		return "", "", planningInvalidInput("%s", msg)
	}
	if keyA == keyB {
		return "", "", planningInvalidInput("cannot relate %s to itself", keyA)
	}
	return keyA, keyB, nil
}

func executeRelateAdd(
	ctx context.Context,
	client PlanningClient,
	issA, issB Issue,
	targetCtx TargetContext,
	dryRun bool,
	onMutated func(...string),
) (IssueRelateWorkflowResult, error) {
	var existingID string
	for _, rel := range issA.RelatedRelationIDs {
		if rel.TargetID == issB.ID || strings.EqualFold(rel.TargetKey, issB.Identifier) {
			existingID = rel.ID
			break
		}
	}
	if existingID != "" || slices.Contains(issA.Related, issB.Identifier) || slices.Contains(issB.Related, issA.Identifier) {
		return IssueRelateWorkflowResult{
			DryRun:       dryRun,
			Target:       targetCtx,
			Issue:        issA.Identifier,
			RelatedIssue: issB.Identifier,
			RelationID:   existingID,
			Changed:      false,
		}, nil
	}
	if dryRun {
		return IssueRelateWorkflowResult{
			DryRun:         true,
			Target:         targetCtx,
			Issue:          issA.Identifier,
			RelatedIssue:   issB.Identifier,
			Changed:        true,
			PlannedActions: []string{fmt.Sprintf("create related link %s <-> %s", issA.Identifier, issB.Identifier)},
		}, nil
	}
	relID, err := client.CreateRelatedRelation(ctx, issA.ID, issB.ID)
	if err != nil {
		return IssueRelateWorkflowResult{}, err
	}
	notifyMutated(onMutated, issA.ProjectSlug, issB.ProjectSlug)
	return IssueRelateWorkflowResult{
		DryRun:       false,
		Target:       targetCtx,
		Issue:        issA.Identifier,
		RelatedIssue: issB.Identifier,
		RelationID:   relID,
		Changed:      true,
	}, nil
}

func executeRelateRemove(
	ctx context.Context,
	client PlanningClient,
	issA, issB Issue,
	targetCtx TargetContext,
	dryRun bool,
	onMutated func(...string),
) (IssueRelateWorkflowResult, error) {
	relIDs := collectRelatedRelationIDs(issA, issB)
	if len(relIDs) == 0 {
		return IssueRelateWorkflowResult{
			DryRun:       dryRun,
			Target:       targetCtx,
			Issue:        issA.Identifier,
			RelatedIssue: issB.Identifier,
			Removed:      false,
			Changed:      false,
		}, nil
	}
	if dryRun {
		return IssueRelateWorkflowResult{
			DryRun:         true,
			Target:         targetCtx,
			Issue:          issA.Identifier,
			RelatedIssue:   issB.Identifier,
			RemovedIDs:     relIDs,
			Removed:        true,
			Changed:        true,
			PlannedActions: []string{fmt.Sprintf("delete related link(s) %s <-> %s (%s)", issA.Identifier, issB.Identifier, strings.Join(relIDs, ", "))},
		}, nil
	}
	mutated := false
	for _, id := range relIDs {
		if err := client.DeleteRelation(ctx, id); err != nil {
			if mutated {
				notifyMutated(onMutated, issA.ProjectSlug, issB.ProjectSlug)
			}
			return IssueRelateWorkflowResult{}, err
		}
		mutated = true
	}
	notifyMutated(onMutated, issA.ProjectSlug, issB.ProjectSlug)
	return IssueRelateWorkflowResult{
		DryRun:       false,
		Target:       targetCtx,
		Issue:        issA.Identifier,
		RelatedIssue: issB.Identifier,
		RemovedIDs:   relIDs,
		Removed:      true,
		Changed:      true,
	}, nil
}

func collectRelatedRelationIDs(issA, issB Issue) []string {
	seen := map[string]bool{}
	var relIDs []string
	collect := func(refs []RelationRef, other Issue) {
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
	return relIDs
}
