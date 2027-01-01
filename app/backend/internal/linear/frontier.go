package linear

import (
	"sort"
	"strconv"
	"strings"
)

// Bucket is the computed state-machine classification of a plan issue.
// Derived fresh on every pass; never stored in Linear.
type Bucket string

const (
	BucketAIReady         Bucket = "AI_READY"
	BucketAIRunning       Bucket = "AI_RUNNING"
	BucketInReview        Bucket = "IN_REVIEW"
	BucketHITLActionable  Bucket = "HITL_ACTIONABLE"
	BucketWaitingCapacity Bucket = "WAITING_CAPACITY"
	BucketBlocked         Bucket = "BLOCKED"
	BucketBacklog         Bucket = "BACKLOG"
	BucketContainer       Bucket = "CONTAINER"
	BucketDone            Bucket = "DONE"
	BucketCanceled        Bucket = "CANCELED"
)

// Explanation captures Principle #7 (Explainability): why an issue is in its
// current bucket and what concrete condition or action allows it to run next.
type Explanation struct {
	Why       string `json:"why"`
	NextToRun string `json:"next_to_run"`
}

// ClassifiedIssue pairs an Issue with its computed state-machine bucket and
// downstream impact metrics.
type ClassifiedIssue struct {
	Issue            Issue               `json:"issue"`
	EffectiveMode    ExecutionMode       `json:"execution_mode,omitempty"`
	ModeSource       ExecutionModeSource `json:"execution_mode_source,omitempty"`
	Bucket           Bucket              `json:"bucket"`
	UnlockCount      int                 `json:"unlock_count"`
	Reason           string              `json:"reason,omitempty"`
	Explanation      Explanation         `json:"explanation"`
	UnmetBlockers    []string            `json:"unmet_blockers,omitempty"`
	CanceledBlockers []string            `json:"canceled_blockers,omitempty"`
}

// FrontierSummary partitions a PlanGraph into the deterministic Plan Machine
// buckets, with actionable frontiers ranked highest-impact first.
type FrontierSummary struct {
	Project        Project           `json:"project"`
	HumanFrontier  []ClassifiedIssue `json:"human_frontier"`
	AIFrontier     []ClassifiedIssue `json:"ai_frontier"`
	Running        []ClassifiedIssue `json:"running"`
	InReview       []ClassifiedIssue `json:"in_review"`
	Blocked        []ClassifiedIssue `json:"blocked"`
	Backlog        []ClassifiedIssue `json:"backlog"`
	Containers     []ClassifiedIssue `json:"containers,omitempty"`
	Done           []ClassifiedIssue `json:"done"`
	Canceled       []ClassifiedIssue `json:"canceled,omitempty"`
	HITLQuiescent  bool              `json:"hitl_quiescent"`
	PlanComplete   bool              `json:"plan_complete"`
}

// FrontierOptions supplies ephemeral external signals (such as open GitHub PR
// keys) to ComputeFrontierWithOptions without mutating the PlanGraph.
type FrontierOptions struct {
	OpenPRKeys map[string]bool
}

// ComputeFrontier runs Plan Machine's pure deterministic classification over g.
func ComputeFrontier(g *PlanGraph) FrontierSummary {
	return ComputeFrontierWithOptions(g, FrontierOptions{})
}

