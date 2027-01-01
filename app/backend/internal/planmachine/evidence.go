package planmachine

import (
	"fmt"
	"strings"
	"time"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
)

// EvidenceContext supplies the current-attempt runtime, PR, pane, and
// Plan Operator state needed to verify completion evidence before writing Done.
type EvidenceContext struct {
	PlanKey       operator.PlanKey
	Policy        linear.ProjectPolicy
	Attempt       *autopilot.QueueSnapshotItem
	PR            *PRInfo
	PRKnown       bool
	Panes         map[string]operator.PaneInfo
	PanesKnown    bool
	HasLivePanes  bool
	OperatorTabID string
	HumanResolved bool
	Now           time.Time
}

// EvidenceVerdict is the result of VerifyCompletionEvidence.
type EvidenceVerdict struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason"`
}

// VerifyCompletionEvidence is the single authoritative current-attempt gate
// evaluated before gridd writes Linear Done for any plan issue.
func VerifyCompletionEvidence(g *linear.PlanGraph, iss linear.Issue, mode linear.ExecutionMode, ectx EvidenceContext) EvidenceVerdict {
	policy := ectx.Policy
	if policy.Authority == "" && g != nil {
		policy = g.Project.Policy
	}
	if policy.Authority == "" {
		policy = linear.DefaultPolicy()
	}

	canceledBlocker := g != nil && hasCanceledBlocker(g, iss)
	drifted := g != nil && ectx.Attempt != nil && len(ectx.Attempt.UpstreamResults) > 0 && len(detectUpstreamDrift(g, ectx.Attempt.UpstreamResults)) > 0

	//exhaustive:enforce
	switch mode {
	case linear.ExecutionModeFab, linear.ExecutionModeCode:
		if !ectx.PRKnown || ectx.PR == nil {
			return EvidenceVerdict{OK: false, Reason: "GitHub PR state unknown or unavailable"}
		}
		if ectx.PR.State == PRMerged {
			return EvidenceVerdict{OK: true, Reason: fmt.Sprintf("PR #%d verified merged on GitHub", ectx.PR.Number)}
		}
		if canceledBlocker {
			return EvidenceVerdict{OK: false, Reason: "canceled upstream blocker"}
		}
		if drifted {
			return EvidenceVerdict{OK: false, Reason: "upstream ## Result drifted"}
		}
		if ectx.PR.State != PROpen {
			return EvidenceVerdict{OK: false, Reason: fmt.Sprintf("PR state is %q (not open or merged)", ectx.PR.State)}
		}
		if policy.BaseBranch != "" && ectx.PR.BaseRefName != "" && ectx.PR.BaseRefName != policy.BaseBranch {
			return EvidenceVerdict{OK: false, Reason: fmt.Sprintf("PR #%d targets %s, expected base_branch %s", ectx.PR.Number, ectx.PR.BaseRefName, policy.BaseBranch)}
		}
		effMergeMode := effectiveIssueMode(iss, policy)
		var apItem autopilot.QueueSnapshotItem
		var hasAP bool
		if ectx.Attempt != nil {
			apItem = *ectx.Attempt
			hasAP = true
		}
		if ectx.PR.IsDraft {
			if !canAutoReadyDraftPR(policy, effMergeMode, *ectx.PR, iss, apItem, hasAP, ectx.Panes, ectx.PanesKnown, ectx.HasLivePanes) {
				return EvidenceVerdict{OK: false, Reason: "draft PR not eligible for auto-ready/auto-merge"}
			}
		} else if !canAutoMergePR(policy, effMergeMode, *ectx.PR) {
			return EvidenceVerdict{OK: false, Reason: "open PR not eligible for auto-merge"}
		}
		return EvidenceVerdict{OK: true, Reason: fmt.Sprintf("PR #%d eligible for auto-merge (%s + %s)", ectx.PR.Number, policy.Authority, effMergeMode)}

	case linear.ExecutionModeAgent:
		if canceledBlocker {
			return EvidenceVerdict{OK: false, Reason: "canceled upstream blocker"}
		}
		if drifted {
			return EvidenceVerdict{OK: false, Reason: "upstream ## Result drifted"}
		}
		if iss.Result == nil || strings.TrimSpace(iss.Result.Body) == "" {
			return EvidenceVerdict{OK: false, Reason: "missing ## Result comment"}
		}
		if attemptStart := attemptStartTime(ectx.Attempt); !attemptStart.IsZero() && !iss.Result.UpdatedAt.IsZero() && iss.Result.UpdatedAt.Before(attemptStart) {
			return EvidenceVerdict{OK: false, Reason: "stale ## Result predates current attempt"}
		}
		var apItem autopilot.QueueSnapshotItem
		var hasAP bool
		if ectx.Attempt != nil {
			apItem = *ectx.Attempt
			hasAP = true
		}
		if !workerFinishedWithResult(apItem, hasAP, ectx.Panes, ectx.PanesKnown, ectx.HasLivePanes) {
			return EvidenceVerdict{OK: false, Reason: "worker still active or panes unreadable"}
		}
		return EvidenceVerdict{OK: true, Reason: "verified current-attempt ## Result and finished worker"}

	case linear.ExecutionModeOperator:
		if canceledBlocker {
			return EvidenceVerdict{OK: false, Reason: "canceled upstream blocker"}
		}
		if drifted {
			return EvidenceVerdict{OK: false, Reason: "upstream ## Result drifted"}
		}
		if ectx.Attempt == nil {
			return EvidenceVerdict{OK: false, Reason: "missing operator claim attempt"}
		}
		if ectx.Attempt.OperatorTabID == "" || ectx.Attempt.ClaimReleasedAt != "" {
			return EvidenceVerdict{OK: false, Reason: "operator claim is not active"}
		}
		assignedTab := strings.TrimSpace(ectx.OperatorTabID)
		if assignedTab == "" {
			return EvidenceVerdict{OK: false, Reason: "no Plan Operator Tab assigned"}
		}
		if ectx.Attempt.OperatorTabID != assignedTab {
			return EvidenceVerdict{OK: false, Reason: "operator claim does not match assigned Plan Operator Tab"}
		}
		if ectx.Attempt.ReportStatus != operator.OperatorReportPass {
			if ectx.Attempt.ReportStatus == operator.OperatorReportHold {
				return EvidenceVerdict{OK: false, Reason: "operator reported --hold"}
			}
			return EvidenceVerdict{OK: false, Reason: "operator has not reported --pass"}
		}
		if ectx.Attempt.AttemptSeq <= 0 || ectx.Attempt.ReportAttemptSeq != ectx.Attempt.AttemptSeq {
			return EvidenceVerdict{OK: false, Reason: "operator --pass report does not match current attempt"}
		}
		if strings.TrimSpace(ectx.Attempt.ReportEvidence) == "" {
			return EvidenceVerdict{OK: false, Reason: "operator --pass report missing evidence"}
		}
		return EvidenceVerdict{OK: true, Reason: fmt.Sprintf("verified operator --pass report (attempt #%d)", ectx.Attempt.AttemptSeq)}

	case linear.ExecutionModeHuman:
		if ectx.HumanResolved {
			return EvidenceVerdict{OK: true, Reason: "resolved by human"}
		}
		return EvidenceVerdict{OK: false, Reason: "awaiting explicit human resolution"}

	case "":
		return EvidenceVerdict{OK: false, Reason: "execution mode is unset — Choose execution mode"}
	}

	return EvidenceVerdict{OK: false, Reason: fmt.Sprintf("unsupported execution mode %q", mode)}
}

func attemptStartTime(att *autopilot.QueueSnapshotItem) time.Time {
	if att == nil {
		return time.Time{}
	}
	for _, raw := range []string{att.DispatchedAt, att.AddedAt} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ts
		}
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			return ts
		}
	}
	return time.Time{}
}
