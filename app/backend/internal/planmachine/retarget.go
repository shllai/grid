package planmachine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"grid/internal/linear"
	"grid/internal/textclip"
)

const (
	gitInspectTimeout        = 5 * time.Second
	maxSampleDirtyFiles      = 5
	maxRetargetResultExcerpt = 400
)

// RetargetStrategy is the closed set of per-issue retarget strategies.
type RetargetStrategy string

const (
	RetargetKeepIssue    RetargetStrategy = "keep_issue"
	RetargetReplaceIssue RetargetStrategy = "replace_issue"
)

// ParseRetargetStrategy validates and normalizes a RetargetStrategy wire value.
func ParseRetargetStrategy(raw string) (RetargetStrategy, error) {
	switch RetargetStrategy(strings.ToLower(strings.TrimSpace(raw))) {
	case RetargetKeepIssue:
		return RetargetKeepIssue, nil
	case RetargetReplaceIssue:
		return RetargetReplaceIssue, nil
	default:
		return "", fmt.Errorf("invalid retarget strategy %q (valid: keep_issue, replace_issue)", raw)
	}
}

// StaleIssueError indicates an optimistic-concurrency mismatch against live
// Linear issue UpdatedAt.
type StaleIssueError struct {
	Issue                 string
	CurrentState          string
	CurrentCanonicalState string
	CurrentUpdatedAt      time.Time
}

func (e *StaleIssueError) Error() string {
	return fmt.Sprintf("%s was modified in Linear since last loaded; refresh and retry", e.Issue)
}

// RetargetValidationError indicates invalid retarget inputs or a fail-closed
// cycle check.
type RetargetValidationError struct {
	Code    string
	Message string
}

func (e *RetargetValidationError) Error() string { return e.Message }

// RetargetLiveTab summarizes a live workspace tab attached to a targeted issue.
type RetargetLiveTab struct {
	TabID      string `json:"tab_id,omitempty"`
	Name       string `json:"name"`
	AgentState string `json:"agent_state,omitempty"`
	URL        string `json:"url,omitempty"`
}

// RetargetPRInfo summarizes GitHub PR metadata for a targeted issue.
type RetargetPRInfo struct {
	Number  int    `json:"number"`
	URL     string `json:"url"`
	State   string `json:"state"`
	IsDraft bool   `json:"is_draft,omitempty"`
	Checks  string `json:"checks,omitempty"`
	Review  string `json:"review,omitempty"`
}

// RetargetWorktreeStatus captures local git worktree dirty and unpushed state.
type RetargetWorktreeStatus struct {
	Path             string   `json:"path,omitempty"`
	Exists           bool     `json:"exists"`
	Branch           string   `json:"branch,omitempty"`
	Dirty            bool     `json:"dirty"`
	ModifiedCount    int      `json:"modified_count"`
	UntrackedCount   int      `json:"untracked_count"`
	UnpushedCommits  int      `json:"unpushed_commits"`
	HasUpstream      bool     `json:"has_upstream"`
	SampleDirtyFiles []string `json:"sample_dirty_files,omitempty"`
	Error            string   `json:"error,omitempty"`
}

// RetargetIssueOverlay injects host-local live tabs, branch, worktree path,
// and PR metadata into retarget preview/apply without coupling planmachine to
// server/tmux internals.
type RetargetIssueOverlay struct {
	LiveTabs     []RetargetLiveTab
	Branch       string
	WorktreePath string
	PR           *RetargetPRInfo
}

// RetargetIssuePreview describes one affected task in a retarget preview.
type RetargetIssuePreview struct {
	Identifier          string                 `json:"identifier"`
	Title               string                 `json:"title"`
	CanonicalState      string                 `json:"canonical_state"`
	StateName           string                 `json:"state_name"`
	ExecutionMode       string                 `json:"execution_mode,omitempty"`
	Repo                string                 `json:"repo,omitempty"`
	MilestoneID         string                 `json:"milestone_id,omitempty"`
	MilestoneName       string                 `json:"milestone_name,omitempty"`
	UpdatedAt           time.Time              `json:"updated_at"`
	LiveTabs            []RetargetLiveTab      `json:"live_tabs"`
	Branch              string                 `json:"branch,omitempty"`
	Worktree            RetargetWorktreeStatus `json:"worktree"`
	PR                  *RetargetPRInfo        `json:"pr,omitempty"`
	DirectDependents    []string               `json:"direct_dependents"`
	RecommendedStrategy RetargetStrategy       `json:"recommended_strategy"`
}

// RetargetDownstreamIssue describes one downstream issue transitively blocked
// by targeted work.
type RetargetDownstreamIssue struct {
	Identifier         string   `json:"identifier"`
	Title              string   `json:"title"`
	CanonicalState     string   `json:"canonical_state"`
	MilestoneName      string   `json:"milestone_name,omitempty"`
	BlockedByTargets   []string `json:"blocked_by_targets"`
	WouldMoveToBacklog bool     `json:"would_move_to_backlog"`
}

// RetargetPreviewSummary aggregates counts across a retarget preview.
type RetargetPreviewSummary struct {
	LiveWorkerCount       int  `json:"live_worker_count"`
	OpenPRCount           int  `json:"open_pr_count"`
	DirtyWorktreeCount    int  `json:"dirty_worktree_count"`
	UnpushedWorktreeCount int  `json:"unpushed_worktree_count"`
	DownstreamCount       int  `json:"downstream_count"`
	LaterWaveBacklogCount int  `json:"later_wave_backlog_count"`
	AlreadyPaused         bool `json:"already_paused"`
}