// ComputeFrontierWithOptions runs Plan Machine's pure deterministic
// classification over g using optional ephemeral signals in opts.
func ComputeFrontierWithOptions(g *PlanGraph, opts FrontierOptions) FrontierSummary {
	out := FrontierSummary{
		HumanFrontier: []ClassifiedIssue{},
		AIFrontier:    []ClassifiedIssue{},
		Running:       []ClassifiedIssue{},
		InReview:      []ClassifiedIssue{},
		Blocked:       []ClassifiedIssue{},
		Backlog:       []ClassifiedIssue{},
		Done:          []ClassifiedIssue{},
	}
	if g == nil {
		return out
	}
	out.Project = g.Project

	byKey := make(map[string]Issue, len(g.Issues))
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

	// Precompute transitive unlock_count for every issue.
	unlockCounts := make(map[string]int, len(g.Issues))
	for _, iss := range g.Issues {
		unlockCounts[iss.Identifier] = computeUnlockCount(iss.Identifier, byKey)
	}

	policy := g.Project.Policy
	if policy.Authority == "" {
		policy = DefaultPolicy()
	}

	for _, iss := range g.Issues {
		effMode, modeSource := ResolveExecutionMode(iss, policy)
		ci := ClassifiedIssue{
			Issue:         iss,
			EffectiveMode: effMode,
			ModeSource:    modeSource,
			UnlockCount:   unlockCounts[iss.Identifier],
		}

		// Terminal states first.
		switch iss.CanonicalState {
		case StateDone:
			ci.Bucket = BucketDone
			ci.Explanation = Explanation{
				Why:       "completed",
				NextToRun: "none (terminal)",
			}
			out.Done = append(out.Done, ci)
			continue
		case StateCanceled, StateDuplicate:
			ci.Bucket = BucketCanceled
			ci.Explanation = Explanation{
				Why:       "canceled (fail-closed for dependents)",
				NextToRun: "none (terminal)",
			}
			out.Canceled = append(out.Canceled, ci)
			continue
		}

		// Parent issues with sub-issues are containers, never dispatched as AI leaves.
		if hasChildren[iss.Identifier] {
			ci.Bucket = BucketContainer
			ci.Reason = "parent container (tracked via sub-issues)"
			ci.Explanation = Explanation{
				Why:       ci.Reason,
				NextToRun: "all sub-issues complete",
			}
			out.Containers = append(out.Containers, ci)
			continue
		}

		if iss.CanonicalState == StateBacklog {
			ci.Bucket = BucketBacklog
			ci.Explanation = Explanation{
				Why:       "in Backlog (not scheduled)",
				NextToRun: "human promotes issue to Ready",
			}
			out.Backlog = append(out.Backlog, ci)
			continue
		}

		// Evaluate blockers for all open non-Backlog leaves.
		var unmet []string
		var canceled []string
		for _, bKey := range iss.BlockedBy {
			blocker, ok := byKey[bKey]
			if !ok {
				// External or missing blocker: conservatively treat as unmet.
				unmet = append(unmet, bKey)
				continue
			}
			if blocker.CanonicalState == StateCanceled || blocker.CanonicalState == StateDuplicate {
				canceled = append(canceled, bKey)
				continue
			}
			if !blockerSatisfied(blocker, iss, policy, opts) {
				unmet = append(unmet, bKey)
			}
		}
		sort.Strings(unmet)
		sort.Strings(canceled)

		// Fail-closed Canceled blocker guard.
		if len(canceled) > 0 {
			ci.Bucket = BucketHITLActionable
			ci.CanceledBlockers = canceled
			ci.Reason = "fail-closed: blocker canceled (" + strings.Join(canceled, ", ") + ")"
			ci.Explanation = Explanation{
				Why:       "fail-closed: blocker " + strings.Join(canceled, ", ") + " canceled",
				NextToRun: "remove canceled dependency edge or cancel this issue",
			}
			out.HumanFrontier = append(out.HumanFrontier, ci)
			continue
		}

		// Derived Needs You: active alert comment, optional plain attention label,
		// or legacy Needs Input workflow state.
		alertKind, _ := ActiveAlert(iss.Comments)
		hasAttnLabel := HasNeedsAttentionLabel(iss.Labels)
		if iss.CanonicalState == StateNeedsInput || alertKind != "" || hasAttnLabel {
			ci.Bucket = BucketHITLActionable
			if len(unmet) > 0 {
				ci.UnmetBlockers = unmet
			}
			switch {
			case alertKind != "":
				//exhaustive:enforce
				switch alertKind {
				case AlertDrift:
					ci.Reason = "upstream ## Result drifted"
					ci.Explanation = Explanation{
						Why:       "upstream ## Result drifted since dispatch",
						NextToRun: "human reviews drift and retries (grid plan retry) or cancels",
					}
				case AlertFailClosed:
					ci.Reason = "fail-closed: blocker canceled"
					ci.Explanation = Explanation{
						Why:       "fail-closed by Plan Machine",
						NextToRun: "remove canceled dependency edge or cancel this issue",
					}
				case AlertOperatorHold:
					ci.Reason = "operator hold — missing checks"
					ci.Explanation = Explanation{
						Why:       "Plan Operator placed issue on hold",
						NextToRun: "human reviews missing checks and retries (grid plan retry) or Operator re-reports",
					}
				case AlertBaseBranchMismatch:
					ci.Reason = "open PR targets an old base_branch"
					ci.Explanation = Explanation{
						Why:       "open PR targets an older base_branch than ## Policy base_branch",
						NextToRun: "retarget PR base on GitHub, merge manually into old base, or retry against new base",
					}
				case AlertEscalated:
					ci.Reason = "escalated by Plan Machine"
					ci.Explanation = Explanation{
						Why:       "escalated by Plan Machine — needs human input",
						NextToRun: "human resolves escalation and retries (grid plan retry) or cancels",
					}
				}
			case hasAttnLabel:
				ci.Reason = "needs human attention (labeled)"
				next := "human clears attention label or moves to Ready / Canceled"
				if effMode == ExecutionModeHuman {
					next = "human answers (grid plan answer) or rejects (grid plan reject)"
				}
				ci.Explanation = Explanation{
					Why:       ci.Reason,
					NextToRun: next,
				}
			default:
				ci.Reason = "needs human input"
				next := "human resolves blocker and moves to Ready (retry) or Canceled"
				if effMode == ExecutionModeHuman {
					next = "human answers (grid plan answer) or rejects (grid plan reject)"
				}
				ci.Explanation = Explanation{
					Why:       "needs human input",
					NextToRun: next,
				}
			}
			out.HumanFrontier = append(out.HumanFrontier, ci)
			continue
		}

		if IsEffectivelyInReviewForPolicy(iss, policy, opts.OpenPRKeys) {
			ci.Bucket = BucketInReview
			why := "PR open and under review"
			if iss.CanonicalState != StateInReview {
				why = "PR open and under review (derived from GitHub PR)"
			}
			next := "human reviews and merges PR"
			if policy.Authority == AuthorityDeliver {
				next = "required CI checks pass for auto-merge"
			}
			ci.Explanation = Explanation{
				Why:       why,
				NextToRun: next,
			}
			out.InReview = append(out.InReview, ci)
			continue
		}

		if iss.CanonicalState == StateInProgress {
			ci.Bucket = BucketAIRunning
			if effMode == ExecutionModeOperator {
				ci.Explanation = Explanation{
					Why:       "In Progress — claimed by Plan Operator",
					NextToRun: "Plan Operator runs grid plan report " + iss.Identifier + " --pass|--hold",
				}
			} else {
				next := "worker records ## Result and finishes"
				if IsPRProducingMode(effMode) {
					next = "worker opens PR and passes CI / merges"
				}
				ci.Explanation = Explanation{
					Why:       "In Progress — AI worker active",
					NextToRun: next,
				}
			}
			out.Running = append(out.Running, ci)
			continue
		}

		// State is Ready (or alias Todo).
		if len(unmet) > 0 {
			ci.Bucket = BucketBlocked
			ci.UnmetBlockers = unmet
			ci.Reason = "blocked by " + strings.Join(unmet, ", ")
			next := "unmet blockers complete (" + strings.Join(unmet, ", ") + ")"
			if allSameRepoBuildStackable(iss, unmet, byKey, policy) {
				next = "unmet blockers reach In Review (" + strings.Join(unmet, ", ") + ")"
			}
			ci.Explanation = Explanation{
				Why:       ci.Reason,
				NextToRun: next,
			}
			out.Blocked = append(out.Blocked, ci)
			continue
		}

		// All blockers satisfied: classify deterministically by resolved ExecutionMode.
		// Zero implicit fallback for unset mode!
		//exhaustive:enforce
		switch effMode {
		case "":
			ci.Bucket = BucketHITLActionable
			ci.Reason = "Choose execution mode"
			ci.Explanation = Explanation{
				Why:       "Choose execution mode",
				NextToRun: "choose an execution mode (fab, code, agent, operator, human) before dispatching",
			}
			out.HumanFrontier = append(out.HumanFrontier, ci)
		case ExecutionModeHuman:
			ci.Bucket = BucketHITLActionable
			label := iss.Kind
			if label == "" {
				label = string(ExecutionModeHuman)
			}
			ci.Reason = "unblocked " + label + " (ready for human)"
			var why, next string
			switch iss.Kind {
			case KindDecision:
				why = "unblocked decision awaiting human choice"
				next = "human answers via Clear Queue or grid plan answer"
			case KindGate:
				why = "unblocked gate awaiting human authorization"
				next = "human approves (grid plan answer) or rejects (grid plan reject)"
			default:
				why = "unblocked human task awaiting resolution"
				next = "human resolves via Clear Queue or grid plan answer"
			}
			ci.Explanation = Explanation{
				Why:       why,
				NextToRun: next,
			}
			out.HumanFrontier = append(out.HumanFrontier, ci)
		case ExecutionModeFab, ExecutionModeCode:
			if policy.Authority == AuthorityExplore {
				ci.Bucket = BucketHITLActionable
				ci.Reason = "authority=explore blocks " + string(effMode) + " dispatch"
				ci.Explanation = Explanation{
					Why:       "authority=explore forbids PR dispatch",
					NextToRun: "raise project authority to build/deliver or cancel",
				}
				out.HumanFrontier = append(out.HumanFrontier, ci)
				continue
			}
			ci.Bucket = BucketAIReady
			ci.Reason = "unblocked " + string(effMode)
			ci.Explanation = Explanation{
				Why:       "unblocked " + string(effMode) + " ready for dispatch",
				NextToRun: "next plan tick dispatches an AI worker",
			}
			out.AIFrontier = append(out.AIFrontier, ci)
		case ExecutionModeAgent:
			ci.Bucket = BucketAIReady
			ci.Reason = "unblocked agent"
			ci.Explanation = Explanation{
				Why:       "unblocked agent ready for dispatch",
				NextToRun: "next plan tick dispatches an AI worker",
			}
			out.AIFrontier = append(out.AIFrontier, ci)
		case ExecutionModeOperator:
			ci.Bucket = BucketAIReady
			ci.Reason = "unblocked operator"
			ci.Explanation = Explanation{
				Why:       "unblocked operator task queued for Plan Operator",
				NextToRun: "Plan Operator accepts with grid plan claim " + iss.Identifier,
			}
			out.AIFrontier = append(out.AIFrontier, ci)
		}
	}

	sortByImpact(out.HumanFrontier)
	sortByImpact(out.AIFrontier)
	sortByIdentifier(out.Running)
	sortByIdentifier(out.InReview)
	sortByIdentifier(out.Blocked)
	sortByIdentifier(out.Backlog)
	sortByIdentifier(out.Containers)
	sortByIdentifier(out.Done)
	sortByIdentifier(out.Canceled)

	openLeaves := len(out.HumanFrontier) + len(out.AIFrontier) + len(out.Running) + len(out.InReview) + len(out.Blocked)
	out.PlanComplete = openLeaves == 0 && len(out.Backlog) == 0 && len(out.Done) > 0
	out.HITLQuiescent = len(out.Running) == 0 && len(out.AIFrontier) == 0 && len(out.HumanFrontier) > 0
	return out
}

