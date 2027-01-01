package planmachine

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
)

const (
	// ReleaseAuthorizationNote explicitly separates PR auto-merge authorization
	// from downstream release/deploy authorization.
	ReleaseAuthorizationNote = "Enabling deliver authorizes auto-merging eligible green PRs under the plan's merge_mode and base_branch. Release/deploy authorization stays separate."

	// ForwardOnlyBaseBranchNote explains that base_branch changes apply only to
	// future dispatches and never silently retarget or merge old-base PRs.
	ForwardOnlyBaseBranchNote = "Edits apply to future dispatches only. In-flight workers keep their snapshotted base; open PRs on the old base are flagged for explicit decision and never silently retargeted or merged."
)

// MergePreviewItem describes one open PR that would auto-merge immediately
// under the proposed policy (e.g. promoting authority to deliver).
type MergePreviewItem struct {
	IssueKey        string `json:"issue_key"`
	Title           string `json:"title"`
	PRNumber        int    `json:"pr_number"`
	PRURL           string `json:"pr_url"`
	BaseRefName     string `json:"base_ref_name,omitempty"`
	IsDraft         bool   `json:"is_draft"`
	WouldReadyDraft bool   `json:"would_ready_draft"`
	Checks          string `json:"checks,omitempty"`
	MergeMode       string `json:"merge_mode"`
}

// IneligibleOpenPRPreview describes an open PR that would NOT auto-merge under
// the proposed policy and explains why.
type IneligibleOpenPRPreview struct {
	IssueKey    string `json:"issue_key"`
	Title       string `json:"title,omitempty"`
	PRNumber    int    `json:"pr_number"`
	PRURL       string `json:"pr_url"`
	BaseRefName string `json:"base_ref_name,omitempty"`
	IsDraft     bool   `json:"is_draft,omitempty"`
	Checks      string `json:"checks,omitempty"`
	Reason      string `json:"reason"`
}

// AuthorityPreview summarizes immediate-merge impact when previewing policy
// authority (especially promoting to deliver).
type AuthorityPreview struct {
	EnablingDeliver          bool                      `json:"enabling_deliver"`
	EligibleImmediateMerges  []MergePreviewItem        `json:"eligible_immediate_merges"`
	IneligibleOpenPRs        []IneligibleOpenPRPreview `json:"ineligible_open_prs"`
	BacklogUnchangedCount    int                       `json:"backlog_unchanged_count"`
	ReleaseAuthorizationNote string                    `json:"release_authorization_note"`
}

// InFlightWorkerPreview identifies an active worker that keeps its snapshotted
// base_branch untouched when policy.base_branch changes.
type InFlightWorkerPreview struct {
	IssueKey       string `json:"issue_key"`
	Title          string `json:"title"`
	DispatchedBase string `json:"dispatched_base,omitempty"`
	Branch         string `json:"branch,omitempty"`
}

// OldBasePRPreview identifies an open PR targeting a base branch different from
// the proposed policy.base_branch.
type OldBasePRPreview struct {
	IssueKey       string `json:"issue_key"`
	Title          string `json:"title"`
	PRNumber       int    `json:"pr_number"`
	PRURL          string `json:"pr_url"`
	PRBase         string `json:"pr_base"`
	DispatchedBase string `json:"dispatched_base,omitempty"`
	ProposedBase   string `json:"proposed_base"`
}

// BaseBranchPreview summarizes the forward-only impact of changing base_branch.
type BaseBranchPreview struct {
	Changing                 bool                    `json:"changing"`
	PreviousBase             string                  `json:"previous_base,omitempty"`
	ProposedBase             string                  `json:"proposed_base,omitempty"`
	ForwardOnlyNote          string                  `json:"forward_only_note"`
	InFlightWorkersUnchanged []InFlightWorkerPreview `json:"in_flight_workers_unchanged"`
	OldBaseOpenPRs           []OldBasePRPreview      `json:"old_base_open_prs"`
}

// PolicyPreviewResult is the read-only response for POST /api/plans/{id}/policy/preview.
type PolicyPreviewResult struct {
	ProjectSlug       string               `json:"project_slug"`
	CurrentPolicy     linear.ProjectPolicy `json:"current_policy"`
	ProposedPolicy    linear.ProjectPolicy `json:"proposed_policy"`
	AuthorityPreview  AuthorityPreview     `json:"authority_preview"`
	BaseBranchPreview BaseBranchPreview    `json:"base_branch_preview"`
}

// PolicyPreviewIssueOverlay injects current PR, attempt, check, and live-worker
// facts per issue into PreviewPolicy without coupling planmachine to api/prstatus.
type PolicyPreviewIssueOverlay struct {
	Attempt        *autopilot.QueueSnapshotItem
	PR             *PRInfo
	PRKnown        bool
	Checks         string
	LiveWorker     bool
	DispatchedBase string
	Branch         string
}

