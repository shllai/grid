package gridclient

import (
	"context"
	"net/url"
	"time"

	"grid/internal/gridv2"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planmachine"
)

// PlanWake reports one workspace wake after a Plan write.
type PlanWake struct {
	Workspace string `json:"workspace"`
	Loop      bool   `json:"loop"`
}

// PlanRowSummary is the Linear summary embedded on a plan list row.
type PlanRowSummary struct {
	Counts           map[string]int `json:"counts"`
	HITLQuiescent    bool           `json:"hitl_quiescent"`
	PlanComplete     bool           `json:"plan_complete"`
	FetchedAt        time.Time      `json:"fetched_at"`
	Stale            bool           `json:"stale,omitempty"`
	StaleReason      string         `json:"stale_reason,omitempty"`
	RateLimitedUntil *time.Time     `json:"rate_limited_until,omitempty"`
}

// PlanRow is one row from GET /api/plans.
type PlanRow struct {
	SlugID     string   `json:"slug_id"`
	OrgSlug    string   `json:"org_slug,omitempty"`
	OrgName    string   `json:"org_name,omitempty"`
	Workspaces []string `json:"workspaces"`
	Name       string   `json:"name,omitempty"`
	URL        string   `json:"url,omitempty"`
	*PlanRowSummary
	Error string `json:"error,omitempty"`
}

// PlanListResponse is the GET /api/plans payload.
type PlanListResponse struct {
	Configured bool      `json:"configured"`
	Plans      []PlanRow `json:"plans"`
}

// PlanProjectView describes a plan project in GET /api/plans/{id}.
type PlanProjectView struct {
	SlugID  string               `json:"slug_id"`
	OrgSlug string               `json:"org_slug,omitempty"`
	OrgName string               `json:"org_name,omitempty"`
	Name    string               `json:"name"`
	URL     string               `json:"url"`
	Content string               `json:"content"`
	Policy  linear.ProjectPolicy `json:"policy"`
}

// PlanTabView describes a bound tab on a plan issue.
type PlanTabView struct {
	Server       string `json:"server"`
	Session      string `json:"session"`
	WindowID     string `json:"window_id"`
	Workspace    string `json:"workspace,omitempty"`
	TabID        string `json:"tab_id,omitempty"`
	SurfaceID    string `json:"surface_id,omitempty"`
	URL          string `json:"url,omitempty"`
	Name         string `json:"name"`
	AgentState   string `json:"agent_state"`
	IdleDuration string `json:"idle_duration,omitempty"`
	PaneTail     string `json:"pane_tail,omitempty"`
}

