package linear

import (
	"strings"
	"time"
)

// Authority is a closed-set Plan Machine project authority preset.
type Authority string

// Authority presets set at the Linear Project level (Project.content ## Policy).
const (
	AuthorityExplore = "explore"
	AuthorityBuild   = "build"
	AuthorityDeliver = "deliver"
)

// MergeMode is a closed-set Plan Machine merge strategy preset.
type MergeMode string

// ProjectStatusType is the closed-set Linear workspace project status category.
type ProjectStatusType string

const (
	ProjectStatusBacklog   ProjectStatusType = "backlog"
	ProjectStatusPlanned   ProjectStatusType = "planned"
	ProjectStatusStarted   ProjectStatusType = "started"
	ProjectStatusPaused    ProjectStatusType = "paused"
	ProjectStatusCompleted ProjectStatusType = "completed"
	ProjectStatusCanceled  ProjectStatusType = "canceled"
)

// ProjectStatus is one workspace-level Linear project status row.
type ProjectStatus struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Type ProjectStatusType `json:"type"`
}

// Merge modes controlling same-repo build blocker satisfaction.
const (
	MergeModeCherryPickLadder  = "cherry-pick-ladder"
	MergeModeStackedPRs        = "stacked-prs"
	MergeModeMergeAuto         = "merge-auto"
	MergeModeIntegrationBranch = "integration-branch"
	MergeModePlain             = "plain"
)

// ExecutionMode is the closed-set Plan Machine execution mode for a plan issue.
type ExecutionMode string

const (
	ExecutionModeFab      ExecutionMode = "fab"
	ExecutionModeCode     ExecutionMode = "code"
	ExecutionModeAgent    ExecutionMode = "agent"
	ExecutionModeOperator ExecutionMode = "operator"
	ExecutionModeHuman    ExecutionMode = "human"
)

// ExecutionModeSource identifies where an issue's effective execution mode came from.
type ExecutionModeSource string

const (
	ExecutionModeSourceIssue       ExecutionModeSource = "issue"
	ExecutionModeSourcePlanDefault ExecutionModeSource = "plan_default"
	ExecutionModeSourceUnset       ExecutionModeSource = "unset"
)

// Plan issue kinds (mutually-exclusive `kind` label group).
const (
	KindBuild     = "build"
	KindResearch  = "research"
	KindPrototype = "prototype"
	KindDecision  = "decision"
	KindGate      = "gate"
)

// Canonical workflow state names used by Plan Machine.
// Standard Linear `Todo` is normalized to StateReady transparently.
const (
	StateBacklog    = "Backlog"
	StateReady      = "Ready"
	StateNeedsInput = "Needs Input"
	StateInProgress = "In Progress"
	StateInReview   = "In Review"
	StateDone       = "Done"
	StateCanceled   = "Canceled"
	StateDuplicate  = "Duplicate"
)

// AlertKind is the closed-set Plan Machine derived Needs You alert category
// detected from an issue's Plan Machine lifecycle comments.
type AlertKind string

const (
	AlertEscalated          AlertKind = "escalated"
	AlertDrift              AlertKind = "drift"
	AlertFailClosed         AlertKind = "fail_closed"
	AlertOperatorHold       AlertKind = "operator_hold"
	AlertBaseBranchMismatch AlertKind = "base_branch_mismatch"
)

// Canonical Plan Machine lifecycle comment prefixes shared between
// internal/linear (alert derivation) and internal/planmachine (tick & cards).
const (
	DriftCommentPrefix              = "Upstream ## Result drift detected by Plan Machine:"
	OperatorHoldCommentPrefix       = "Escalated by Plan Machine (operator hold):"
	BaseBranchMismatchCommentPrefix = "Old-base PR flagged by Plan Machine:"
	EscalatedCommentPrefix          = "Escalated by Plan Machine:"
	MissingResultCommentPrefix = "Escalated by Plan Machine: worker finished without posting a ## Result comment."
	FailClosedCommentPrefix    = "Fail-closed by Plan Machine:"

	RetryCommentPrefix      = "Retry requested"
	RetryHintCommentPrefix  = "Retry hint:"
	DispatchedCommentPrefix = "Dispatched in "
	SupersededCommentPrefix = "Superseded by "
)

// Actors owning an issue kind.
const (
	ActorAI    = "ai"
	ActorHuman = "human"
)

// DefaultReviewCap is the default per-plan cap on open unreviewed PRs.
const DefaultReviewCap = 3

// PlanProjectLabel is the workspace-scoped Linear Project Label marking
// Linear projects that are tracked as Grid plans.
const PlanProjectLabel = "plan"