// IsAttentionFlagged reports whether iss is flagged for human attention via
// legacy Needs Input state, an active Plan Machine alert comment, or an
// optional plain needs-input/needs-you label.
func IsAttentionFlagged(iss Issue) bool {
	if iss.CanonicalState == StateNeedsInput {
		return true
	}
	kind, _ := ActiveAlert(iss.Comments)
	return kind != "" || HasNeedsAttentionLabel(iss.Labels)
}

// IsEffectivelyInReview reports whether iss is in review — either in Linear's
// In Review state or an unalerted PR-producing issue in In Progress with an
// open GitHub PR (via iss.HasOpenPR or openPRKeys).
func IsEffectivelyInReview(iss Issue, openPRKeys map[string]bool) bool {
	return IsEffectivelyInReviewForPolicy(iss, DefaultPolicy(), openPRKeys)
}

// IsEffectivelyInReviewForPolicy is like IsEffectivelyInReview, resolving
// execution mode against policy (supporting plan default_mode).
func IsEffectivelyInReviewForPolicy(iss Issue, policy ProjectPolicy, openPRKeys map[string]bool) bool {
	if IsAttentionFlagged(iss) {
		return false
	}
	if iss.CanonicalState == StateInReview {
		return true
	}
	effMode, _ := ResolveExecutionMode(iss, policy)
	return iss.CanonicalState == StateInProgress && IsPRProducingMode(effMode) && (iss.HasOpenPR || openPRKeys[iss.Identifier])
}