// RetargetPreviewInput configures PreviewRetarget.
type RetargetPreviewInput struct {
	IssueKeys             []string
	KeepLaterWavesBacklog bool
}

// RetargetPreviewResult is the read-only response from PreviewRetarget.
type RetargetPreviewResult struct {
	ProjectSlug        string                    `json:"project_slug"`
	ProjectName        string                    `json:"project_name"`
	Paused             bool                      `json:"paused"`
	AffectedIssues     []RetargetIssuePreview    `json:"affected_issues"`
	DownstreamBlockers []RetargetDownstreamIssue `json:"downstream_blockers"`
	Summary            RetargetPreviewSummary    `json:"summary"`
}

// RetargetTargetInput configures one issue mutation inside ApplyRetarget.
type RetargetTargetInput struct {
	IssueKey               string           `json:"issue_key"`
	Strategy               RetargetStrategy `json:"strategy"`
	ExpectedUpdatedAt      string           `json:"expected_updated_at,omitempty"`
	TargetState            string           `json:"target_state,omitempty"`
	Reason                 string           `json:"reason,omitempty"`
	ReplacementTitle       string           `json:"replacement_title,omitempty"`
	ReplacementDescription string           `json:"replacement_description,omitempty"`
	ReplacementRepo        string           `json:"replacement_repo,omitempty"`
	ReplacementMode        string           `json:"replacement_mode,omitempty"`
	ReplacementState       string           `json:"replacement_state,omitempty"`
}

// RetargetApplyInput configures ApplyRetarget.
type RetargetApplyInput struct {
	PauseDispatch         bool                  `json:"pause_dispatch"`
	KeepLaterWavesBacklog bool                  `json:"keep_later_waves_backlog"`
	Targets               []RetargetTargetInput `json:"targets"`
}

// RetargetTargetOutcome records the executed result for one retarget target.
type RetargetTargetOutcome struct {
	IssueKey           string           `json:"issue_key"`
	Strategy           RetargetStrategy `json:"strategy"`
	State              string           `json:"state"`
	ReplacementKey     string           `json:"replacement_key,omitempty"`
	ReplacementURL     string           `json:"replacement_url,omitempty"`
	ReplacementState   string           `json:"replacement_state,omitempty"`
	RewiredIncoming    []string         `json:"rewired_incoming,omitempty"`
	RewiredOutgoing    []string         `json:"rewired_outgoing,omitempty"`
	PreservedLinkCount int              `json:"preserved_link_count,omitempty"`
}

// RetargetApplyResult is the structured receipt returned by ApplyRetarget.
type RetargetApplyResult struct {
	ProjectSlug       string                  `json:"project_slug"`
	Paused            bool                    `json:"paused"`
	ProjectState      string                  `json:"project_state"`
	Outcomes          []RetargetTargetOutcome `json:"outcomes"`
	DeferredToBacklog []string                `json:"deferred_to_backlog"`
	LiveWorkers       int                     `json:"live_workers"`
}

// RetargetLinearClient is the Linear API surface needed by PausePlan and
// ApplyRetarget. *linear.Client and *linear.RoutedAccountClient satisfy it.
type RetargetLinearClient interface {
	GetProjectGraph(ctx context.Context, idOrSlug string) (*linear.PlanGraph, error)
	GetProject(ctx context.Context, idOrSlug string) (linear.Project, error)
	GetTeamSchema(ctx context.Context, teamID string) (linear.TeamSchema, error)
	GetIssue(ctx context.Context, keyOrID string) (linear.Issue, error)
	CreateIssue(ctx context.Context, in linear.CreateIssueInput) (linear.Issue, error)
	UpdateIssueState(ctx context.Context, issueID, stateID string) (linear.Issue, error)
	UpdateIssueMilestone(ctx context.Context, issueID string, milestoneID *string) (linear.Issue, error)
	CreateComment(ctx context.Context, issueID, body string) (linear.Comment, error)
	CreateBlockRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	CreateRelatedRelation(ctx context.Context, issueID, relatedIssueID string) (string, error)
	DeleteRelation(ctx context.Context, relationID string) error
	UpdateProjectStatus(ctx context.Context, projectID string, statusType linear.ProjectStatusType) error
	UpdateProjectContent(ctx context.Context, projectID, content string) error
}

// RetargetEnv holds host-local seams for PreviewRetarget and ApplyRetarget.
type RetargetEnv struct {
	Overlays        map[string]RetargetIssueOverlay
	InspectWorktree func(ctx context.Context, path string) RetargetWorktreeStatus
}

func (e RetargetEnv) inspectWorktree(ctx context.Context, path string) RetargetWorktreeStatus {
	if e.InspectWorktree != nil {
		return e.InspectWorktree(ctx, path)
	}
	return DefaultInspectWorktree(ctx, path)
}