// PlanProjectLabelColor is the default color used when provisioning the `plan`
// workspace project label in Linear.
const PlanProjectLabelColor = "#22c55e"

// ProjectLabel is a workspace-scoped Linear Project Label.
type ProjectLabel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// Organization represents a Linear workspace organization.
type Organization struct {
	ID     string `json:"id"`
	URLKey string `json:"url_key"`
	Name   string `json:"name"`
}

// Viewer represents the authenticated Linear user and their organization.
type Viewer struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Email        string        `json:"email"`
	Organization *Organization `json:"organization,omitempty"`
}

// TeamRef is a lightweight Linear team identifier.
type TeamRef struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// WorkflowState is one team workflow state in Linear.
type WorkflowState struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Color string `json:"color,omitempty"`
}

// Label is one team label or label group in Linear.
type Label struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsGroup    bool   `json:"is_group,omitempty"`
	ParentID   string `json:"parent_id,omitempty"`
	ParentName string `json:"parent_name,omitempty"`
}

// TeamSchema holds the cached workflow states and label groups for a team.
type TeamSchema struct {
	TeamID    string          `json:"team_id"`
	TeamKey   string          `json:"team_key"`
	States    []WorkflowState `json:"states"`
	Labels    []Label         `json:"labels"`
	FetchedAt time.Time       `json:"fetched_at"`
}

// ProjectPolicy is parsed from Project.content's `## Policy` (or legacy
// `## Defaults`) section.
type ProjectPolicy struct {
	Authority   string        `json:"authority"`
	MergeMode   string        `json:"merge_mode"`
	ReviewCap   int           `json:"review_cap"`
	DefaultRepo string        `json:"default_repo,omitempty"`
	OwnerHost   string        `json:"owner_host,omitempty"`
	BaseBranch  string        `json:"base_branch,omitempty"`
	DefaultMode ExecutionMode `json:"default_mode,omitempty"`
	Paused      bool          `json:"paused,omitempty"`
}

// PolicyPatch carries partial-merge updates to Project.content `## Policy`.
// Nil fields leave the corresponding policy key untouched; setting DefaultRepo,
// OwnerHost, BaseBranch, or DefaultMode to "" clears that key.
type PolicyPatch struct {
	Authority   *string `json:"authority,omitempty"`
	MergeMode   *string `json:"merge_mode,omitempty"`
	ReviewCap   *int    `json:"review_cap,omitempty"`
	DefaultRepo *string `json:"default_repo,omitempty"`
	OwnerHost   *string `json:"owner_host,omitempty"`
	BaseBranch  *string `json:"base_branch,omitempty"`
	DefaultMode *string `json:"default_mode,omitempty"`
	Paused      *bool   `json:"paused,omitempty"`
}

// ProjectSummary is one row returned by ListProjects or ListProjectsByLabel.
type ProjectSummary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	SlugID    string    `json:"slug_id"`
	State     string    `json:"state"`
	URL       string    `json:"url"`
	OrgSlug   string    `json:"org_slug,omitempty"`
	OrgName   string    `json:"org_name,omitempty"`
	Labels    []string  `json:"labels,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// HasLabel reports whether the project carries label name (case-insensitive trimmed match).
func (p ProjectSummary) HasLabel(name string) bool {
	want := strings.TrimSpace(name)
	if want == "" {
		return false
	}
	for _, l := range p.Labels {
		if strings.EqualFold(strings.TrimSpace(l), want) {
			return true
		}
	}
	return false
}

// Project is the full Linear Project metadata and Overview Map.
type Project struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	SlugID      string        `json:"slug_id"`
	State       string        `json:"state"`
	URL         string        `json:"url"`
	Description string        `json:"description,omitempty"`
	Content     string        `json:"content,omitempty"`
	UpdatedAt   time.Time     `json:"updated_at"`
	Teams       []TeamRef     `json:"teams,omitempty"`
	Policy      ProjectPolicy `json:"policy"`
}

// Comment is one Linear issue comment.
type Comment struct {
	ID        string    `json:"id"`
	Body      string    `json:"body"`
	UserName  string    `json:"user_name,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ResultRecord is the latest `## Result` handoff comment on an issue.
type ResultRecord struct {
	CommentID string    `json:"comment_id"`
	Body      string    `json:"body"`
	Hash      string    `json:"hash"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RelationRef describes one directed Linear issue relation.
type RelationRef struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	TargetID  string `json:"target_id"`
	TargetKey string `json:"target_key"`
}

// TargetContext identifies the resolved Linear account, team, and project for
// a planning operation (printed prior to mutations in human mode and embedded
// in --json receipts).
type TargetContext struct {
	Account     string `json:"account,omitempty"`
	OrgName     string `json:"org_name,omitempty"`
	TeamKey     string `json:"team_key,omitempty"`
	TeamName    string `json:"team_name,omitempty"`
	ProjectSlug string `json:"project_slug,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
}

