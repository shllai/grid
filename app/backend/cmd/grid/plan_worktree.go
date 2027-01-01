package main

import (
	"strings"

	"github.com/spf13/cobra"

	"grid/internal/gridclient"
	"grid/internal/gridv2"
)

func newPlanWorktreeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "worktree",
		Short: "Inspect or safely clean up retained plan issue worktrees",
	}
	cmd.AddCommand(newPlanWorktreeCleanupCmd())
	return cmd
}

func newPlanWorktreeCleanupCmd() *cobra.Command {
	var flags planFlags
	var project, opID string

	cmd := &cobra.Command{
		Use:   "cleanup <issue-key>",
		Short: "Safely delete a clean, unoccupied retained worktree for a plan issue",
		Example: `  grid plan worktree cleanup SHL-13
  grid plan worktree cleanup SHL-13 --project 573761b6c268 --json`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			key, err := planIssueKey(args[0])
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			opID = strings.TrimSpace(opID)
			if opID != "" {
				if err := gridv2.ValidateOpID(opID); err != nil {
					return finishPlanResult(sink, flags.asJSON, nil, usageError(err))
				}
			}
			client, slug, _, err := resolvePlanTargetWithClient(cmd, project, flags.server, flags.workspace, flags.account, true)
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			resp, err := client.CleanupPlanIssueWorktree(cmd.Context(), slug, key, gridclient.PlanWorktreeCleanupRequest{
				OpID: opID,
			}, flags.account)
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			if flags.asJSON {
				return sink.Envelope(resp, nil)
			}
			if resp.Removed {
				sink.Dataf("✓ %s worktree cleaned up: %s (branch %s)\n", resp.Issue, resp.Path, resp.Branch)
			} else {
				sink.Dataf("✓ %s worktree already absent\n", resp.Issue)
			}
			return nil
		},
	}
	flags.register(cmd)
	cmd.Flags().StringVar(&project, "project", "", "Plan's Linear project id or URL (default: the workspace's bound plan)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Optional idempotency operation ID (op_...) for safe cleanup replay")
	return cmd
}