// PlanPRView describes an attached PR on a plan issue.
type PlanPRView struct {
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

// PlanOperatorClaimView describes an Operator claim/report attached to an issue.
type PlanOperatorClaimView struct {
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

// PlanIssueView describes one issue on GET /api/plans/{id}.
type PlanIssueView struct {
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
	CanonicalState      string                        `json:"canonical_state"`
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
	Tabs                []PlanTabView                        `json:"tabs"`
	PR                  *PlanPRView                          `json:"pr"`
	OperatorClaim       *PlanOperatorClaimView               `json:"operator_claim,omitempty"`
	RepoRecovery        *planmachine.RepoRecoveryView        `json:"repo_recovery,omitempty"`
	DispatchedBase      string                               `json:"dispatched_base,omitempty"`
	BaseBranchMismatch  *planmachine.BaseBranchMismatchView  `json:"base_branch_mismatch,omitempty"`
	Worktree            *planmachine.PlanWorktreeView        `json:"worktree,omitempty"`
	Preflight           *planmachine.PlanLaunchPreflightView `json:"preflight,omitempty"`
	LaunchError         *operator.AttemptError               `json:"launch_error,omitempty"`
	RetryError          *operator.AttemptError               `json:"retry_error,omitempty"`
}

// PlanExecutionHostOption describes an execution host option in GET /api/plans/{id}.
type PlanExecutionHostOption struct {
	Name         string `json:"name"`
	URL          string `json:"url,omitempty"`
	CanonicalURL string `json:"canonical_url,omitempty"`
	IsLocal      bool   `json:"is_local"`
	Configured   bool   `json:"configured"`
}

// PlanExecutionHostView describes whole-plan execution host status.
type PlanExecutionHostView struct {
	Current             string                    `json:"current"`
	OwnerHost           string                    `json:"owner_host,omitempty"`
	LocalHost           string                    `json:"local_host"`
	IsLocal             bool                      `json:"is_local"`
	ActiveWorkers       []string                  `json:"active_workers"`
	LocalActiveAttempts []string                  `json:"local_active_attempts,omitempty"`
	Hosts               []PlanExecutionHostOption `json:"hosts"`
}

// PlanDiscoverRow is one row returned by GET /api/plans/discover.
type PlanDiscoverRow struct {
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

// PlanDiscoverResponse is the GET /api/plans/discover payload.
type PlanDiscoverResponse struct {
	Configured bool              `json:"configured"`
	Projects   []PlanDiscoverRow `json:"projects"`
}

// PlanLinkResponse is the POST /api/plans/{id}/link and /unlink payload.
type PlanLinkResponse struct {
	SlugID  string `json:"slug_id"`
	Name    string `json:"name"`
	OrgSlug string `json:"org_slug,omitempty"`
	OrgName string `json:"org_name,omitempty"`
	Label   string `json:"label"`
	Linked  bool   `json:"linked"`
	Changed bool   `json:"changed"`
}

// PlanDetailResponse is the GET /api/plans/{id} payload.
type PlanDetailResponse struct {
	Project          PlanProjectView           `json:"project"`
	Milestones       []linear.ProjectMilestone `json:"milestones,omitempty"`
	Workspaces       []string                      `json:"workspaces"`
	ExecutionHost    *PlanExecutionHostView        `json:"execution_host,omitempty"`
	MaxWorkers       int                           `json:"max_workers,omitempty"`
	Issues           []PlanIssueView               `json:"issues"`
	HumanQueue       []string                      `json:"human_queue"`
	ClearQueue       []planmachine.BlockerCard     `json:"clear_queue"`
	QuietSummary     *planmachine.PlanQuietSummary `json:"quiet_summary,omitempty"`
	HITLQuiescent    bool                          `json:"hitl_quiescent"`
	PlanComplete     bool                      `json:"plan_complete"`
	FetchedAt        time.Time                 `json:"fetched_at"`
	Stale            bool                      `json:"stale,omitempty"`
	StaleReason      string                    `json:"stale_reason,omitempty"`
	RateLimitedUntil *time.Time                `json:"rate_limited_until,omitempty"`
}

// PlanBindResponse is the POST /api/plans/{id}/bind response.
type PlanBindResponse struct {
	Workspace     string `json:"workspace"`
	SlugID        string `json:"slug_id"`
	OrgSlug       string `json:"org_slug,omitempty"`
	Name          string `json:"name"`
	Previous      string `json:"previous"`
	OwnerHost     string `json:"owner_host,omitempty"`
	PreviousOwner string `json:"previous_owner,omitempty"`
}

// PlanUnbindResponse is the POST /api/plans/unbind response.
type PlanUnbindResponse struct {
	Workspace    string `json:"workspace"`
	Previous     string `json:"previous"`
	OwnerCleared bool   `json:"owner_cleared"`
}

// PlanPolicyResponse is the POST /api/plans/{id}/policy response.
type PlanPolicyResponse struct {
	ProjectSlug string               `json:"project_slug"`
	Policy      linear.ProjectPolicy `json:"policy"`
	Woke        []PlanWake           `json:"woke"`
	Unreadable  []string             `json:"unreadable"`
}

// PlanAnswerResponse is the POST /api/plans/{id}/issues/{key}/{answer,reject} response.
type PlanAnswerResponse struct {
	Issue      string               `json:"issue"`
	State      string               `json:"state"`
	Result     *linear.ResultRecord `json:"result"`
	Woke       []PlanWake           `json:"woke"`
	Unreadable []string             `json:"unreadable"`
}

// PlanStateResponse is the POST /api/plans/{id}/issues/{key}/state response.
type PlanStateResponse struct {
	Issue      string     `json:"issue"`
	State      string     `json:"state"`
	Woke       []PlanWake `json:"woke"`
	Unreadable []string   `json:"unreadable"`
}

// PlanRetryRequest configures POST /api/plans/{id}/issues/{key}/retry.
type PlanRetryRequest struct {
	Hint         string `json:"hint,omitempty"`
	WorktreeMode string `json:"worktree_mode,omitempty"`
	OpID         string `json:"op_id,omitempty"`
}

// PlanRetryResponse is the POST /api/plans/{id}/issues/{key}/retry response.
type PlanRetryResponse struct {
	Issue            string     `json:"issue"`
	State            string     `json:"state"`
	WorktreeMode     string     `json:"worktree_mode,omitempty"`
	HintCommentID    string     `json:"hint_comment_id,omitempty"`
	OpID             string     `json:"op_id,omitempty"`
	IdempotentReplay bool       `json:"idempotent_replay,omitempty"`
	Woke             []PlanWake `json:"woke"`
	Unreadable       []string   `json:"unreadable"`
}

// PlanCloneAndRetryRequest configures POST /api/plans/{id}/issues/{key}/clone-and-retry.
type PlanCloneAndRetryRequest struct {
	Repo  string `json:"repo,omitempty"`
	URL   string `json:"url,omitempty"`
	Group string `json:"group,omitempty"`
	Hint  string `json:"hint,omitempty"`
	OpID  string `json:"op_id,omitempty"`
}

// PlanCloneAndRetryResponse is the POST /api/plans/{id}/issues/{key}/clone-and-retry response.
type PlanCloneAndRetryResponse struct {
	Issue            string     `json:"issue"`
	State            string     `json:"state"`
	ClonedRepo       string     `json:"cloned_repo"`
	ClonedPath       string     `json:"cloned_path,omitempty"`
	HintCommentID    string     `json:"hint_comment_id,omitempty"`
	OpID             string     `json:"op_id,omitempty"`
	IdempotentReplay bool       `json:"idempotent_replay,omitempty"`
	Woke             []PlanWake `json:"woke"`
	Unreadable       []string   `json:"unreadable"`
}

// PlanResultResponse is the POST /api/plans/{id}/issues/{key}/result response.
type PlanResultResponse struct {
	Issue      string     `json:"issue"`
	CommentID  string     `json:"comment_id"`
	Body       string     `json:"body"`
	Woke       []PlanWake `json:"woke"`
	Unreadable []string   `json:"unreadable"`
}

// PlanChartRequest configures POST /api/plans/{id}/issues/{key}/chart.
type PlanChartRequest struct {
	Server    string `json:"server,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Session   string `json:"session,omitempty"`
}

// PlanChartResponse is the POST /api/plans/{id}/issues/{key}/chart response.
type PlanChartResponse struct {
	Server    string `json:"server"`
	Session   string `json:"session"`
	WindowID  string `json:"window_id"`
	Workspace string `json:"workspace,omitempty"`
	TabID     string `json:"tab_id,omitempty"`
	SurfaceID string `json:"surface_id,omitempty"`
	URL       string `json:"url,omitempty"`
	Created   bool   `json:"created"`
}

// PlanTickRequest configures POST /api/plans/{id}/tick or POST /api/plans/tick.
type PlanTickRequest struct {
	Workspace  string `json:"workspace,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
	MaxWorkers int    `json:"max_workers,omitempty"`
}

// PlanProposeRequest configures POST /api/plans/{id}/propose.
type PlanProposeRequest struct {
	Title     string   `json:"title"`
	Kind      string   `json:"kind,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Repo      string   `json:"repo,omitempty"`
	Parent    string   `json:"parent,omitempty"`
	Desc      string   `json:"desc,omitempty"`
	Blocks    []string `json:"blocks,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
}

// PlanProposeResponse is the POST /api/plans/{id}/propose response.
type PlanProposeResponse struct {
	Issue       linear.Issue `json:"issue"`
	Parent      string       `json:"parent,omitempty"`
	Blocks      []string     `json:"blocks"`
	BlockedBy   []string     `json:"blocked_by"`
	RelationIDs []string     `json:"relation_ids"`
}

// PlanIssueCreateRequest configures POST /api/plans/{id}/issues/create.
type PlanIssueCreateRequest struct {
	Title  string `json:"title"`
	Kind   string `json:"kind,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Repo   string `json:"repo,omitempty"`
	State  string `json:"state,omitempty"`
	Parent string `json:"parent,omitempty"`
	Desc   string `json:"desc,omitempty"`
}

// PlanClaimRequest configures POST /api/plans/{id}/issues/{key}/claim.
type PlanClaimRequest struct {
	TabID string `json:"tab_id,omitempty"`
	OpID  string `json:"op_id,omitempty"`
}

// PlanClaimResponse is the POST /api/plans/{id}/issues/{key}/claim response.
type PlanClaimResponse struct {
	planmachine.ClaimOperatorResult
	OpID             string     `json:"op_id,omitempty"`
	IdempotentReplay bool       `json:"idempotent_replay,omitempty"`
	Woke             []PlanWake `json:"woke"`
	Unreadable       []string   `json:"unreadable"`
}

// PlanReportRequest configures POST /api/plans/{id}/issues/{key}/report.
type PlanReportRequest struct {
	Status        string   `json:"status"`
	Evidence      string   `json:"evidence,omitempty"`
	MissingChecks []string `json:"missing_checks,omitempty"`
	TabID         string   `json:"tab_id,omitempty"`
	OpID          string   `json:"op_id,omitempty"`
}

// PlanReportResponse is the POST /api/plans/{id}/issues/{key}/report response.
type PlanReportResponse struct {
	planmachine.ReportOperatorResult
	OpID             string     `json:"op_id,omitempty"`
	IdempotentReplay bool       `json:"idempotent_replay,omitempty"`
	Woke             []PlanWake `json:"woke"`
	Unreadable       []string   `json:"unreadable"`
}

// PlanIssueModeResponse is the POST /api/plans/{id}/issues/{key}/mode response.
type PlanIssueModeResponse struct {
	Issue         string               `json:"issue"`
	ExecutionMode linear.ExecutionMode `json:"execution_mode"`
	Labels        []string             `json:"labels,omitempty"`
	Woke          []PlanWake           `json:"woke"`
	Unreadable    []string             `json:"unreadable"`
}

func planQuerySuffix(account string, extra ...string) string {
	q := url.Values{}
	if account != "" {
		q.Set("account", account)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if extra[i+1] != "" {
			q.Set(extra[i], extra[i+1])
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// ListPlans calls GET /api/plans.
func (c *Client) ListPlans(ctx context.Context, includeUnbound bool, account string) (PlanListResponse, error) {
	inc := ""
	if includeUnbound {
		inc = "1"
	}
	var out PlanListResponse
	err := c.doGet(ctx, "/api/plans"+planQuerySuffix(account, "include_unbound", inc), DeadlinePlanRead, &out)
	return out, err
}

// DiscoverPlans calls GET /api/plans/discover.
func (c *Client) DiscoverPlans(ctx context.Context, account, query string) (PlanDiscoverResponse, error) {
	var out PlanDiscoverResponse
	err := c.doGet(ctx, "/api/plans/discover"+planQuerySuffix(account, "q", query), DeadlinePlanRead, &out)
	return out, err
}

// LinkPlan calls POST /api/plans/{id}/link.
func (c *Client) LinkPlan(ctx context.Context, id, account string) (PlanLinkResponse, error) {
	var out PlanLinkResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/link"+planQuerySuffix(account), DeadlinePlanWrite, map[string]any{}, &out)
	return out, err
}

// UnlinkPlan calls POST /api/plans/{id}/unlink.
func (c *Client) UnlinkPlan(ctx context.Context, id, account string) (PlanLinkResponse, error) {
	var out PlanLinkResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/unlink"+planQuerySuffix(account), DeadlinePlanWrite, map[string]any{}, &out)
	return out, err
}

// GetPlan calls GET /api/plans/{id}.
func (c *Client) GetPlan(ctx context.Context, id, account string) (PlanDetailResponse, error) {
	var out PlanDetailResponse
	err := c.doGet(ctx, "/api/plans/"+url.PathEscape(id)+planQuerySuffix(account), DeadlinePlanRead, &out)
	return out, err
}

// GetPlanIssue calls GET /api/plans/issues/{key}.
func (c *Client) GetPlanIssue(ctx context.Context, key, account string) (linear.Issue, error) {
	var out linear.Issue
	err := c.doGet(ctx, "/api/plans/issues/"+url.PathEscape(key)+planQuerySuffix(account), DeadlinePlanRead, &out)
	return out, err
}

// BindPlan calls POST /api/plans/{id}/bind.
func (c *Client) BindPlan(ctx context.Context, id, workspace string, takeover bool, account string) (PlanBindResponse, error) {
	var out PlanBindResponse
	body := map[string]any{"server": workspace, "takeover": takeover}
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/bind"+planQuerySuffix(account), DeadlinePlanWrite, body, &out)
	return out, err
}

// UnbindPlan calls POST /api/plans/unbind.
func (c *Client) UnbindPlan(ctx context.Context, workspace, account string) (PlanUnbindResponse, error) {
	var out PlanUnbindResponse
	err := c.doPost(ctx, "/api/plans/unbind"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"workspace": workspace}, &out)
	return out, err
}

// UpdatePlanPolicy calls POST /api/plans/{id}/policy.
func (c *Client) UpdatePlanPolicy(ctx context.Context, id string, patch linear.PolicyPatch, account string) (PlanPolicyResponse, error) {
	var out PlanPolicyResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/policy"+planQuerySuffix(account), DeadlinePlanWrite, patch, &out)
	return out, err
}

// PreviewPlanPolicy calls POST /api/plans/{id}/policy/preview (read-only).
func (c *Client) PreviewPlanPolicy(ctx context.Context, id string, patch linear.PolicyPatch, account string) (planmachine.PolicyPreviewResult, error) {
	var out planmachine.PolicyPreviewResult
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/policy/preview"+planQuerySuffix(account), DeadlinePlanRead, patch, &out)
	return out, err
}

// PlanWorktreeCleanupRequest configures POST /api/plans/{id}/issues/{key}/worktree/cleanup.
type PlanWorktreeCleanupRequest struct {
	OpID string `json:"op_id,omitempty"`
}

// PlanWorktreeCleanupResponse is the POST /api/plans/{id}/issues/{key}/worktree/cleanup response.
type PlanWorktreeCleanupResponse struct {
	Issue            string                       `json:"issue"`
	Removed          bool                         `json:"removed"`
	Path             string                       `json:"path,omitempty"`
	Name             string                       `json:"name,omitempty"`
	Branch           string                       `json:"branch,omitempty"`
	Worktree         planmachine.PlanWorktreeView `json:"worktree"`
	OpID             string                       `json:"op_id,omitempty"`
	IdempotentReplay bool                         `json:"idempotent_replay,omitempty"`
}

// CleanupPlanIssueWorktree calls POST /api/plans/{id}/issues/{key}/worktree/cleanup.
func (c *Client) CleanupPlanIssueWorktree(ctx context.Context, id, key string, req PlanWorktreeCleanupRequest, account string) (PlanWorktreeCleanupResponse, error) {
	var out PlanWorktreeCleanupResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/worktree/cleanup"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// PlanPreflightResponse is the POST /api/plans/{id}/issues/{key}/preflight response.
type PlanPreflightResponse struct {
	Issue     string                              `json:"issue"`
	Preflight planmachine.PlanLaunchPreflightView `json:"preflight"`
}

// PreflightPlanIssue calls POST /api/plans/{id}/issues/{key}/preflight.
func (c *Client) PreflightPlanIssue(ctx context.Context, id, key, account string) (PlanPreflightResponse, error) {
	var out PlanPreflightResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/preflight"+planQuerySuffix(account), DeadlinePlanRead, map[string]any{}, &out)
	return out, err
}

// AnswerPlanIssue calls POST /api/plans/{id}/issues/{key}/answer.
func (c *Client) AnswerPlanIssue(ctx context.Context, id, key, result, gist, account string) (PlanAnswerResponse, error) {
	var out PlanAnswerResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/answer"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"result": result, "gist": gist}, &out)
	return out, err
}

// RejectPlanIssue calls POST /api/plans/{id}/issues/{key}/reject.
func (c *Client) RejectPlanIssue(ctx context.Context, id, key, reason, account string) (PlanAnswerResponse, error) {
	var out PlanAnswerResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/reject"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"reason": reason}, &out)
	return out, err
}

// SetPlanIssueState calls POST /api/plans/{id}/issues/{key}/state.
func (c *Client) SetPlanIssueState(ctx context.Context, id, key, state, account string) (PlanStateResponse, error) {
	var out PlanStateResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/state"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"state": state}, &out)
	return out, err
}

// ChartPlanIssue calls POST /api/plans/{id}/issues/{key}/chart.
func (c *Client) ChartPlanIssue(ctx context.Context, id, key string, req PlanChartRequest, account string) (PlanChartResponse, error) {
	var out PlanChartResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/chart"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// TickPlan calls POST /api/plans/{id}/tick (or POST /api/plans/tick when id is empty).
func (c *Client) TickPlan(ctx context.Context, id string, req PlanTickRequest, account string) (planmachine.TickResult, error) {
	path := "/api/plans/tick"
	if id != "" {
		path = "/api/plans/" + url.PathEscape(id) + "/tick"
	}
	var out planmachine.TickResult
	err := c.doPost(ctx, path+planQuerySuffix(account), DeadlinePlanTick, req, &out)
	return out, err
}

// RetryPlanIssue calls POST /api/plans/{id}/issues/{key}/retry.
func (c *Client) RetryPlanIssue(ctx context.Context, id, key, hint, account string) (PlanRetryResponse, error) {
	return c.RetryPlanIssueWithOptions(ctx, id, key, PlanRetryRequest{Hint: hint}, account)
}

// RetryPlanIssueWithOptions calls POST /api/plans/{id}/issues/{key}/retry with
// optional op_id idempotent replay and reconciliation.
func (c *Client) RetryPlanIssueWithOptions(ctx context.Context, id, key string, req PlanRetryRequest, account string) (PlanRetryResponse, error) {
	if req.OpID == "" {
		if opID, err := gridv2.NewOpID(); err == nil {
			req.OpID = opID
		}
	}
	var out PlanRetryResponse
	path := "/api/plans/" + url.PathEscape(id) + "/issues/" + url.PathEscape(key) + "/retry" + planQuerySuffix(account)
	err := c.doIdempotentPost(ctx, path, req.OpID, DeadlinePlanWrite, req, &out)
	return out, err
}

// CloneAndRetryPlanIssue calls POST /api/plans/{id}/issues/{key}/clone-and-retry
// with op_id idempotent replay and reconciliation.
func (c *Client) CloneAndRetryPlanIssue(ctx context.Context, id, key string, req PlanCloneAndRetryRequest, account string) (PlanCloneAndRetryResponse, error) {
	if req.OpID == "" {
		if opID, err := gridv2.NewOpID(); err == nil {
			req.OpID = opID
		}
	}
	var out PlanCloneAndRetryResponse
	path := "/api/plans/" + url.PathEscape(id) + "/issues/" + url.PathEscape(key) + "/clone-and-retry" + planQuerySuffix(account)
	err := c.doIdempotentPost(ctx, path, req.OpID, DeadlinePlanTick, req, &out)
	return out, err
}

// PostPlanIssueResult calls POST /api/plans/{id}/issues/{key}/result.
func (c *Client) PostPlanIssueResult(ctx context.Context, id, key, result, account string) (PlanResultResponse, error) {
	if id == "" {
		id = "_"
	}
	var out PlanResultResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/result"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"result": result}, &out)
	return out, err
}

// ProposePlanIssue calls POST /api/plans/{id}/propose.
func (c *Client) ProposePlanIssue(ctx context.Context, id string, req PlanProposeRequest, account string) (PlanProposeResponse, error) {
	var out PlanProposeResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/propose"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// CreatePlanIssue calls POST /api/plans/{id}/issues/create.
func (c *Client) CreatePlanIssue(ctx context.Context, id string, req PlanIssueCreateRequest, account string) (linear.Issue, error) {
	var out linear.Issue
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/create"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// ClaimPlanIssue calls POST /api/plans/{id}/issues/{key}/claim.
func (c *Client) ClaimPlanIssue(ctx context.Context, id, key string, req PlanClaimRequest, account string) (PlanClaimResponse, error) {
	if id == "" {
		id = "_"
	}
	if req.OpID == "" {
		if opID, err := gridv2.NewOpID(); err == nil {
			req.OpID = opID
		}
	}
	var out PlanClaimResponse
	path := "/api/plans/" + url.PathEscape(id) + "/issues/" + url.PathEscape(key) + "/claim" + planQuerySuffix(account)
	err := c.doIdempotentPost(ctx, path, req.OpID, DeadlinePlanWrite, req, &out)
	return out, err
}

// ReportPlanIssue calls POST /api/plans/{id}/issues/{key}/report.
func (c *Client) ReportPlanIssue(ctx context.Context, id, key string, req PlanReportRequest, account string) (PlanReportResponse, error) {
	if id == "" {
		id = "_"
	}
	if req.OpID == "" {
		if opID, err := gridv2.NewOpID(); err == nil {
			req.OpID = opID
		}
	}
	var out PlanReportResponse
	path := "/api/plans/" + url.PathEscape(id) + "/issues/" + url.PathEscape(key) + "/report" + planQuerySuffix(account)
	err := c.doIdempotentPost(ctx, path, req.OpID, DeadlinePlanWrite, req, &out)
	return out, err
}

// SetPlanIssueMode calls POST /api/plans/{id}/issues/{key}/mode.
func (c *Client) SetPlanIssueMode(ctx context.Context, id, key, mode, account string) (PlanIssueModeResponse, error) {
	if id == "" {
		id = "_"
	}
	var out PlanIssueModeResponse
	path := "/api/plans/" + url.PathEscape(id) + "/issues/" + url.PathEscape(key) + "/mode" + planQuerySuffix(account)
	err := c.doPost(ctx, path, DeadlinePlanWrite, map[string]string{"mode": mode}, &out)
	return out, err
}

// CommentPlanIssue calls POST /api/plans/{id}/issues/{key}/comment.
func (c *Client) CommentPlanIssue(ctx context.Context, id, key, text, account string) (map[string]any, error) {
	if id == "" {
		id = "_"
	}
	var out map[string]any
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/comment"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"text": text}, &out)
	return out, err
}

// BlockPlanIssue calls POST /api/plans/{id}/issues/{key}/block.
func (c *Client) BlockPlanIssue(ctx context.Context, id, key, target, account string) (map[string]any, error) {
	if id == "" {
		id = "_"
	}
	var out map[string]any
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/block"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"target": target}, &out)
	return out, err
}

// UnblockPlanIssue calls POST /api/plans/{id}/issues/{key}/unblock.
func (c *Client) UnblockPlanIssue(ctx context.Context, id, key, target, account string) (map[string]any, error) {
	if id == "" {
		id = "_"
	}
	var out map[string]any
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/unblock"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"target": target}, &out)
	return out, err
}

// UpdatePlanMap calls POST /api/plans/{id}/map.
func (c *Client) UpdatePlanMap(ctx context.Context, id, decisionKey, gist, account string) (map[string]any, error) {
	var out map[string]any
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/map"+planQuerySuffix(account), DeadlinePlanWrite, map[string]string{"decision": decisionKey, "gist": gist}, &out)
	return out, err
}

// PlanProjectCreateRequest configures POST /api/plans/projects/create.
type PlanProjectCreateRequest struct {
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

// PlanProjectCreateResponse is the POST /api/plans/projects/create payload.
type PlanProjectCreateResponse struct {
	DryRun         bool                 `json:"dry_run"`
	Target         linear.TargetContext `json:"target"`
	Project        *linear.Project      `json:"project,omitempty"`
	Linked         bool                 `json:"linked"`
	PlannedActions []string             `json:"planned_actions,omitempty"`
	Warnings       []string             `json:"warnings,omitempty"`
}

// PlanMilestonesListResponse is the GET /api/plans/{id}/milestones payload.
type PlanMilestonesListResponse struct {
	Target      linear.TargetContext      `json:"target"`
	ProjectSlug string                    `json:"project_slug"`
	ProjectName string                    `json:"project_name"`
	Milestones  []linear.ProjectMilestone `json:"milestones"`
}

// PlanMilestoneCreateRequest configures POST /api/plans/{id}/milestones/create.
type PlanMilestoneCreateRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	TargetDate  string   `json:"target_date,omitempty"`
	SortOrder   *float64 `json:"sort_order,omitempty"`
	Account     string   `json:"account,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
}

// PlanMilestoneCreateResponse is the POST /api/plans/{id}/milestones/create payload.
type PlanMilestoneCreateResponse struct {
	DryRun         bool                    `json:"dry_run"`
	Target         linear.TargetContext    `json:"target"`
	Created        bool                    `json:"created"`
	Milestone      linear.ProjectMilestone `json:"milestone"`
	PlannedActions []string                `json:"planned_actions,omitempty"`
}

// PlanMilestoneAssignRequest configures POST /api/plans/{id}/milestones/assign.
type PlanMilestoneAssignRequest struct {
	Issues    []string `json:"issues"`
	Milestone string   `json:"milestone,omitempty"`
	Clear     bool     `json:"clear,omitempty"`
	Account   string   `json:"account,omitempty"`
	DryRun    bool     `json:"dry_run,omitempty"`
}

// PlanMilestoneAssignResponse is the POST /api/plans/{id}/milestones/assign payload.
type PlanMilestoneAssignResponse struct {
	DryRun         bool                     `json:"dry_run"`
	Target         linear.TargetContext     `json:"target"`
	Milestone      *linear.ProjectMilestone `json:"milestone,omitempty"`
	Cleared        bool                     `json:"cleared,omitempty"`
	Updated        []string                 `json:"updated"`
	Skipped        []string                 `json:"skipped"`
	Changed        bool                     `json:"changed"`
	PlannedActions []string                 `json:"planned_actions,omitempty"`
}

// PlanIssueConsolidateRequest configures POST /api/plans/{id}/issues/{key}/duplicate or /supersede.
type PlanIssueConsolidateRequest struct {
	Target          string `json:"target"`
	Reason          string `json:"reason,omitempty"`
	NoPreserveLinks bool   `json:"no_preserve_links,omitempty"`
	Account         string `json:"account,omitempty"`
	DryRun          bool   `json:"dry_run,omitempty"`
}

// PlanIssueConsolidateResponse is the POST /api/plans/{id}/issues/{key}/duplicate or /supersede payload.
type PlanIssueConsolidateResponse struct {
	DryRun          bool                     `json:"dry_run"`
	Mode            linear.ConsolidationMode `json:"mode"`
	Target          linear.TargetContext     `json:"target"`
	Source          string                   `json:"source"`
	Canonical       string                   `json:"canonical"`
	State           string                   `json:"state"`
	RelationID      string                   `json:"relation_id,omitempty"`
	TargetCommentID string                   `json:"target_comment_id,omitempty"`
	SourceCommentID string                   `json:"source_comment_id,omitempty"`
	PreservedLinks  []string                 `json:"preserved_links,omitempty"`
	Warnings        []string                 `json:"warnings,omitempty"`
	Changed         bool                     `json:"changed"`
	PlannedActions  []string                 `json:"planned_actions,omitempty"`
}

// PlanIssueRelateRequest configures POST /api/plans/{id}/issues/{key}/relate or /unrelate.
type PlanIssueRelateRequest struct {
	Target  string `json:"target"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

// PlanIssueRelateResponse is the POST /api/plans/{id}/issues/{key}/relate or /unrelate payload.
type PlanIssueRelateResponse struct {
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

// CreatePlanProject calls POST /api/plans/projects/create.
func (c *Client) CreatePlanProject(ctx context.Context, req PlanProjectCreateRequest, account string) (PlanProjectCreateResponse, error) {
	var out PlanProjectCreateResponse
	err := c.doPost(ctx, "/api/plans/projects/create"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// ListPlanMilestones calls GET /api/plans/{id}/milestones.
func (c *Client) ListPlanMilestones(ctx context.Context, id, account string) (PlanMilestonesListResponse, error) {
	var out PlanMilestonesListResponse
	err := c.doGet(ctx, "/api/plans/"+url.PathEscape(id)+"/milestones"+planQuerySuffix(account), DeadlinePlanRead, &out)
	return out, err
}

// CreatePlanMilestone calls POST /api/plans/{id}/milestones/create.
func (c *Client) CreatePlanMilestone(ctx context.Context, id string, req PlanMilestoneCreateRequest, account string) (PlanMilestoneCreateResponse, error) {
	var out PlanMilestoneCreateResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/milestones/create"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// AssignPlanMilestone calls POST /api/plans/{id}/milestones/assign.
func (c *Client) AssignPlanMilestone(ctx context.Context, id string, req PlanMilestoneAssignRequest, account string) (PlanMilestoneAssignResponse, error) {
	if id == "" {
		id = "_"
	}
	var out PlanMilestoneAssignResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/milestones/assign"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// ConsolidatePlanIssue calls POST /api/plans/{id}/issues/{key}/duplicate or /supersede.
func (c *Client) ConsolidatePlanIssue(ctx context.Context, id, key string, mode linear.ConsolidationMode, req PlanIssueConsolidateRequest, account string) (PlanIssueConsolidateResponse, error) {
	if id == "" {
		id = "_"
	}
	var action string
	//exhaustive:enforce
	switch mode {
	case linear.ConsolidationModeDuplicate:
		action = "duplicate"
	case linear.ConsolidationModeSupersede:
		action = "supersede"
	}
	if action == "" {
		return PlanIssueConsolidateResponse{}, &ClientError{
			Kind:    ErrKindUsage,
			Target:  c.target,
			Message: "invalid consolidation mode",
		}
	}
	var out PlanIssueConsolidateResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/"+action+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// DuplicatePlanIssue calls POST /api/plans/{id}/issues/{key}/duplicate.
func (c *Client) DuplicatePlanIssue(ctx context.Context, id, key string, req PlanIssueConsolidateRequest, account string) (PlanIssueConsolidateResponse, error) {
	return c.ConsolidatePlanIssue(ctx, id, key, linear.ConsolidationModeDuplicate, req, account)
}

// SupersedePlanIssue calls POST /api/plans/{id}/issues/{key}/supersede.
func (c *Client) SupersedePlanIssue(ctx context.Context, id, key string, req PlanIssueConsolidateRequest, account string) (PlanIssueConsolidateResponse, error) {
	return c.ConsolidatePlanIssue(ctx, id, key, linear.ConsolidationModeSupersede, req, account)
}

// RelatePlanIssues calls POST /api/plans/{id}/issues/{key}/relate.
func (c *Client) RelatePlanIssues(ctx context.Context, id, key string, req PlanIssueRelateRequest, account string) (PlanIssueRelateResponse, error) {
	if id == "" {
		id = "_"
	}
	var out PlanIssueRelateResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/relate"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}

// UnrelatePlanIssues calls POST /api/plans/{id}/issues/{key}/unrelate.
func (c *Client) UnrelatePlanIssues(ctx context.Context, id, key string, req PlanIssueRelateRequest, account string) (PlanIssueRelateResponse, error) {
	if id == "" {
		id = "_"
	}
	var out PlanIssueRelateResponse
	err := c.doPost(ctx, "/api/plans/"+url.PathEscape(id)+"/issues/"+url.PathEscape(key)+"/unrelate"+planQuerySuffix(account), DeadlinePlanWrite, req, &out)
	return out, err
}
