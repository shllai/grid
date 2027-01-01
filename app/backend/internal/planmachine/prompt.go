package planmachine

import (
	"fmt"
	"slices"
	"strings"

	"grid/internal/linear"
	"grid/internal/operator"
)

// AutopilotItemID returns the canonical host-level Attempt id for a qualified
// PlanKey and Linear issue identifier (e.g. "shllai:960a9fcf1722", "SHL-10" ->
// "plan:shllai:960a9fcf1722:SHL-10"). A deterministic id lets Autopilot's
// duplicate-id check act as a crash-safe claim guard across retries while
// isolating identical issue keys across concurrent plans on one host.
func AutopilotItemID(plan operator.PlanKey, issueKey string) string {
	return operator.AttemptID(plan, issueKey)
}

// IsPlainIssue reports whether iss should be enqueued with `plain: true`
// (bypassing /fab-new). Research/prototype/agent and code/`mode:plain` pieces
// always run plain; fab pieces require fab/.
func IsPlainIssue(iss linear.Issue, repoPath string, hasFab func(string) bool) bool {
	return IsPlainIssueForPolicy(iss, linear.ProjectPolicy{}, repoPath, hasFab)
}

// IsPlainIssueForPolicy resolves iss's execution mode against policy and
// reports whether Autopilot should run it with `plain: true`.
func IsPlainIssueForPolicy(iss linear.Issue, policy linear.ProjectPolicy, repoPath string, hasFab func(string) bool) bool {
	effMode, _ := linear.ResolveExecutionMode(iss, policy)
	//exhaustive:enforce
	switch effMode {
	case linear.ExecutionModeCode, linear.ExecutionModeAgent, linear.ExecutionModeOperator, linear.ExecutionModeHuman, "":
		return true
	case linear.ExecutionModeFab:
		if iss.ExecutionMode == linear.ExecutionModeFab {
			return false
		}
		if hasFab == nil || strings.TrimSpace(repoPath) == "" {
			return true
		}
		return !hasFab(repoPath)
	}
	return true
}