// DefaultInspectWorktree inspects dirty, untracked, and unpushed git state on
// path using exec.CommandContext with explicit argument slices and a bounded
// 5s timeout (Constitution I). Missing paths degrade gracefully with Exists: false.
func DefaultInspectWorktree(ctx context.Context, path string) RetargetWorktreeStatus {
	trimmed := strings.TrimSpace(path)
	st := RetargetWorktreeStatus{Path: trimmed}
	if trimmed == "" {
		return st
	}
	info, err := os.Stat(trimmed)
	if err != nil || !info.IsDir() {
		return st
	}
	st.Exists = true

	// Confirm git worktree is valid and read current branch.
	if branchOut, berr := runGitInspect(ctx, trimmed, "rev-parse", "--abbrev-ref", "HEAD"); berr == nil {
		if b := strings.TrimSpace(branchOut); b != "" && b != "HEAD" {
			st.Branch = b
		}
	} else {
		st.Error = berr.Error()
		return st
	}

	statusOut, serr := runGitInspect(ctx, trimmed, "status", "--porcelain=v1")
	if serr != nil {
		st.Error = serr.Error()
		return st
	}
	for _, rawLine := range strings.Split(statusOut, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if len(line) < 4 {
			continue
		}
		code := line[:2]
		filePart := strings.TrimSpace(line[3:])
		if code == "??" {
			st.UntrackedCount++
		} else {
			st.ModifiedCount++
		}
		if len(st.SampleDirtyFiles) < maxSampleDirtyFiles && filePart != "" {
			st.SampleDirtyFiles = append(st.SampleDirtyFiles, filePart)
		}
	}
	st.Dirty = st.ModifiedCount > 0 || st.UntrackedCount > 0

	if _, uerr := runGitInspect(ctx, trimmed, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); uerr == nil {
		st.HasUpstream = true
		if cntOut, cerr := runGitInspect(ctx, trimmed, "rev-list", "--count", "@{u}..HEAD"); cerr == nil {
			if n, perr := strconv.Atoi(strings.TrimSpace(cntOut)); perr == nil && n > 0 {
				st.UnpushedCommits = n
			}
		}
	} else {
		if remotesOut, rerr := runGitInspect(ctx, trimmed, "remote"); rerr == nil && strings.TrimSpace(remotesOut) != "" {
			if cntOut, cerr := runGitInspect(ctx, trimmed, "rev-list", "--count", "HEAD", "--not", "--remotes"); cerr == nil {
				if n, perr := strconv.Atoi(strings.TrimSpace(cntOut)); perr == nil && n > 0 {
					st.UnpushedCommits = n
				}
			}
		}
	}

	return st
}

func runGitInspect(ctx context.Context, dir string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, gitInspectTimeout)
	defer cancel()
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(cctx, "git", cmdArgs...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], RedactRepoCredentials(msg))
	}
	return string(out), nil
}

// PausePlan durably pauses or resumes new dispatch on proj via Linear's native
// ProjectStatusPaused (falling back to ## Policy paused when the workspace
// lacks a paused project status). Live workers are never interrupted.
func PausePlan(ctx context.Context, client RetargetLinearClient, g *linear.PlanGraph, paused bool) (projectState string, policyPaused bool, err error) {
	if g == nil {
		return "", false, errors.New("planmachine: graph is required")
	}
	proj := g.Project
	if paused {
		if err := client.UpdateProjectStatus(ctx, proj.ID, linear.ProjectStatusPaused); err == nil {
			return string(linear.ProjectStatusPaused), true, nil
		} else if !isMissingProjectStatusError(err) {
			return proj.State, linear.IsPlanPaused(proj), err
		}
		trueVal := true
		updated := linear.UpdateProjectPolicy(proj.Content, linear.PolicyPatch{Paused: &trueVal})
		if err := client.UpdateProjectContent(ctx, proj.ID, updated); err != nil {
			return proj.State, linear.IsPlanPaused(proj), err
		}
		return proj.State, true, nil
	}

	targetStatus := linear.ProjectStatusPlanned
	for _, iss := range g.Issues {
		if iss.CanonicalState == linear.StateInProgress || iss.CanonicalState == linear.StateInReview || iss.CanonicalState == linear.StateDone {
			targetStatus = linear.ProjectStatusStarted
			break
		}
	}
	nextState := proj.State
	if st, perr := linear.ParseProjectStatusType(proj.State); perr == nil && st == linear.ProjectStatusPaused {
		if err := client.UpdateProjectStatus(ctx, proj.ID, targetStatus); err != nil {
			return proj.State, linear.IsPlanPaused(proj), err
		}
		nextState = string(targetStatus)
	}
	if proj.Policy.Paused {
		falseVal := false
		updated := linear.UpdateProjectPolicy(proj.Content, linear.PolicyPatch{Paused: &falseVal})
		if err := client.UpdateProjectContent(ctx, proj.ID, updated); err != nil {
			return nextState, true, err
		}
	}
	return nextState, false, nil
}

func isMissingProjectStatusError(err error) bool {
	if err == nil {
		return false
	}
	var permErr *linear.PermissionError
	var rlErr *linear.RateLimitError
	if errors.As(err, &permErr) || errors.As(err, &rlErr) {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "no project status of type")
}