// PolicyPreviewEnv provides host/runtime overlays for PreviewPolicy.
type PolicyPreviewEnv struct {
	PlanKey      operator.PlanKey
	Overlays     map[string]PolicyPreviewIssueOverlay
	Panes        map[string]operator.PaneInfo
	PanesKnown   bool
	HasLivePanes bool
	Now          time.Time
}

// PreviewPolicy evaluates a proposed linear.PolicyPatch read-only against g and
// env using the exact VerifyCompletionEvidence / canAutoMergePR /
// canAutoReadyDraftPR rules from Tick.
func PreviewPolicy(g *linear.PlanGraph, patch linear.PolicyPatch, env PolicyPreviewEnv) (PolicyPreviewResult, error) {
	if g == nil {
		return PolicyPreviewResult{}, errors.New("planmachine: graph is required")
	}
	if err := patch.Validate(); err != nil {
		return PolicyPreviewResult{}, err
	}

	cur := normalizePolicyDefaults(g.Project.Policy)
	proposed := applyPolicyPatch(cur, patch)

	res := PolicyPreviewResult{
		ProjectSlug:    g.Project.SlugID,
		CurrentPolicy:  cur,
		ProposedPolicy: proposed,
		AuthorityPreview: AuthorityPreview{
			EnablingDeliver:          proposed.Authority == linear.AuthorityDeliver && cur.Authority != linear.AuthorityDeliver,
			EligibleImmediateMerges:  []MergePreviewItem{},
			IneligibleOpenPRs:        []IneligibleOpenPRPreview{},
			ReleaseAuthorizationNote: ReleaseAuthorizationNote,
		},
		BaseBranchPreview: BaseBranchPreview{
			Changing:                 patch.BaseBranch != nil && proposed.BaseBranch != cur.BaseBranch,
			PreviousBase:             cur.BaseBranch,
			ProposedBase:             proposed.BaseBranch,
			ForwardOnlyNote:          ForwardOnlyBaseBranchNote,
			InFlightWorkersUnchanged: []InFlightWorkerPreview{},
			OldBaseOpenPRs:           []OldBasePRPreview{},
		},
	}

	_, hasChildren := indexGraphIssues(g)
	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}

	issues := append([]linear.Issue(nil), g.Issues...)
	slices.SortFunc(issues, func(a, b linear.Issue) int {
		return compareIdentifier(a.Identifier, b.Identifier)
	})

	for _, iss := range issues {
		if hasChildren[iss.Identifier] {
			continue
		}
		if iss.CanonicalState == linear.StateBacklog {
			res.AuthorityPreview.BacklogUnchangedCount++
			continue
		}
		if iss.CanonicalState == linear.StateDone || iss.CanonicalState == linear.StateCanceled || iss.CanonicalState == linear.StateDuplicate {
			continue
		}

		ov := env.Overlays[iss.Identifier]
		dispatchedBase := strings.TrimSpace(ov.DispatchedBase)
		branch := strings.TrimSpace(ov.Branch)
		if ov.Attempt != nil {
			if dispatchedBase == "" {
				dispatchedBase = cmp.Or(strings.TrimSpace(ov.Attempt.DispatchedBase), strings.TrimSpace(ov.Attempt.Base))
			}
			if branch == "" {
				branch = strings.TrimSpace(ov.Attempt.Branch)
			}
		}

		liveWorker := ov.LiveWorker
		if !liveWorker && ov.Attempt != nil && !ov.Attempt.Done && env.PanesKnown {
			liveWorker = paneAlive(*ov.Attempt, env.Panes)
		}
		if liveWorker {
			res.BaseBranchPreview.InFlightWorkersUnchanged = append(res.BaseBranchPreview.InFlightWorkersUnchanged, InFlightWorkerPreview{
				IssueKey:       iss.Identifier,
				Title:          iss.Title,
				DispatchedBase: cmp.Or(dispatchedBase, cur.BaseBranch),
				Branch:         branch,
			})
		}

		effMode, _ := linear.ResolveExecutionMode(iss, proposed)
		if !linear.IsPRProducingMode(effMode) || ov.PR == nil || ov.PR.State != PROpen {
			continue
		}

		pr := *ov.PR
		checks := strings.TrimSpace(ov.Checks)
		if checks == "" {
			if pr.ChecksGreen {
				checks = "pass"
			} else {
				checks = "pending"
			}
		}

		if proposed.BaseBranch != "" && pr.BaseRefName != "" && pr.BaseRefName != proposed.BaseBranch {
			res.BaseBranchPreview.OldBaseOpenPRs = append(res.BaseBranchPreview.OldBaseOpenPRs, OldBasePRPreview{
				IssueKey:       iss.Identifier,
				Title:          iss.Title,
				PRNumber:       pr.Number,
				PRURL:          pr.URL,
				PRBase:         pr.BaseRefName,
				DispatchedBase: dispatchedBase,
				ProposedBase:   proposed.BaseBranch,
			})
		}

		effMergeMode := effectiveIssueMode(iss, proposed)
		if linear.IsAttentionFlagged(iss) {
			res.AuthorityPreview.IneligibleOpenPRs = append(res.AuthorityPreview.IneligibleOpenPRs, IneligibleOpenPRPreview{
				IssueKey:    iss.Identifier,
				Title:       iss.Title,
				PRNumber:    pr.Number,
				PRURL:       pr.URL,
				BaseRefName: pr.BaseRefName,
				IsDraft:     pr.IsDraft,
				Checks:      checks,
				Reason:      "issue is flagged for Needs You attention",
			})
			continue
		}

		verdict := VerifyCompletionEvidence(g, iss, effMode, EvidenceContext{
			PlanKey:      env.PlanKey,
			Policy:       proposed,
			Attempt:      ov.Attempt,
			PR:           &pr,
			PRKnown:      ov.PRKnown || ov.PR != nil,
			Panes:        env.Panes,
			PanesKnown:   env.PanesKnown,
			HasLivePanes: env.HasLivePanes,
			Now:          now,
		})
		if verdict.OK {
			res.AuthorityPreview.EligibleImmediateMerges = append(res.AuthorityPreview.EligibleImmediateMerges, MergePreviewItem{
				IssueKey:        iss.Identifier,
				Title:           iss.Title,
				PRNumber:        pr.Number,
				PRURL:           pr.URL,
				BaseRefName:     pr.BaseRefName,
				IsDraft:         pr.IsDraft,
				WouldReadyDraft: pr.IsDraft,
				Checks:          checks,
				MergeMode:       effMergeMode,
			})
			continue
		}

		res.AuthorityPreview.IneligibleOpenPRs = append(res.AuthorityPreview.IneligibleOpenPRs, IneligibleOpenPRPreview{
			IssueKey:    iss.Identifier,
			Title:       iss.Title,
			PRNumber:    pr.Number,
			PRURL:       pr.URL,
			BaseRefName: pr.BaseRefName,
			IsDraft:     pr.IsDraft,
			Checks:      checks,
			Reason:      explainIneligibleOpenPR(proposed, effMergeMode, pr, checks, verdict),
		})
	}

	return res, nil
}

