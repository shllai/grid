package main

import (
	"cmp"

	"github.com/spf13/cobra"
)

func newPlanPreflightCmd() *cobra.Command {
	var flags planFlags
	var project string

	cmd := &cobra.Command{
		Use:   "preflight <issue-key>",
		Short: "Run launch preflight checks (repo, base, mode, WORKTREE_INIT_SCRIPT) for a plan issue",
		Example: `  grid plan preflight SHL-13
  grid plan preflight SHL-13 --project 573761b6c268 --json`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			key, err := planIssueKey(args[0])
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			client, slug, _, err := resolvePlanTargetWithClient(cmd, project, flags.server, flags.workspace, flags.account, true)
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			resp, err := client.PreflightPlanIssue(cmd.Context(), slug, key, flags.account)
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			if flags.asJSON {
				return sink.Envelope(resp, nil)
			}
			pf := resp.Preflight
			sink.Dataf("%s preflight: %s\n", resp.Issue, pf.Status)
			sink.Dataf("  repo:   %s (%s)\n", cmp.Or(pf.RepoName, "-"), cmp.Or(pf.RepoPath, "unresolved"))
			sink.Dataf("  base:   %s (%s)\n", cmp.Or(pf.BaseBranch, "-"), cmp.Or(pf.BaseSource, "default"))
			sink.Dataf("  mode:   %s (%s)\n", cmp.Or(pf.ExecutionMode, "unset"), cmp.Or(pf.ExecutionModeSource, "-"))
			sink.Dataf("  fab/:   %v\n", pf.HasFab)
			sink.Dataf("  init:   %s (source: %s)\n", cmp.Or(pf.WorktreeInitScript, "-"), pf.WorktreeInitSource)
			for _, chk := range pf.Checks {
				sink.Dataf("  [%s] %s: %s\n", chk.Severity, chk.Code, chk.Message)
				if chk.Remediation != "" {
					sink.Dataf("      fix: %s\n", chk.Remediation)
				}
			}
			return nil
		},
	}
	flags.register(cmd)
	cmd.Flags().StringVar(&project, "project", "", "Plan's Linear project id or URL (default: the workspace's bound plan)")
	return cmd
}
