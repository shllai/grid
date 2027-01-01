package planmachine

import (
	"cmp"
	"fmt"
	"strings"

	"grid/internal/linear"
)

// QuietPlanState is the closed top-level activity state of a plan.
type QuietPlanState string

const (
	QuietStateComplete QuietPlanState = "complete"
	QuietStatePaused   QuietPlanState = "paused"
	QuietStateActive   QuietPlanState = "active"
	QuietStateQuiet    QuietPlanState = "quiet"
)

// ParseQuietPlanState parses a wire QuietPlanState value.
func ParseQuietPlanState(raw string) (QuietPlanState, error) {
	switch s := QuietPlanState(strings.ToLower(strings.TrimSpace(raw))); s {
	case QuietStateComplete, QuietStatePaused, QuietStateActive, QuietStateQuiet:
		return s, nil
	default:
		return "", fmt.Errorf("invalid quiet_plan_state %q (valid: complete, paused, active, quiet)", raw)
	}
}

// QuietActionKind is the closed set of quick-action triggers attached to the
// quiet-plan / next-action banner.
type QuietActionKind string

const (
	QuietActionNone             QuietActionKind = "none"
	QuietActionResumeDispatch   QuietActionKind = "resume_dispatch"
	QuietActionOpenNeedsYou     QuietActionKind = "open_needs_you"
	QuietActionPromoteAuthority QuietActionKind = "promote_authority"
	QuietActionReviewOldBasePRs QuietActionKind = "review_old_base_prs"
	QuietActionAssignOperator   QuietActionKind = "assign_operator"
	QuietActionBindHost         QuietActionKind = "bind_host"
	QuietActionPromoteBacklog   QuietActionKind = "promote_backlog"
	QuietActionInspectIssue     QuietActionKind = "inspect_issue"
)

// ParseQuietActionKind parses a wire QuietActionKind value.
func ParseQuietActionKind(raw string) (QuietActionKind, error) {
	switch k := QuietActionKind(strings.ToLower(strings.TrimSpace(raw))); k {
	case QuietActionNone,
		QuietActionResumeDispatch,
		QuietActionOpenNeedsYou,
		QuietActionPromoteAuthority,
		QuietActionReviewOldBasePRs,
		QuietActionAssignOperator,
		QuietActionBindHost,
		QuietActionPromoteBacklog,
		QuietActionInspectIssue:
		return k, nil
	default:
		return "", fmt.Errorf("invalid quiet_action_kind %q", raw)
	}
}

// PlanQuietSummary is the deterministic server-derived one-line explanation of
// why a plan is quiet (or active/paused/complete) and what action comes next.
type PlanQuietSummary struct {
	State              QuietPlanState  `json:"state"`
	Why                string          `json:"why"`
	NextAction         string          `json:"next_action"`
	NextActionKind     QuietActionKind `json:"next_action_kind"`
	TargetIssueKey     string          `json:"target_issue_key,omitempty"`
	EligibleDeliverPRs int             `json:"eligible_deliver_prs,omitempty"`
	OldBasePRs         int             `json:"old_base_prs,omitempty"`
}

// QuietSummaryOptions supplies host/PR/operator signals to ComputeQuietSummary.
type QuietSummaryOptions struct {
	HasOwnerHost       bool
	HostBound          bool
	HasPlanOperator    bool
	PlanOperatorBusy   bool
	EligibleDeliverPRs int
	OldBasePRKeys      []string
}