// PreviewRetarget computes a read-only inspection of affected tasks, live tabs,
// branches, open PRs, dirty/unpushed worktrees, and transitive downstream
// blockers for an active plan.
func PreviewRetarget(ctx context.Context, g *linear.PlanGraph, env RetargetEnv, in RetargetPreviewInput) (RetargetPreviewResult, error) {
	if g == nil {
		return RetargetPreviewResult{}, errors.New("planmachine: graph is required")
	}

	byKey, hasChildren := indexGraphIssues(g)
	targets, err := selectPreviewTargets(g, byKey, hasChildren, in.IssueKeys)
	if err != nil {
		return RetargetPreviewResult{}, err
	}

	paused := linear.IsPlanPaused(g.Project)
	res := RetargetPreviewResult{
		ProjectSlug:        g.Project.SlugID,
		ProjectName:        g.Project.Name,
		Paused:             paused,
		AffectedIssues:     make([]RetargetIssuePreview, 0, len(targets)),
		DownstreamBlockers: []RetargetDownstreamIssue{},
		Summary: RetargetPreviewSummary{
			AlreadyPaused: paused,
		},
	}

	targetSet := make(map[string]bool, len(targets))
	for _, iss := range targets {
		targetSet[iss.Identifier] = true
	}

	for _, iss := range targets {
		overlay := env.Overlays[iss.Identifier]
		wt := env.inspectWorktree(ctx, overlay.WorktreePath)
		branch := cmp.Or(strings.TrimSpace(overlay.Branch), wt.Branch)
		if wt.Branch == "" && branch != "" {
			wt.Branch = branch
		}

		effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
		repoName := cmp.Or(iss.Repo, g.Project.Policy.DefaultRepo)

		var directDeps []string
		for _, depKey := range iss.Blocks {
			if _, ok := byKey[depKey]; ok {
				directDeps = append(directDeps, depKey)
			}
		}
		sortKeysByIdentifier(directDeps)

		rec := RetargetKeepIssue
		if overlay.PR != nil && strings.EqualFold(overlay.PR.State, "open") {
			rec = RetargetReplaceIssue
		}

		liveTabs := append([]RetargetLiveTab(nil), overlay.LiveTabs...)
		if liveTabs == nil {
			liveTabs = []RetargetLiveTab{}
		}
		if directDeps == nil {
			directDeps = []string{}
		}

		if len(liveTabs) > 0 {
			res.Summary.LiveWorkerCount++
		}
		if overlay.PR != nil && strings.EqualFold(overlay.PR.State, "open") {
			res.Summary.OpenPRCount++
		}
		if wt.Dirty {
			res.Summary.DirtyWorktreeCount++
		}
		if wt.UnpushedCommits > 0 {
			res.Summary.UnpushedWorktreeCount++
		}

		res.AffectedIssues = append(res.AffectedIssues, RetargetIssuePreview{
			Identifier:          iss.Identifier,
			Title:               iss.Title,
			CanonicalState:      iss.CanonicalState,
			StateName:           cmp.Or(iss.StateName, iss.CanonicalState),
			ExecutionMode:       string(effMode),
			Repo:                repoName,
			MilestoneID:         iss.MilestoneID,
			MilestoneName:       iss.MilestoneName,
			UpdatedAt:           iss.UpdatedAt,
			LiveTabs:            liveTabs,
			Branch:              branch,
			Worktree:            wt,
			PR:                  overlay.PR,
			DirectDependents:    directDeps,
			RecommendedStrategy: rec,
		})
	}

	downstreamMap := collectDownstreamBlockers(g, byKey, targetSet)
	downstreamKeys := make([]string, 0, len(downstreamMap))
	for k := range downstreamMap {
		downstreamKeys = append(downstreamKeys, k)
	}
	sortKeysByIdentifier(downstreamKeys)

	for _, dk := range downstreamKeys {
		iss := byKey[dk]
		blockedByTargets := downstreamMap[dk]
		sortKeysByIdentifier(blockedByTargets)
		wouldBacklog := in.KeepLaterWavesBacklog && iss.CanonicalState == linear.StateReady && !hasChildren[dk]
		if wouldBacklog {
			res.Summary.LaterWaveBacklogCount++
		}
		res.DownstreamBlockers = append(res.DownstreamBlockers, RetargetDownstreamIssue{
			Identifier:         iss.Identifier,
			Title:              iss.Title,
			CanonicalState:     iss.CanonicalState,
			MilestoneName:      iss.MilestoneName,
			BlockedByTargets:   blockedByTargets,
			WouldMoveToBacklog: wouldBacklog,
		})
	}
	res.Summary.DownstreamCount = len(res.DownstreamBlockers)

	return res, nil
}