func blockerSatisfied(blocker, dependent Issue, policy ProjectPolicy, opts FrontierOptions) bool {
	if blocker.CanonicalState == StateDone {
		return true
	}
	// Only same-repo PR-producing -> PR-producing under stacked-prs or
	// cherry-pick-ladder may satisfy at In Review.
	bMode, _ := ResolveExecutionMode(blocker, policy)
	dMode, _ := ResolveExecutionMode(dependent, policy)
	if !IsPRProducingMode(bMode) || !IsPRProducingMode(dMode) {
		return false
	}
	if !IsEffectivelyInReviewForPolicy(blocker, policy, opts.OpenPRKeys) {
		return false
	}
	bRepo := effectiveRepo(blocker, policy)
	dRepo := effectiveRepo(dependent, policy)
	if bRepo == "" || dRepo == "" || !strings.EqualFold(bRepo, dRepo) {
		return false
	}
	mode := effectiveMergeMode(dependent, policy)
	return mode == MergeModeStackedPRs || mode == MergeModeCherryPickLadder
}

func allSameRepoBuildStackable(dependent Issue, unmet []string, byKey map[string]Issue, policy ProjectPolicy) bool {
	dMode, _ := ResolveExecutionMode(dependent, policy)
	if !IsPRProducingMode(dMode) || len(unmet) == 0 {
		return false
	}
	mode := effectiveMergeMode(dependent, policy)
	if mode != MergeModeStackedPRs && mode != MergeModeCherryPickLadder {
		return false
	}
	dRepo := effectiveRepo(dependent, policy)
	if dRepo == "" {
		return false
	}
	for _, bKey := range unmet {
		b, ok := byKey[bKey]
		if !ok {
			return false
		}
		bMode, _ := ResolveExecutionMode(b, policy)
		if !IsPRProducingMode(bMode) {
			return false
		}
		bRepo := effectiveRepo(b, policy)
		if bRepo == "" || !strings.EqualFold(bRepo, dRepo) {
			return false
		}
	}
	return true
}

