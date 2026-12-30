package main

import (
	"strings"

	"grid/internal/gridclient"
	"grid/internal/planmachine"

	"github.com/spf13/cobra"
)

func newPlanTickCmd() *cobra.Command {
	var serverFlag string
	var workspaceFlag string
	var accountFlag string
	var dryRun bool
	var maxWorkers int
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "tick [<project-id-or-url>]",
		Short: "Run one deterministic state-machine pass (reconcile -> promote -> dispatch)",
		Long: `Run one pure, zero-LLM Plan Machine state-machine pass over a Linear Project:
reconcile GitHub PRs and ## Result handoffs, promote unblocked human decisions
to Needs Input, fail closed on Canceled blockers, and dispatch unblocked AI
leaves to the host Autopilot engine via the Grid server.

With --dry-run, computes and prints every planned action without mutating
Linear or spawning any workspace tabs.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			acct, err := validateAccountFlag(accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			client, slug, workspace, err := resolvePlanTargetWithClient(cmd, argRef, serverFlag, workspaceFlag, acct, true)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			res, err := client.TickPlan(cmd.Context(), slug, gridclient.PlanTickRequest{
				Workspace:  workspace,
				DryRun:     dryRun,
				MaxWorkers: maxWorkers,
			}, acct)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			renderPlanTick(sink, res)
			return nil
		},
	}

	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace (default: current workspace)")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview state transitions and dispatches without mutating Linear or spawning tabs")
	cmd.Flags().IntVar(&maxWorkers, "max-workers", planmachine.DefaultMaxWorkers, "Maximum concurrent AI tabs in this workspace")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func renderPlanTick(sink outputSink, res planmachine.TickResult) {
	prefix := "tick"
	if res.DryRun {
		prefix = "tick (dry-run)"
	}
	if res.Skipped {
		sink.Dataf("%s %s (%s) on workspace %s — skipped: %s\n",
			prefix, res.ProjectName, res.ProjectSlug, optionalColumn(res.Workspace), res.SkipReason)
		return
	}
	sink.Dataf("%s %s (%s) on workspace %s — %d action(s)\n",
		prefix, res.ProjectName, res.ProjectSlug, optionalColumn(res.Workspace), len(res.Actions))
	for _, a := range res.Actions {
		key := a.IssueKey
		if key == "" {
			key = "-"
		}
		sink.Dataf("  %-14s %-8s %s\n", a.Kind, key, a.Detail)
	}
	if len(res.WaitingCapacity) > 0 {
		sink.Dataf("Waiting capacity: %s\n", strings.Join(res.WaitingCapacity, ", "))
	}
	if res.PlanComplete {
		sink.Dataf("State: PLAN COMPLETE (%d done)\n", len(res.Frontier.Done))
	} else if res.HITLQuiescent {
		sink.Dataf("State: HITL QUIESCENT (%d waiting on human · 0 AI running)\n", len(res.Frontier.HumanFrontier))
	}
	for _, w := range res.Warnings {
		sink.Notef("warning: %s\n", w)
	}
}