// ApplyRetarget validates targets (including optional updatedAt concurrency
// checks and cycle-safety for block rewiring), optionally pauses dispatch, and
// applies keep_issue or replace_issue retargeting plus later-wave Backlog
// deferral.
func ApplyRetarget(ctx context.Context, client RetargetLinearClient, g *linear.PlanGraph, env RetargetEnv, in RetargetApplyInput) (RetargetApplyResult, error) {
	if client == nil {
		return RetargetApplyResult{}, errors.New("planmachine: Linear client is required")
	}
	if g == nil {
		return RetargetApplyResult{}, errors.New("planmachine: graph is required")
	}
	if len(in.Targets) == 0 {
		return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: "at least one retarget target is required"}
	}

	byKey, hasChildren := indexGraphIssues(g)
	seenTargets := make(map[string]bool, len(in.Targets))
	targetSet := make(map[string]bool, len(in.Targets))

	type validatedTarget struct {
		input        RetargetTargetInput
		issue        linear.Issue
		fresh        linear.Issue
		schema       linear.TeamSchema
		stateName    string
		stateID      string
		cancelID     string
		replMode     linear.ExecutionMode
		modeExplicit bool
		replRepo     string
		replTitle    string
		replDesc     string
	}

	schemaCache := make(map[string]linear.TeamSchema)
	loadSchema := func(teamID string) (linear.TeamSchema, error) {
		if sc, ok := schemaCache[teamID]; ok {
			return sc, nil
		}
		sc, err := client.GetTeamSchema(ctx, teamID)
		if err != nil {
			return linear.TeamSchema{}, err
		}
		schemaCache[teamID] = sc
		return sc, nil
	}

	validated := make([]validatedTarget, 0, len(in.Targets))
	for _, rawT := range in.Targets {
		key := strings.ToUpper(strings.TrimSpace(rawT.IssueKey))
		if key == "" {
			return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: "target issue_key is required"}
		}
		if seenTargets[key] {
			return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: fmt.Sprintf("duplicate target issue %s", key)}
		}
		seenTargets[key] = true
		targetSet[key] = true

		strat, err := ParseRetargetStrategy(string(rawT.Strategy))
		if err != nil {
			return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: err.Error()}
		}
		rawT.Strategy = strat

		iss, ok := byKey[key]
		if !ok {
			return RetargetApplyResult{}, &RetargetValidationError{Code: "not_found", Message: fmt.Sprintf("issue %s is not in this plan", key)}
		}
		if hasChildren[key] {
			return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: fmt.Sprintf("container issue %s cannot be retargeted directly; target its leaf sub-issues", key)}
		}

		desiredStateRaw := strings.TrimSpace(rawT.TargetState)
		if strat == RetargetReplaceIssue {
			desiredStateRaw = strings.TrimSpace(rawT.ReplacementState)
		}
		desiredState, err := normalizeRetargetDestinationState(desiredStateRaw)
		if err != nil {
			return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: err.Error()}
		}

		var replMode linear.ExecutionMode
		modeExplicit := strings.TrimSpace(rawT.ReplacementMode) != ""
		if modeExplicit {
			parsedMode, merr := linear.ParseExecutionMode(rawT.ReplacementMode)
			if merr != nil {
				return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: merr.Error()}
			}
			replMode = parsedMode
		} else {
			replMode, _ = linear.ResolveExecutionMode(iss, g.Project.Policy)
		}

		fresh, err := client.GetIssue(ctx, iss.ID)
		if err != nil {
			return RetargetApplyResult{}, err
		}
		if rawTS := strings.TrimSpace(rawT.ExpectedUpdatedAt); rawTS != "" {
			expTS, perr := time.Parse(time.RFC3339Nano, rawTS)
			if perr != nil {
				return RetargetApplyResult{}, &RetargetValidationError{Code: "invalid_request", Message: "expected_updated_at must be an RFC3339 timestamp"}
			}
			if !fresh.UpdatedAt.UTC().Truncate(time.Millisecond).Equal(expTS.UTC().Truncate(time.Millisecond)) {
				return RetargetApplyResult{}, &StaleIssueError{
					Issue:                 fresh.Identifier,
					CurrentState:          cmp.Or(fresh.StateName, fresh.CanonicalState),
					CurrentCanonicalState: fresh.CanonicalState,
					CurrentUpdatedAt:      fresh.UpdatedAt,
				}
			}
		}

		schema, err := loadSchema(fresh.TeamID)
		if err != nil {
			return RetargetApplyResult{}, err
		}
		destStateID, ok := schema.FindStateID(desiredState)
		if !ok {
			return RetargetApplyResult{}, &MissingStateError{TeamKey: fresh.TeamKey, State: desiredState}
		}
		var cancelID string
		if strat == RetargetReplaceIssue {
			cid, cok := schema.FindStateID(linear.StateCanceled)
			if !cok {
				return RetargetApplyResult{}, &MissingStateError{TeamKey: fresh.TeamKey, State: linear.StateCanceled}
			}
			cancelID = cid
			if err := validateReplacementCycleSafety(g, byKey, fresh); err != nil {
				return RetargetApplyResult{}, err
			}
		}

		replRepo := strings.TrimSpace(rawT.ReplacementRepo)
		if replRepo == "" {
			replRepo = fresh.Repo
		}
		replTitle := strings.TrimSpace(rawT.ReplacementTitle)
		if replTitle == "" {
			replTitle = fresh.Title
		}
		replDesc := strings.TrimSpace(rawT.ReplacementDescription)
		if replDesc == "" {
			replDesc = fresh.Description
		}

		validated = append(validated, validatedTarget{
			input:        rawT,
			issue:        iss,
			fresh:        fresh,
			schema:       schema,
			stateName:    desiredState,
			stateID:      destStateID,
			cancelID:     cancelID,
			replMode:     replMode,
			modeExplicit: modeExplicit,
			replRepo:     replRepo,
			replTitle:    replTitle,
			replDesc:     replDesc,
		})
	}

	// 1. Pause dispatch first if requested and not already paused.
	paused := linear.IsPlanPaused(g.Project)
	projState := g.Project.State
	if in.PauseDispatch && !paused {
		nextState, nowPaused, err := PausePlan(ctx, client, g, true)
		if err != nil {
			return RetargetApplyResult{}, err
		}
		projState = nextState
		paused = nowPaused
	}

	// 2. Apply retarget targets in two passes for replace_issue so multi-target
	// replacements (including reverse-order [B, A] chains) resolve all
	// replacement IDs before rewiring edges, deduplicating (fromID, toID).
	replacementByOldKey := make(map[string]linear.Issue)
	replacementByOldID := make(map[string]linear.Issue)
	preservedCountByKey := make(map[string]int)
	outcomeByKey := make(map[string]RetargetTargetOutcome, len(validated))

	// Pass 1: apply keep_issue targets and create all replacement issues + evidence.
	for _, vt := range validated {
		//exhaustive:enforce
		switch vt.input.Strategy {
		case RetargetKeepIssue:
			note := formatRetargetKeepComment(vt.stateName, vt.input.Reason)
			if _, cerr := client.CreateComment(ctx, vt.fresh.ID, note); cerr != nil {
				return RetargetApplyResult{}, cerr
			}
			moved, uerr := client.UpdateIssueState(ctx, vt.fresh.ID, vt.stateID)
			if uerr != nil {
				return RetargetApplyResult{}, uerr
			}
			outcomeByKey[vt.fresh.Identifier] = RetargetTargetOutcome{
				IssueKey: vt.fresh.Identifier,
				Strategy: RetargetKeepIssue,
				State:    cmp.Or(moved.CanonicalState, vt.stateName),
			}

		case RetargetReplaceIssue:
			labelIDs := buildReplacementLabelIDs(vt.fresh, vt.schema, vt.replRepo, vt.replMode, vt.modeExplicit)
			created, cerr := client.CreateIssue(ctx, linear.CreateIssueInput{
				TeamID:      vt.fresh.TeamID,
				ProjectID:   g.Project.ID,
				Title:       vt.replTitle,
				Description: vt.replDesc,
				StateID:     vt.stateID,
				LabelIDs:    labelIDs,
				ParentID:    vt.fresh.ParentID,
			})
			if cerr != nil {
				return RetargetApplyResult{}, cerr
			}
			if vt.fresh.MilestoneID != "" {
				msID := vt.fresh.MilestoneID
				if updated, merr := client.UpdateIssueMilestone(ctx, created.ID, &msID); merr == nil {
					created = updated
				} else {
					return RetargetApplyResult{}, merr
				}
			}
			replacementByOldKey[vt.fresh.Identifier] = created
			replacementByOldID[vt.fresh.ID] = created

			overlay := env.Overlays[vt.fresh.Identifier]
			preservedURLs := linear.PreservedConsolidationURLs(vt.fresh, created)
			if overlay.PR != nil && overlay.PR.URL != "" && !slices.Contains(preservedURLs, overlay.PR.URL) {
				preservedURLs = append(preservedURLs, overlay.PR.URL)
			}
			preservedCountByKey[vt.fresh.Identifier] = len(preservedURLs)
			evidenceComment := formatRetargetReplacementComment(vt.fresh, overlay, vt.input.Reason, preservedURLs)
			if _, cmErr := client.CreateComment(ctx, created.ID, evidenceComment); cmErr != nil {
				return RetargetApplyResult{}, cmErr
			}
		}
	}

	// Pass 2: rewire blocks edges with complete replacement maps, link related,
	// and mark replaced issues Superseded + Canceled.
	createdBlockEdges := make(map[[2]string]bool)
	for _, vt := range validated {
		if vt.input.Strategy != RetargetReplaceIssue {
			continue
		}
		created := replacementByOldKey[vt.fresh.Identifier]
		var rewiredIn, rewiredOut []string
		seenIn := make(map[string]bool)

		for _, bKey := range vt.fresh.BlockedBy {
			var blockerID, blockerKey string
			if repl, ok := replacementByOldKey[bKey]; ok {
				blockerID = repl.ID
				blockerKey = repl.Identifier
			} else if bIss, ok := byKey[bKey]; ok {
				blockerID = bIss.ID
				blockerKey = bIss.Identifier
			}
			if blockerID == "" || blockerID == created.ID {
				continue
			}
			edgeKey := [2]string{blockerID, created.ID}
			if !createdBlockEdges[edgeKey] {
				createdBlockEdges[edgeKey] = true
				if _, relErr := client.CreateBlockRelation(ctx, blockerID, created.ID); relErr != nil {
					return RetargetApplyResult{}, relErr
				}
			}
			if !seenIn[blockerKey] {
				seenIn[blockerKey] = true
				rewiredIn = append(rewiredIn, blockerKey)
			}
		}

		handledOut := make(map[string]bool)
		for _, rel := range vt.fresh.BlockRelationIDs {
			if !strings.EqualFold(strings.TrimSpace(rel.Type), "blocks") {
				continue
			}
			depID := rel.TargetID
			depKey := rel.TargetKey
			if repl, ok := replacementByOldKey[rel.TargetKey]; ok {
				depID = repl.ID
				depKey = repl.Identifier
			} else if repl, ok := replacementByOldID[rel.TargetID]; ok {
				depID = repl.ID
				depKey = repl.Identifier
			} else if depID == "" {
				if dIss, ok := byKey[depKey]; ok {
					depID = dIss.ID
				}
			}
			if depID != "" && depID != created.ID && !handledOut[depID] {
				handledOut[depID] = true
				edgeKey := [2]string{created.ID, depID}
				if !createdBlockEdges[edgeKey] {
					createdBlockEdges[edgeKey] = true
					if _, relErr := client.CreateBlockRelation(ctx, created.ID, depID); relErr != nil {
						return RetargetApplyResult{}, relErr
					}
				}
				rewiredOut = append(rewiredOut, cmp.Or(depKey, depID))
			}
			if rel.ID != "" {
				if delErr := client.DeleteRelation(ctx, rel.ID); delErr != nil {
					return RetargetApplyResult{}, delErr
				}
			}
		}
		for _, depKey := range vt.fresh.Blocks {
			var depID, outKey string
			if repl, ok := replacementByOldKey[depKey]; ok {
				depID = repl.ID
				outKey = repl.Identifier
			} else if dIss, ok := byKey[depKey]; ok {
				depID = dIss.ID
				outKey = dIss.Identifier
			}
			if depID == "" || depID == created.ID || handledOut[depID] {
				continue
			}
			handledOut[depID] = true
			edgeKey := [2]string{created.ID, depID}
			if !createdBlockEdges[edgeKey] {
				createdBlockEdges[edgeKey] = true
				if _, relErr := client.CreateBlockRelation(ctx, created.ID, depID); relErr != nil {
					return RetargetApplyResult{}, relErr
				}
			}
			rewiredOut = append(rewiredOut, outKey)
		}

		if _, relErr := client.CreateRelatedRelation(ctx, vt.fresh.ID, created.ID); relErr != nil {
			return RetargetApplyResult{}, relErr
		}

		supComment := linear.FormatConsolidationSourceComment(
			linear.ConsolidationModeSupersede,
			created.Identifier,
			created.URL,
			created.Title,
			vt.input.Reason,
		)
		if _, cmErr := client.CreateComment(ctx, vt.fresh.ID, supComment); cmErr != nil {
			return RetargetApplyResult{}, cmErr
		}
		if _, stErr := client.UpdateIssueState(ctx, vt.fresh.ID, vt.cancelID); stErr != nil {
			return RetargetApplyResult{}, stErr
		}

		sortKeysByIdentifier(rewiredIn)
		sortKeysByIdentifier(rewiredOut)
		outcomeByKey[vt.fresh.Identifier] = RetargetTargetOutcome{
			IssueKey:           vt.fresh.Identifier,
			Strategy:           RetargetReplaceIssue,
			State:              linear.StateCanceled,
			ReplacementKey:     created.Identifier,
			ReplacementURL:     created.URL,
			ReplacementState:   vt.stateName,
			RewiredIncoming:    rewiredIn,
			RewiredOutgoing:    rewiredOut,
			PreservedLinkCount: preservedCountByKey[vt.fresh.Identifier],
		}
	}

	outcomes := make([]RetargetTargetOutcome, 0, len(validated))
	for _, vt := range validated {
		outcomes = append(outcomes, outcomeByKey[vt.fresh.Identifier])
	}

	// 3. Keep later waves in Backlog if requested.
	deferred := []string{}
	if in.KeepLaterWavesBacklog {
		downstreamMap := collectDownstreamBlockers(g, byKey, targetSet)
		downstreamKeys := make([]string, 0, len(downstreamMap))
		for k := range downstreamMap {
			downstreamKeys = append(downstreamKeys, k)
		}
		sortKeysByIdentifier(downstreamKeys)
		for _, dk := range downstreamKeys {
			if targetSet[dk] {
				continue
			}
			dIss := byKey[dk]
			if hasChildren[dk] || dIss.CanonicalState != linear.StateReady {
				continue
			}
			sc, err := loadSchema(dIss.TeamID)
			if err != nil {
				return RetargetApplyResult{}, err
			}
			backlogID, ok := sc.FindStateID(linear.StateBacklog)
			if !ok {
				return RetargetApplyResult{}, &MissingStateError{TeamKey: dIss.TeamKey, State: linear.StateBacklog}
			}
			if _, err := client.UpdateIssueState(ctx, dIss.ID, backlogID); err != nil {
				return RetargetApplyResult{}, err
			}
			deferred = append(deferred, dIss.Identifier)
		}
	}

	liveWorkers := 0
	for _, iss := range g.Issues {
		if len(env.Overlays[iss.Identifier].LiveTabs) > 0 {
			liveWorkers++
		}
	}

	return RetargetApplyResult{
		ProjectSlug:       g.Project.SlugID,
		Paused:            paused,
		ProjectState:      projState,
		Outcomes:          outcomes,
		DeferredToBacklog: deferred,
		LiveWorkers:       liveWorkers,
	}, nil
}

