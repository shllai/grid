package planmachine

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"grid/internal/linear"
)

// BlockerType is what a human is being asked for on one card.
type BlockerType string

const (
	BlockerDecision            BlockerType = "decision"
	BlockerGate                BlockerType = "gate"
	BlockerStuckAgent          BlockerType = "stuck_agent"
	BlockerUpstreamDrift       BlockerType = "upstream_drift"
	BlockerCanceledEdge        BlockerType = "canceled_edge"
	BlockerScopeException      BlockerType = "scope_exception"
	BlockerChooseExecutionMode BlockerType = "choose_execution_mode"
	BlockerOperatorHold        BlockerType = "operator_hold"
	BlockerBaseBranchMismatch  BlockerType = "base_branch_mismatch"
)

// ParseBlockerType accepts exactly the wire values.
func ParseBlockerType(raw string) (BlockerType, error) {
	switch t := BlockerType(raw); t {
	case BlockerDecision, BlockerGate, BlockerStuckAgent, BlockerUpstreamDrift, BlockerCanceledEdge, BlockerScopeException, BlockerChooseExecutionMode, BlockerOperatorHold, BlockerBaseBranchMismatch:
		return t, nil
	}
	return "", fmt.Errorf("unknown blocker type %q", raw)
}

// BlockerAction is one write or navigation a card allows. Skipping is always
// allowed and writes nothing, so it is not an action.
type BlockerAction string

const (
	BlockerAnswer BlockerAction = "answer"
	BlockerReject BlockerAction = "reject"
	BlockerRetry  BlockerAction = "retry"
	BlockerCancel BlockerAction = "cancel"
	BlockerChart  BlockerAction = "chart"
)

// ParseBlockerAction accepts exactly the wire values.
func ParseBlockerAction(raw string) (BlockerAction, error) {
	switch a := BlockerAction(raw); a {
	case BlockerAnswer, BlockerReject, BlockerRetry, BlockerCancel, BlockerChart:
		return a, nil
	}
	return "", fmt.Errorf("unknown blocker action %q", raw)
}

// BlockerCard is one human blocker with everything needed to clear it. The CLI
// and the plan API serve the same value.
type BlockerCard struct {
	Key           string               `json:"key"`
	Title         string               `json:"title"`
	URL           string               `json:"url"`
	Kind          string               `json:"kind"`
	ExecutionMode linear.ExecutionMode `json:"-"`
	Type          BlockerType          `json:"type"`
	UnlockCount         int                        `json:"unlock_count"`
	Reason              string                     `json:"reason"`
	Explanation         linear.Explanation         `json:"explanation"`
	Question            string                     `json:"question"`
	Options             []BlockerOption            `json:"options"`
	Upstream            []UpstreamResult           `json:"upstream"`
	Actions             []BlockerAction            `json:"actions"`
	RepoRecovery        *RepoRecoveryView          `json:"repo_recovery,omitempty"`
	BaseBranchMismatch  *BaseBranchMismatchView    `json:"base_branch_mismatch,omitempty"`
}

// Allows reports whether the card offers action.
func (c BlockerCard) Allows(action BlockerAction) bool {
	return slices.Contains(c.Actions, action)
}

// BlockerOption is one pre-packaged answer. Source is the key of the issue
// whose text it was read from.
type BlockerOption struct {
	Label       string `json:"label"`
	Detail      string `json:"detail"`
	Recommended bool   `json:"recommended"`
	Source      string `json:"source"`
}

// UpstreamResult is the `## Result` of a direct blocker.
type UpstreamResult struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Result string `json:"result"`
}

// ClearQueue returns one card per human blocker, in the frontier's own rank
// order.
func ClearQueue(g *linear.PlanGraph) []BlockerCard {
	if g == nil {
		return []BlockerCard{}
	}
	return ClearQueueForFrontier(g, linear.ComputeFrontier(g))
}

// ClearQueueForFrontier builds blocker cards from an already-computed
// FrontierSummary so callers with derived frontier options (such as open PRs)
// stay 1:1 with HumanFrontier without recomputing the graph.
func ClearQueueForFrontier(g *linear.PlanGraph, f linear.FrontierSummary) []BlockerCard {
	cards := make([]BlockerCard, 0, len(f.HumanFrontier))
	if g == nil {
		return cards
	}
	for _, ci := range f.HumanFrontier {
		cards = append(cards, blockerCard(g, ci))
	}
	return cards
}

func blockerCard(g *linear.PlanGraph, ci linear.ClassifiedIssue) BlockerCard {
	iss := ci.Issue
	effMode, _ := linear.ResolveExecutionMode(iss, g.Project.Policy)
	if ci.EffectiveMode != "" {
		effMode = ci.EffectiveMode
	}
	upstream := upstreamResults(directUpstream(g, iss))
	card := BlockerCard{
		Key:           iss.Identifier,
		Title:         iss.Title,
		URL:           iss.URL,
		Kind:          iss.Kind,
		ExecutionMode: effMode,
		Type:          blockerType(g.Project.Policy, ci, effMode),
		UnlockCount:   ci.UnlockCount,
		Reason:        ci.Reason,
		Explanation:   ci.Explanation,
		Question:      blockerQuestion(iss),
		Options:       []BlockerOption{},
		Upstream:           upstream,
		RepoRecovery:       ExtractRepoRecovery(iss),
		BaseBranchMismatch: extractBaseBranchMismatch(iss, g.Project.Policy),
	}
	card.Actions = blockerActions(card.Type, iss, effMode)
	if card.Allows(BlockerAnswer) {
		card.Options = blockerOptions(iss, upstream)
	}
	return card
}