// CreateProjectInput carries fields for creating a new Linear Project.
type CreateProjectInput struct {
	Name        string
	TeamIDs     []string
	Description string
	Content     string
	StatusID    string
	LabelIDs    []string
}

// CreateProjectMilestoneInput carries fields for creating a native Linear Project Milestone.
type CreateProjectMilestoneInput struct {
	ProjectID   string
	Name        string
	Description string
	TargetDate  string
	SortOrder   *float64
}

// ProjectMilestone is one native Linear Project Milestone grouping issues in a plan.
type ProjectMilestone struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	TargetDate  string  `json:"target_date,omitempty"`
	SortOrder   float64 `json:"sort_order,omitempty"`
}

// Issue is one piece in a Linear Project plan graph.
type Issue struct {
	ID                   string        `json:"id"`
	Identifier           string        `json:"identifier"`
	Title                string        `json:"title"`
	Description          string        `json:"description,omitempty"`
	URL                  string        `json:"url"`
	TeamID               string        `json:"team_id,omitempty"`
	TeamKey              string        `json:"team_key,omitempty"`
	TeamName             string        `json:"team_name,omitempty"`
	ProjectID            string        `json:"project_id,omitempty"`
	ProjectSlug          string        `json:"project_slug,omitempty"`
	ProjectName          string        `json:"project_name,omitempty"`
	StateID              string        `json:"state_id,omitempty"`
	StateName            string        `json:"state_name"`
	StateType            string        `json:"state_type"`
	CanonicalState       string        `json:"canonical_state"`
	ExecutionMode        ExecutionMode `json:"execution_mode,omitempty"`
	Kind                 string        `json:"kind,omitempty"`
	Actor                string        `json:"actor,omitempty"`
	Repo                 string        `json:"repo,omitempty"`
	Mode                 string        `json:"mode,omitempty"`
	Labels               []string      `json:"labels,omitempty"`
	LabelIDs             []string      `json:"-"`
	MilestoneID          string        `json:"milestone_id,omitempty"`
	MilestoneName        string        `json:"milestone_name,omitempty"`
	ParentID             string        `json:"parent_id,omitempty"`
	ParentKey            string        `json:"parent_key,omitempty"`
	HasSubIssues         bool          `json:"has_sub_issues,omitempty"`
	HasOpenPR            bool          `json:"has_open_pr,omitempty"`
	Blocks               []string      `json:"blocks,omitempty"`
	BlockedBy            []string      `json:"blocked_by,omitempty"`
	BlockRelationIDs     []RelationRef `json:"block_relations,omitempty"`
	Related              []string      `json:"related,omitempty"`
	RelatedRelationIDs   []RelationRef `json:"related_relations,omitempty"`
	DuplicateRelationIDs []RelationRef `json:"duplicate_relations,omitempty"`
	Result               *ResultRecord `json:"result,omitempty"`
	Comments             []Comment     `json:"comments,omitempty"`
	CreatedAt            time.Time     `json:"created_at,omitzero"`
	StartedAt            *time.Time    `json:"started_at,omitempty"`
	CompletedAt          *time.Time    `json:"completed_at,omitempty"`
	UpdatedAt            time.Time     `json:"updated_at"`
}

// PlanGraph is the complete in-memory snapshot of one Linear Project.
type PlanGraph struct {
	Project          Project            `json:"project"`
	Milestones       []ProjectMilestone `json:"milestones,omitempty"`
	Issues           []Issue            `json:"issues"`
	FetchedAt        time.Time          `json:"fetched_at"`
	Stale            bool               `json:"stale,omitempty"`
	StaleReason      string             `json:"stale_reason,omitempty"`
	RateLimitedUntil *time.Time         `json:"rate_limited_until,omitempty"`
}

// CreateIssueInput carries fields for creating a new Linear issue in a project.
type CreateIssueInput struct {
	TeamID      string
	ProjectID   string
	Title       string
	Description string
	StateID     string
	LabelIDs    []string
	ParentID    string
}

// SchemaInitResult summarizes what EnsureTeamSchema found vs. created.
type SchemaInitResult struct {
	TeamID        string   `json:"team_id"`
	TeamKey       string   `json:"team_key"`
	CreatedStates []string `json:"created_states,omitempty"`
	ExistedStates []string `json:"existed_states,omitempty"`
	CreatedLabels []string `json:"created_labels,omitempty"`
	ExistedLabels []string `json:"existed_labels,omitempty"`
}