// ExtractGoalSection extracts the `## Goal` (or legacy `## Destination`) prose
// from Project.content for compact context-packet injection.
func ExtractGoalSection(content string) string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	var lines []string
	inGoal := false
	for _, raw := range strings.Split(normalized, "\n") {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "## ") {
			h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(t, "## ")))
			if h == "goal" || h == "destination" {
				inGoal = true
				continue
			}
			if inGoal {
				break
			}
		}
		if inGoal {
			lines = append(lines, raw)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// BuildContextPacket assembles the focused 4-part prompt injected when
// dispatching an AI plan issue (spec-plan-machine.md § 6.1):
//  1. Plan Goal & Policy
//  2. This Issue's Brief
//  3. Direct Upstream `## Result` Comments
//  4. Evidence-Based Completion & Handoff Rule
func BuildContextPacket(g *linear.PlanGraph, iss linear.Issue) string {
	var b strings.Builder

	// 1. Plan Goal & Policy
	fmt.Fprintf(&b, "# Plan: %s (%s)\n", g.Project.Name, g.Project.SlugID)
	if goal := ExtractGoalSection(g.Project.Content); goal != "" {
		fmt.Fprintf(&b, "\n## Plan Goal\n%s\n", goal)
	}
	pol := g.Project.Policy
	fmt.Fprintf(&b, "\n## Policy\n- Authority: `%s`\n- Merge mode: `%s`\n", pol.Authority, pol.MergeMode)
	if pol.BaseBranch != "" {
		fmt.Fprintf(&b, "- Base branch: `%s`\n", pol.BaseBranch)
	}
	fmt.Fprintf(&b, "- Plan URL: %s\n", g.Project.URL)

	// 2. This Issue's Brief
	writeIssueBrief(&b, iss)

	// 3. Direct Upstream ## Result Comments
	writeUpstreamResults(&b, iss, directUpstream(g, iss))

	// 4. Completion & Handoff Rule
	effMode, _ := linear.ResolveExecutionMode(iss, pol)
	fmt.Fprintf(&b, "\n## Completion & Handoff Rule\n")
	switch {
	case linear.IsPRProducingMode(effMode):
		fmt.Fprintf(&b, "- Produce **1 scoped PR** referencing `%s` (e.g. include `(%s)` in the PR title and `Closes %s` in the PR body).\n",
			iss.Identifier, iss.Identifier, iss.Identifier)
		if ref := linear.ParseProjectRef(g.Project.URL); ref.OrgSlug != "" {
			if pk, err := operator.NewPlanKey(ref.OrgSlug, g.Project.SlugID); err == nil {
				fmt.Fprintf(&b, "- Include `Plan: %s` in the PR body so PR reconciliation stays isolated when issue keys repeat across Linear orgs.\n", pk.String())
			}
		}
		if pol.BaseBranch != "" {
			fmt.Fprintf(&b, "- Target base branch `%s`: open your PR against `%s` (e.g. `gh pr create --base %s`). Fab changes inherit `base_branch` from spawn (`fab status set-base-branch <change> %s`); PRs targeting any other branch will be escalated to Needs You.\n",
				pol.BaseBranch, pol.BaseBranch, pol.BaseBranch, pol.BaseBranch)
		}
		if effMode == linear.ExecutionModeCode {
			fmt.Fprintf(&b, "- Work directly on this branch without `/fab-new` pipeline ceremony.\n")
		}
		fmt.Fprintf(&b, "- If this work turns out to require multiple PRs or another repo, do NOT open untracked PRs: propose sub-issues in `Backlog` via `xk plan propose %s --parent %s ...` and escalate.\n",
			g.Project.SlugID, iss.Identifier)
		fmt.Fprintf(&b, "- Before finishing, record a concise (<10 lines) `## Result` handoff via `xk plan result %s \"<outcome, invariants, caveats>\"`.\n",
			iss.Identifier)
	case iss.Kind == linear.KindPrototype:
		fmt.Fprintf(&b, "- Build a disposable prototype / interactive artifact (use `xk present <file>` if HTML). Do NOT open a code PR unless explicitly requested in the brief.\n")
		fmt.Fprintf(&b, "- Record the artifact link, try instructions, and recommendation via `xk plan result %s -`, then exit cleanly.\n",
			iss.Identifier)
	default: // agent / research
		fmt.Fprintf(&b, "- Investigate and synthesize concrete findings, sources, and remaining uncertainties. Do NOT open a code PR.\n")
		fmt.Fprintf(&b, "- Record your concise (<10 lines) findings via `xk plan result %s -`, then exit cleanly.\n",
			iss.Identifier)
	}
	if !linear.IsPRProducingMode(effMode) && blocksDecision(g, iss) {
		fmt.Fprintf(&b, "- A human decides from your `## Result`: end it with an `## Options` list of the options you considered, one `- **Label** — detail` item each, then a `Recommendation: <Label>` line.\n")
	}

	return strings.TrimSpace(b.String())
}

func writeIssueBrief(b *strings.Builder, iss linear.Issue) {
	fmt.Fprintf(b, "\n## Issue Brief: %s — %s\n", iss.Identifier, iss.Title)
	if iss.ExecutionMode != "" {
		fmt.Fprintf(b, "- Mode: `%s`\n", iss.ExecutionMode)
	}
	if iss.Kind != "" || iss.ExecutionMode == "" {
		fmt.Fprintf(b, "- Kind: `%s`\n", iss.Kind)
	}
	if iss.Repo != "" {
		fmt.Fprintf(b, "- Repo: `%s`\n", iss.Repo)
	}
	if iss.URL != "" {
		fmt.Fprintf(b, "- Issue URL: %s\n", iss.URL)
	}
	if desc := strings.TrimSpace(iss.Description); desc != "" {
		fmt.Fprintf(b, "\n%s\n", desc)
	}
}

// blocksDecision reports whether a decision/human issue of the plan waits on iss.
func blocksDecision(g *linear.PlanGraph, iss linear.Issue) bool {
	return slices.ContainsFunc(g.Issues, func(it linear.Issue) bool {
		return it.Kind == linear.KindDecision &&
			(slices.Contains(iss.Blocks, it.Identifier) || slices.Contains(it.BlockedBy, iss.Identifier))
	})
}

// directUpstream returns the issues that directly block iss and are in the plan.
func directUpstream(g *linear.PlanGraph, iss linear.Issue) []linear.Issue {
	byKey := make(map[string]linear.Issue, len(g.Issues))
	for _, it := range g.Issues {
		byKey[it.Identifier] = it
	}
	var deps []linear.Issue
	for _, key := range iss.BlockedBy {
		if dep, ok := byKey[key]; ok {
			deps = append(deps, dep)
		}
	}
	return deps
}

func writeUpstreamResults(b *strings.Builder, iss linear.Issue, deps []linear.Issue) {
	if len(iss.BlockedBy) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## Direct Upstream Results\n")
	for _, dep := range deps {
		if dep.Result != nil && strings.TrimSpace(dep.Result.Body) != "" {
			fmt.Fprintf(b, "\n### %s — %s\n%s\n", dep.Identifier, dep.Title, strings.TrimSpace(dep.Result.Body))
		} else {
			fmt.Fprintf(b, "\n### %s — %s\n_(No ## Result recorded; see %s)_\n", dep.Identifier, dep.Title, dep.URL)
		}
	}
}