func indexGraphIssues(g *linear.PlanGraph) (map[string]linear.Issue, map[string]bool) {
	byKey := make(map[string]linear.Issue, len(g.Issues))
	hasChildren := make(map[string]bool)
	for _, iss := range g.Issues {
		byKey[iss.Identifier] = iss
		if iss.HasSubIssues {
			hasChildren[iss.Identifier] = true
		}
		if iss.ParentKey != "" {
			hasChildren[iss.ParentKey] = true
		}
	}
	return byKey, hasChildren
}

func selectPreviewTargets(
	g *linear.PlanGraph,
	byKey map[string]linear.Issue,
	hasChildren map[string]bool,
	issueKeys []string,
) ([]linear.Issue, error) {
	if len(issueKeys) > 0 {
		seen := make(map[string]bool, len(issueKeys))
		out := make([]linear.Issue, 0, len(issueKeys))
		for _, raw := range issueKeys {
			key := strings.ToUpper(strings.TrimSpace(raw))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			iss, ok := byKey[key]
			if !ok {
				return nil, &RetargetValidationError{Code: "not_found", Message: fmt.Sprintf("issue %s is not in this plan", key)}
			}
			out = append(out, iss)
		}
		return out, nil
	}

	var out []linear.Issue
	for _, iss := range g.Issues {
		if hasChildren[iss.Identifier] {
			continue
		}
		switch iss.CanonicalState {
		case linear.StateInProgress, linear.StateInReview, linear.StateReady:
			out = append(out, iss)
		}
	}
	return out, nil
}