func blockerType(policy linear.ProjectPolicy, ci linear.ClassifiedIssue, effMode linear.ExecutionMode) BlockerType {
	iss := ci.Issue
	switch {
	case len(ci.CanceledBlockers) > 0:
		return BlockerCanceledEdge
	case effMode == "" && !linear.IsAttentionFlagged(iss):
		return BlockerChooseExecutionMode
	case iss.Kind == linear.KindDecision:
		return BlockerDecision
	case iss.Kind == linear.KindGate:
		return BlockerGate
	case effMode == linear.ExecutionModeHuman && !linear.IsAttentionFlagged(iss):
		return BlockerDecision
	// A retry would only return here while the authority forbids PR-producing builds.
	case linear.IsPRProducingMode(effMode) && policy.Authority == linear.AuthorityExplore:
		return BlockerScopeException
	case hasOperatorHoldComment(iss.Comments):
		return BlockerOperatorHold
	case hasBaseBranchMismatchComment(iss.Comments):
		return BlockerBaseBranchMismatch
	case linear.IsRetryableMode(effMode) && hasLatestDriftComment(iss.Comments):
		return BlockerUpstreamDrift
	default:
		return BlockerStuckAgent
	}
}

func hasOperatorHoldComment(comments []linear.Comment) bool {
	kind, _ := linear.ActiveAlert(comments)
	return kind == linear.AlertOperatorHold
}

func hasBaseBranchMismatchComment(comments []linear.Comment) bool {
	kind, _ := linear.ActiveAlert(comments)
	return kind == linear.AlertBaseBranchMismatch
}

func hasLatestDriftComment(comments []linear.Comment) bool {
	kind, _ := linear.ActiveAlert(comments)
	return kind == linear.AlertDrift
}

func blockerActions(t BlockerType, iss linear.Issue, effMode linear.ExecutionMode) []BlockerAction {
	//exhaustive:enforce
	switch t {
	case BlockerDecision:
		return []BlockerAction{BlockerAnswer, BlockerChart}
	case BlockerGate:
		return []BlockerAction{BlockerAnswer, BlockerReject, BlockerChart}
	case BlockerOperatorHold:
		return []BlockerAction{BlockerRetry, BlockerCancel, BlockerChart}
	case BlockerBaseBranchMismatch:
		if !linear.IsRetryableMode(effMode) {
			return []BlockerAction{BlockerCancel, BlockerChart}
		}
		return []BlockerAction{BlockerRetry, BlockerCancel, BlockerChart}
	case BlockerStuckAgent, BlockerUpstreamDrift:
		// Nothing dispatches an issue without an executable mode, so a retry would not run.
		if !linear.IsRetryableMode(effMode) {
			return []BlockerAction{BlockerCancel, BlockerChart}
		}
		return []BlockerAction{BlockerRetry, BlockerCancel, BlockerChart}
	case BlockerCanceledEdge:
		if effMode == linear.ExecutionModeHuman {
			return []BlockerAction{BlockerAnswer, BlockerCancel, BlockerChart}
		}
		return []BlockerAction{BlockerCancel, BlockerChart}
	case BlockerScopeException, BlockerChooseExecutionMode:
		return []BlockerAction{BlockerCancel, BlockerChart}
	}
	return []BlockerAction{BlockerChart}
}

var (
	baseMismatchPRRe   = regexp.MustCompile(`PR #(\d+)\s*\((https?://[^)\s]+)\)`)
	baseMismatchLineRe = regexp.MustCompile("(?m)^-\\s+(Dispatched base|PR base|Plan base_branch):\\s*`([^`]+)`")
)

func extractBaseBranchMismatch(iss linear.Issue, policy linear.ProjectPolicy) *BaseBranchMismatchView {
	kind, cm := linear.ActiveAlert(iss.Comments)
	if kind != linear.AlertBaseBranchMismatch || cm == nil {
		return nil
	}
	var prNum int
	var prURL, prBase, dispatchedBase string
	policyBase := strings.TrimSpace(policy.BaseBranch)
	if m := baseMismatchPRRe.FindStringSubmatch(cm.Body); len(m) == 3 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			prNum = n
		}
		prURL = m[2]
	}
	for _, m := range baseMismatchLineRe.FindAllStringSubmatch(cm.Body, -1) {
		if len(m) != 3 {
			continue
		}
		switch m[1] {
		case "Dispatched base":
			dispatchedBase = m[2]
		case "PR base":
			prBase = m[2]
		case "Plan base_branch":
			if policyBase == "" {
				policyBase = m[2]
			}
		}
	}
	return BuildBaseBranchMismatchView(prNum, prURL, prBase, dispatchedBase, policyBase)
}

func upstreamResults(deps []linear.Issue) []UpstreamResult {
	out := []UpstreamResult{}
	for _, dep := range deps {
		if dep.Result == nil || strings.TrimSpace(dep.Result.Body) == "" {
			continue
		}
		out = append(out, UpstreamResult{
			Key:    dep.Identifier,
			Title:  dep.Title,
			URL:    dep.URL,
			Result: strings.TrimSpace(dep.Result.Body),
		})
	}
	return out
}

// blockerQuestion is the description's `## Question` section, else the whole
// description, else the title.
func blockerQuestion(iss linear.Issue) string {
	if body := markdownSection(iss.Description, "question"); body != "" {
		return body
	}
	if desc := strings.TrimSpace(iss.Description); desc != "" {
		return desc
	}
	return iss.Title
}
