package planmachine

import (
	"context"
	"fmt"
	"net/url"

	"grid/internal/linear"
	"grid/internal/operator"
)

func hitlKey(plan operator.PlanKey, issueKey string) string {
	return "hitl:" + plan.String() + ":" + issueKey
}

func quiescentKey(plan operator.PlanKey) string {
	return "quiescent:" + plan.String()
}

func completeKey(plan operator.PlanKey) string {
	return "plan-complete:" + plan.String()
}

// queueLink opens the workspace's Clear Queue.
func queueLink(env Env) string {
	ws := url.PathEscape(env.Workspace)
	return "/workspace/" + ws + "?plan=queue"
}

// notifyHuman sends at most one push for the pass: the plan completed, or a
// blocker is new, or the plan came to rest waiting on the human.
func notifyHuman(ctx context.Context, env Env, plan operator.PlanKey, g *linear.PlanGraph, res *TickResult, dryRun bool) {
	frontier := res.Frontier
	if !dryRun {
		forgetEnded(env.Dedupe, plan, g, frontier)
	}

	if frontier.PlanComplete {
		if !env.Dedupe.Announce(completeKey(plan), dryRun) {
			return
		}
		res.Actions = append(res.Actions, Action{
			Kind:    ActionPlanComplete,
			Detail:  fmt.Sprintf("all %d plan issues verified Done", len(frontier.Done)),
			Applied: !dryRun,
		})
		if !dryRun && env.Notify != nil {
			env.Notify(ctx, "Plan Complete: "+g.Project.Name, fmt.Sprintf("All %d issues verified Done. Ready for goal-level check.", len(frontier.Done)), queueLink(env))
		}
		return
	}
	if len(frontier.HumanFrontier) == 0 {
		return
	}

	var newly []linear.ClassifiedIssue
	for _, ci := range frontier.HumanFrontier {
		if env.Dedupe.Announce(hitlKey(plan, ci.Issue.Identifier), dryRun) {
			newly = append(newly, ci)
		}
	}
	quiesced := frontier.HITLQuiescent && env.Dedupe.Announce(quiescentKey(plan), dryRun)
	if len(newly) == 0 && !quiesced {
		return
	}

	top := frontier.HumanFrontier[0]
	detail := fmt.Sprintf("%d human blocker(s); top: %s (unlocks %d)", len(frontier.HumanFrontier), top.Issue.Identifier, top.UnlockCount)
	if len(newly) > 0 && newly[0].Issue.Identifier != top.Issue.Identifier {
		detail += "; new: " + newly[0].Issue.Identifier
	}
	if frontier.HITLQuiescent {
		detail += " — HITL Quiescent (0 AI running)"
	}
	res.Actions = append(res.Actions, Action{
		Kind:     ActionNotifyHITL,
		IssueKey: top.Issue.Identifier,
		Detail:   detail,
		Applied:  !dryRun,
	})
	if !dryRun && env.Notify != nil {
		env.Notify(ctx, fmt.Sprintf("Needs You (%d): %s", len(frontier.HumanFrontier), g.Project.Name), detail, queueLink(env))
	}
}

// forgetEnded drops the record of what is no longer true, so a blocker that
// comes back, or a new quiescent spell, is announced again.
func forgetEnded(d *NotifyDedupe, plan operator.PlanKey, g *linear.PlanGraph, frontier linear.FrontierSummary) {
	waiting := make(map[string]bool, len(frontier.HumanFrontier))
	for _, ci := range frontier.HumanFrontier {
		waiting[ci.Issue.Identifier] = true
	}
	for _, iss := range g.Issues {
		if !waiting[iss.Identifier] {
			d.Clear(hitlKey(plan, iss.Identifier))
		}
	}
	if !frontier.HITLQuiescent {
		d.Clear(quiescentKey(plan))
	}
}