func effectiveRepo(iss Issue, policy ProjectPolicy) string {
	if iss.Repo != "" {
		return iss.Repo
	}
	return policy.DefaultRepo
}

func effectiveMergeMode(iss Issue, policy ProjectPolicy) string {
	if iss.Mode != "" {
		return iss.Mode
	}
	if policy.MergeMode != "" {
		return policy.MergeMode
	}
	return MergeModeCherryPickLadder
}

func computeUnlockCount(startKey string, byKey map[string]Issue) int {
	visited := make(map[string]bool)
	stack := append([]string(nil), byKey[startKey].Blocks...)
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[cur] {
			continue
		}
		iss, ok := byKey[cur]
		if !ok {
			continue
		}
		if iss.CanonicalState == StateDone || iss.CanonicalState == StateCanceled || iss.CanonicalState == StateDuplicate {
			continue
		}
		visited[cur] = true
		stack = append(stack, iss.Blocks...)
	}
	return len(visited)
}

func sortByImpact(items []ClassifiedIssue) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].UnlockCount != items[j].UnlockCount {
			return items[i].UnlockCount > items[j].UnlockCount
		}
		return compareIdentifier(items[i].Issue.Identifier, items[j].Issue.Identifier) < 0
	})
}

func sortByIdentifier(items []ClassifiedIssue) {
	sort.Slice(items, func(i, j int) bool {
		return compareIdentifier(items[i].Issue.Identifier, items[j].Issue.Identifier) < 0
	})
}

func compareIdentifier(a, b string) int {
	pa, na, oka := splitIdentifier(a)
	pb, nb, okb := splitIdentifier(b)
	if oka && okb && pa == pb {
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
		return 0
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