// ComputeQuietSummary deterministically derives PlanQuietSummary from the plan
// graph, frontier, and runtime host/PR/operator signals.
func ComputeQuietSummary(g *linear.PlanGraph, f linear.FrontierSummary, opts QuietSummaryOptions) PlanQuietSummary {
	if f.PlanComplete {
		return PlanQuietSummary{
			State:          QuietStateComplete,
			Why:            "All plan issues are complete.",
			NextAction:     "None — plan is complete.",
			NextActionKind: QuietActionNone,
		}
	}

	var policy linear.ProjectPolicy
	paused := false
	if g != nil {
		policy = g.Project.Policy
		paused = linear.IsPlanPaused(g.Project)
	}

	if paused {
		return PlanQuietSummary{
			State:          QuietStatePaused,
			Why:            "Dispatch is paused on this plan.",
			NextAction:     "Resume dispatch when ready to launch queued work.",
			NextActionKind: QuietActionResumeDispatch,
		}
	}

	if !opts.HasOwnerHost && !opts.HostBound {
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            "No execution host is bound to this plan.",
			NextAction:     "Bind an execution host to start dispatching.",
			NextActionKind: QuietActionBindHost,
		}
	}

	if len(f.Running) > 0 {
		out := PlanQuietSummary{
			State:              QuietStateActive,
			Why:                fmt.Sprintf("%s active.", pluralCount(len(f.Running), "worker")),
			EligibleDeliverPRs: opts.EligibleDeliverPRs,
			OldBasePRs:         len(opts.OldBasePRKeys),
		}
		switch {
		case len(opts.OldBasePRKeys) > 0:
			out.NextAction = fmt.Sprintf("Review %s targeting old base while workers run.", opts.OldBasePRKeys[0])
			out.NextActionKind = QuietActionReviewOldBasePRs
			out.TargetIssueKey = opts.OldBasePRKeys[0]
		case len(f.HumanFrontier) > 0:
			out.NextAction = fmt.Sprintf("Clear Needs You item %s while workers run.", f.HumanFrontier[0].Issue.Identifier)
			out.NextActionKind = QuietActionOpenNeedsYou
			out.TargetIssueKey = f.HumanFrontier[0].Issue.Identifier
		default:
			out.NextAction = fmt.Sprintf("Monitor %s.", f.Running[0].Issue.Identifier)
			out.NextActionKind = QuietActionInspectIssue
			out.TargetIssueKey = f.Running[0].Issue.Identifier
		}
		return out
	}

	if len(opts.OldBasePRKeys) > 0 {
		target := opts.OldBasePRKeys[0]
		baseLabel := cmp.Or(policy.BaseBranch, "the updated base_branch")
		return PlanQuietSummary{
			State:              QuietStateQuiet,
			Why:                fmt.Sprintf("%s targeting an older base than %s.", pluralCount(len(opts.OldBasePRKeys), "open PR"), baseLabel),
			NextAction:         fmt.Sprintf("Review %s to retarget, merge manually, or retry on %s.", target, baseLabel),
			NextActionKind:     QuietActionReviewOldBasePRs,
			TargetIssueKey:     target,
			EligibleDeliverPRs: opts.EligibleDeliverPRs,
			OldBasePRs:         len(opts.OldBasePRKeys),
		}
	}

	if len(f.HumanFrontier) > 0 {
		first := f.HumanFrontier[0]
		reason := cmp.Or(strings.TrimSpace(first.Reason), "needs human input")
		next := cmp.Or(strings.TrimSpace(first.Explanation.NextToRun), "resolve blocker")
		return PlanQuietSummary{
			State:              QuietStateQuiet,
			Why:                fmt.Sprintf("%s holding progress (%s: %s).", pluralCount(len(f.HumanFrontier), "Needs You item"), first.Issue.Identifier, reason),
			NextAction:         fmt.Sprintf("Inspect %s — %s.", first.Issue.Identifier, next),
			NextActionKind:     QuietActionOpenNeedsYou,
			TargetIssueKey:     first.Issue.Identifier,
			EligibleDeliverPRs: opts.EligibleDeliverPRs,
		}
	}

	if policy.Authority == linear.AuthorityBuild && opts.EligibleDeliverPRs > 0 {
		return PlanQuietSummary{
			State:              QuietStateQuiet,
			Why:                fmt.Sprintf("%s ready to merge under authority: build.", pluralCount(opts.EligibleDeliverPRs, "green PR")),
			NextAction:         "Promote authority to deliver (or merge PRs manually).",
			NextActionKind:     QuietActionPromoteAuthority,
			EligibleDeliverPRs: opts.EligibleDeliverPRs,
		}
	}

	if policy.Authority == linear.AuthorityExplore && hasExploreHeldBuild(g, f, policy) {
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            "Authority is explore, holding PR-producing build work.",
			NextAction:     "Promote authority to build or deliver to dispatch builds.",
			NextActionKind: QuietActionPromoteAuthority,
		}
	}

	if policy.ReviewCap > 0 && len(f.InReview) >= policy.ReviewCap && len(f.AIFrontier) > 0 {
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            fmt.Sprintf("Review cap reached (%d/%d open PRs in review).", len(f.InReview), policy.ReviewCap),
			NextAction:     "Merge or close an open PR, or raise review_cap.",
			NextActionKind: QuietActionInspectIssue,
			TargetIssueKey: f.InReview[0].Issue.Identifier,
		}
	}

	if opIssue := firstOperatorAIFrontierKey(f, policy); opIssue != "" && (!opts.HasPlanOperator || opts.PlanOperatorBusy) {
		if !opts.HasPlanOperator {
			return PlanQuietSummary{
				State:          QuietStateQuiet,
				Why:            fmt.Sprintf("%s queued in operator mode with no Plan Operator Tab assigned.", opIssue),
				NextAction:     fmt.Sprintf("Assign a Plan Operator Tab to claim %s.", opIssue),
				NextActionKind: QuietActionAssignOperator,
				TargetIssueKey: opIssue,
			}
		}
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            fmt.Sprintf("%s waiting for busy Plan Operator Tab.", opIssue),
			NextAction:     fmt.Sprintf("Wait for Plan Operator or inspect %s.", opIssue),
			NextActionKind: QuietActionInspectIssue,
			TargetIssueKey: opIssue,
		}
	}

	if len(f.InReview) > 0 && len(f.AIFrontier) == 0 {
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            fmt.Sprintf("%s awaiting CI checks or review.", pluralCount(len(f.InReview), "open PR")),
			NextAction:     fmt.Sprintf("Inspect %s PR status.", f.InReview[0].Issue.Identifier),
			NextActionKind: QuietActionInspectIssue,
			TargetIssueKey: f.InReview[0].Issue.Identifier,
		}
	}

	if len(f.Backlog) > 0 && len(f.AIFrontier) == 0 {
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            fmt.Sprintf("%s deferred in Backlog.", pluralCount(len(f.Backlog), "issue")),
			NextAction:     "Promote Backlog issues to Ready to continue dispatching.",
			NextActionKind: QuietActionPromoteBacklog,
			TargetIssueKey: f.Backlog[0].Issue.Identifier,
		}
	}

	if len(f.AIFrontier) > 0 {
		return PlanQuietSummary{
			State:          QuietStateQuiet,
			Why:            fmt.Sprintf("%s ready for dispatch.", pluralCount(len(f.AIFrontier), "issue")),
			NextAction:     fmt.Sprintf("Inspect %s or run tick.", f.AIFrontier[0].Issue.Identifier),
			NextActionKind: QuietActionInspectIssue,
			TargetIssueKey: f.AIFrontier[0].Issue.Identifier,
		}
	}

	return PlanQuietSummary{
		State:          QuietStateQuiet,
		Why:            "No issues are currently ready for dispatch.",
		NextAction:     "Inspect blocked dependencies or add Ready issues.",
		NextActionKind: QuietActionNone,
	}
}

func hasExploreHeldBuild(g *linear.PlanGraph, f linear.FrontierSummary, policy linear.ProjectPolicy) bool {
	for _, ci := range f.InReview {
		m, _ := linear.ResolveExecutionMode(ci.Issue, policy)
		if linear.IsPRProducingMode(m) {
			return true
		}
	}
	if g == nil {
		return false
	}
	for _, iss := range g.Issues {
		if iss.CanonicalState == linear.StateReady {
			m, _ := linear.ResolveExecutionMode(iss, policy)
			if linear.IsPRProducingMode(m) {
				return true
			}
		}
	}
	return false
}

func firstOperatorAIFrontierKey(f linear.FrontierSummary, policy linear.ProjectPolicy) string {
	for _, ci := range f.AIFrontier {
		m := ci.EffectiveMode
		if m == "" {
			m, _ = linear.ResolveExecutionMode(ci.Issue, policy)
		}
		if m == linear.ExecutionModeOperator {
			return ci.Issue.Identifier
		}
	}
	return ""
}
