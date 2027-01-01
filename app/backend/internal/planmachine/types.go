// Package planmachine implements Plan Machine's deterministic, zero-LLM
// state-machine loop (`xk plan tick`): reconciling Linear project truth,
// GitHub PR/CI evidence, and HexoKit's workspace Autopilot engine until the
// plan reaches HITL Quiescence or Plan Completion.
package planmachine

import (
	"fmt"
	"strings"

	"grid/internal/linear"
	"grid/internal/operator"
)

// DefaultMaxWorkers bounds concurrent AI tabs per bound workspace when
// TickOptions.MaxWorkers is unset.
const DefaultMaxWorkers = 3

// PRState is the GitHub pull-request lifecycle state verified directly via gh.
type PRState string

const (
	PRNone   PRState = "none"
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

// PRInfo summarizes the GitHub PR associated with a `build` plan issue.
type PRInfo struct {
	Number      int     `json:"number,omitempty"`
	URL         string  `json:"url,omitempty"`
	Title       string  `json:"title,omitempty"`
	State       PRState `json:"state"`
	HeadRef     string  `json:"head_ref,omitempty"`
	BaseRefName string  `json:"base_ref_name,omitempty"`
	IsDraft     bool    `json:"is_draft,omitempty"`
	ChecksGreen bool    `json:"checks_green,omitempty"`
}

// ActionKind names one deterministic state-machine action taken (or planned
// under --dry-run) during a Tick pass.
type ActionKind string

const (
	ActionRepairClaim            ActionKind = "repair_claim"
	ActionReconcileOperatorClaim ActionKind = "reconcile_operator_claim"
	ActionMarkInReview           ActionKind = "mark_in_review"
	ActionAutoMerge              ActionKind = "auto_merge"
	ActionMarkDone               ActionKind = "mark_done"
	ActionPromoteHITL            ActionKind = "promote_hitl"
	ActionFailClosed             ActionKind = "fail_closed"
	ActionEscalate               ActionKind = "escalate"
	ActionDriftPause             ActionKind = "drift_pause"
	ActionDispatch               ActionKind = "dispatch"
	ActionNotifyHITL             ActionKind = "notify_hitl"
	ActionPlanComplete           ActionKind = "plan_complete"
	ActionProjectStatus          ActionKind = "project_status"
)

// PlanOperatorSnapshot reports the plan's assigned Plan Operator Tab and
// whether that Tab is currently busy.
type PlanOperatorSnapshot struct {
	TabID string `json:"tab_id,omitempty"`
	Busy  bool   `json:"busy,omitempty"`
}

// DriftCommentPrefix begins every Plan Machine upstream-drift pause comment so
// ClearQueue can distinguish drift pauses from generic stuck-agent escalations.
const DriftCommentPrefix = linear.DriftCommentPrefix

// MissingResultCommentPrefix begins Plan Machine's escalation comment when a
// research/prototype worker finishes without posting a ## Result comment.
const MissingResultCommentPrefix = linear.MissingResultCommentPrefix

// BaseBranchMismatchCommentPrefix begins Plan Machine's idempotent alert comment
// when an open PR targets a base branch different from policy.BaseBranch.
const BaseBranchMismatchCommentPrefix = linear.BaseBranchMismatchCommentPrefix

// BaseBranchMismatchView summarizes an open PR targeting an older base branch
// than the plan's forward-only policy.BaseBranch.
type BaseBranchMismatchView struct {
	PRNumber       int      `json:"pr_number,omitempty"`
	PRURL          string   `json:"pr_url,omitempty"`
	PRBase         string   `json:"pr_base"`
	DispatchedBase string   `json:"dispatched_base,omitempty"`
	PolicyBase     string   `json:"policy_base"`
	Message        string   `json:"message"`
	Options        []string `json:"options,omitempty"`
}

// BuildBaseBranchMismatchView constructs a structured BaseBranchMismatchView
// when prBase differs from policyBase.
func BuildBaseBranchMismatchView(prNumber int, prURL, prBase, dispatchedBase, policyBase string) *BaseBranchMismatchView {
	prBase = strings.TrimSpace(prBase)
	policyBase = strings.TrimSpace(policyBase)
	dispatchedBase = strings.TrimSpace(dispatchedBase)
	if prBase == "" || policyBase == "" || prBase == policyBase {
		return nil
	}
	msg := fmt.Sprintf("PR #%d targets %s, while plan base_branch is %s.", prNumber, prBase, policyBase)
	if prNumber <= 0 {
		msg = fmt.Sprintf("Open PR targets %s, while plan base_branch is %s.", prBase, policyBase)
	}
	if dispatchedBase != "" {
		msg += fmt.Sprintf(" Dispatched base snapshot: %s.", dispatchedBase)
	}
	return &BaseBranchMismatchView{
		PRNumber:       prNumber,
		PRURL:          strings.TrimSpace(prURL),
		PRBase:         prBase,
		DispatchedBase: dispatchedBase,
		PolicyBase:     policyBase,
		Message:        msg,
		Options: []string{
			"Retarget PR base branch on GitHub to " + policyBase,
			"Merge PR manually into " + prBase,
			"Retry with a fresh worktree against " + policyBase,
		},
	}
}

// Action records a single transition or dispatch chosen by Tick.
type Action struct {
	Kind     ActionKind `json:"kind"`
	IssueKey string     `json:"issue_key,omitempty"`
	Detail   string     `json:"detail"`
	Applied  bool       `json:"applied"`
	PRURL    string     `json:"pr_url,omitempty"`
	TabURL   string     `json:"tab_url,omitempty"`
}

// TickOptions configures one deterministic state-machine pass.
type TickOptions struct {
	DryRun     bool
	MaxWorkers int
}

// TickResult is the structured receipt of one `xk plan tick` pass.
type TickResult struct {
	PlanKey         operator.PlanKey       `json:"plan_key,omitzero"`
	ProjectSlug     string                 `json:"project_slug"`
	ProjectName     string                 `json:"project_name"`
	Workspace       string                 `json:"workspace,omitempty"`
	OwnerHost       string                 `json:"owner_host,omitempty"`
	Skipped         bool                   `json:"skipped,omitempty"`
	SkipReason      string                 `json:"skip_reason,omitempty"`
	DispatchPaused  bool                   `json:"dispatch_paused,omitempty"`
	DryRun          bool                   `json:"dry_run,omitempty"`
	Changed         bool                   `json:"changed"`
	Actions         []Action               `json:"actions"`
	WaitingCapacity []string               `json:"waiting_capacity,omitempty"`
	QueuedOperator  []string               `json:"queued_operator,omitempty"`
	Warnings        []string               `json:"warnings,omitempty"`
	HITLQuiescent   bool                   `json:"hitl_quiescent"`
	PlanComplete    bool                   `json:"plan_complete"`
	Frontier        linear.FrontierSummary `json:"frontier"`
}