func explainIneligibleOpenPR(policy linear.ProjectPolicy, effMergeMode string, pr PRInfo, checks string, verdict EvidenceVerdict) string {
	switch {
	case policy.BaseBranch != "" && pr.BaseRefName != "" && pr.BaseRefName != policy.BaseBranch:
		return fmt.Sprintf("PR targets %s, expected base_branch %s", pr.BaseRefName, policy.BaseBranch)
	case policy.Authority != linear.AuthorityDeliver:
		return fmt.Sprintf("authority is %s (requires deliver)", policy.Authority)
	case effMergeMode != linear.MergeModeMergeAuto && (effMergeMode != linear.MergeModeIntegrationBranch || policy.BaseBranch == ""):
		if effMergeMode == linear.MergeModeIntegrationBranch && policy.BaseBranch == "" {
			return "integration-branch requires base_branch to be set"
		}
		return fmt.Sprintf("merge_mode is %s (auto-merge requires merge-auto or integration-branch)", effMergeMode)
	case !pr.ChecksGreen:
		return fmt.Sprintf("CI checks are %s", cmp.Or(checks, "not passing"))
	default:
		return verdict.Reason
	}
}

func normalizePolicyDefaults(pol linear.ProjectPolicy) linear.ProjectPolicy {
	def := linear.DefaultPolicy()
	if pol.Authority == "" {
		pol.Authority = def.Authority
	}
	if pol.MergeMode == "" {
		pol.MergeMode = def.MergeMode
	}
	if pol.ReviewCap == 0 {
		pol.ReviewCap = def.ReviewCap
	}
	return pol
}

func applyPolicyPatch(cur linear.ProjectPolicy, patch linear.PolicyPatch) linear.ProjectPolicy {
	out := cur
	if patch.Authority != nil {
		if a, err := linear.ParseAuthority(*patch.Authority); err == nil {
			out.Authority = string(a)
		}
	}
	if patch.MergeMode != nil {
		if m, err := linear.ParseMergeMode(*patch.MergeMode); err == nil {
			out.MergeMode = string(m)
		}
	}
	if patch.ReviewCap != nil {
		out.ReviewCap = *patch.ReviewCap
	}
	if patch.DefaultRepo != nil {
		out.DefaultRepo = strings.TrimSpace(*patch.DefaultRepo)
	}
	if patch.OwnerHost != nil {
		out.OwnerHost = strings.TrimSpace(*patch.OwnerHost)
	}
	if patch.BaseBranch != nil {
		out.BaseBranch = strings.TrimSpace(*patch.BaseBranch)
	}
	if patch.DefaultMode != nil {
		trimmed := strings.TrimSpace(*patch.DefaultMode)
		if trimmed == "" {
			out.DefaultMode = ""
		} else if m, err := linear.ParseExecutionMode(trimmed); err == nil {
			out.DefaultMode = m
		}
	}
	if patch.Paused != nil {
		out.Paused = *patch.Paused
	}
	return out
}