func collectDownstreamBlockers(
	g *linear.PlanGraph,
	byKey map[string]linear.Issue,
	targetSet map[string]bool,
) map[string][]string {
	downstream := make(map[string]map[string]bool)
	for targetKey := range targetSet {
		tIss, ok := byKey[targetKey]
		if !ok {
			continue
		}
		visited := map[string]bool{targetKey: true}
		queue := append([]string(nil), tIss.Blocks...)
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if visited[cur] {
				continue
			}
			visited[cur] = true
			dIss, exists := byKey[cur]
			if !exists {
				continue
			}
			if dIss.CanonicalState == linear.StateDone || dIss.CanonicalState == linear.StateCanceled || dIss.CanonicalState == linear.StateDuplicate {
				continue
			}
			if !targetSet[cur] {
				set := downstream[cur]
				if set == nil {
					set = make(map[string]bool)
					downstream[cur] = set
				}
				set[targetKey] = true
			}
			queue = append(queue, dIss.Blocks...)
		}
	}
	out := make(map[string][]string, len(downstream))
	for dk, set := range downstream {
		list := make([]string, 0, len(set))
		for tk := range set {
			list = append(list, tk)
		}
		out[dk] = list
	}
	return out
}

func normalizeRetargetDestinationState(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return linear.StateBacklog, nil
	}
	switch strings.ToLower(trimmed) {
	case "backlog":
		return linear.StateBacklog, nil
	case "ready", "todo":
		return linear.StateReady, nil
	default:
		return "", fmt.Errorf("retarget destination state %q must be Backlog or Todo/Ready", raw)
	}
}

func validateReplacementCycleSafety(g *linear.PlanGraph, byKey map[string]linear.Issue, old linear.Issue) error {
	for _, bKey := range old.BlockedBy {
		if bKey == old.Identifier {
			return &RetargetValidationError{
				Code:    "retarget_cycle",
				Message: fmt.Sprintf("cannot rewire %s: issue already blocks itself", old.Identifier),
			}
		}
		if slices.Contains(old.Blocks, bKey) {
			return &RetargetValidationError{
				Code:    "retarget_cycle",
				Message: fmt.Sprintf("cannot rewire %s: %s both blocks and is blocked by %s", old.Identifier, bKey, old.Identifier),
			}
		}
	}
	if len(old.BlockedBy) == 0 || len(old.Blocks) == 0 {
		return nil
	}

	incomingSet := make(map[string]bool, len(old.BlockedBy))
	for _, b := range old.BlockedBy {
		incomingSet[b] = true
	}

	visited := map[string]bool{old.Identifier: true}
	queue := append([]string(nil), old.Blocks...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if incomingSet[cur] {
			return &RetargetValidationError{
				Code:    "retarget_cycle",
				Message: fmt.Sprintf("cannot rewire blocks edges for %s: downstream %s reaches incoming blocker %s (cycle)", old.Identifier, cur, cur),
			}
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		if iss, ok := byKey[cur]; ok {
			queue = append(queue, iss.Blocks...)
		}
	}
	_ = g
	return nil
}

func buildReplacementLabelIDs(old linear.Issue, schema linear.TeamSchema, repo string, mode linear.ExecutionMode, modeExplicit bool) []string {
	var ids []string
	seen := make(map[string]bool)
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if mode != "" {
		if id, ok := schema.FindGroupedLabelID("exec", string(mode)); ok {
			add(id)
		}
	}
	if strings.TrimSpace(repo) != "" {
		if id, ok := schema.FindGroupedLabelID("repo", strings.TrimSpace(repo)); ok {
			add(id)
		}
	}
	if !modeExplicit && old.Kind != "" {
		if id, ok := schema.FindGroupedLabelID("kind", old.Kind); ok {
			add(id)
		}
	}
	return ids
}

func formatRetargetKeepComment(targetState, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Retargeted by Plan Machine: kept issue for new attempt (state -> `%s`).", targetState)
	if r := strings.TrimSpace(reason); r != "" {
		fmt.Fprintf(&b, "\n- Reason: %s", r)
	}
	return b.String()
}

func formatRetargetReplacementComment(
	old linear.Issue,
	overlay RetargetIssueOverlay,
	reason string,
	preservedURLs []string,
) string {
	base := linear.FormatConsolidationTargetComment(
		linear.ConsolidationModeSupersede,
		old.Identifier,
		old.URL,
		old.Title,
		reason,
		preservedURLs,
		old.Blocks,
		old.BlockedBy,
		old.Related,
	)
	var extra []string
	if overlay.Branch != "" {
		extra = append(extra, fmt.Sprintf("- Previous branch: `%s`", overlay.Branch))
	}
	if overlay.WorktreePath != "" {
		extra = append(extra, fmt.Sprintf("- Previous worktree: `%s`", overlay.WorktreePath))
	}
	if overlay.PR != nil && overlay.PR.URL != "" {
		extra = append(extra, fmt.Sprintf("- Previous PR #%d (%s): %s", overlay.PR.Number, overlay.PR.State, overlay.PR.URL))
	}
	if old.Result != nil && strings.TrimSpace(old.Result.Body) != "" {
		excerpt := textclip.Truncate(strings.TrimSpace(old.Result.Body), maxRetargetResultExcerpt)
		extra = append(extra, "- Previous `## Result` excerpt:\n\n"+excerpt)
	}
	if len(extra) == 0 {
		return base
	}
	return base + "\n" + strings.Join(extra, "\n")
}

func sortKeysByIdentifier(keys []string) {
	slices.SortFunc(keys, compareIdentifier)
}

func compareIdentifier(a, b string) int {
	pa, na, oka := splitIdentifier(a)
	pb, nb, okb := splitIdentifier(b)
	if oka && okb && pa == pb {
		return cmp.Compare(na, nb)
	}
	return strings.Compare(a, b)
}

func splitIdentifier(id string) (string, int, bool) {
	prefix, numStr, ok := strings.Cut(id, "-")
	if !ok {
		return "", 0, false
	}
	n, err := strconv.Atoi(numStr)
	if err != nil {
		return "", 0, false
	}
	return prefix, n, true
}
