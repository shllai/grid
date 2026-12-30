package main

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"
)

type planRetryReceipt struct {
	planReceipt
	HintCommentID string `json:"hint_comment_id,omitempty"`
}

func newPlanRetryCmd() *cobra.Command {
	var flags planFlags
	var hint, project string

	cmd := &cobra.Command{
		Use:   "retry <issue-key>",
		Short: "Retry an escalated, drifted, or stuck AI issue by moving it back to Ready",
		Example: `  grid plan retry SHL-13
  grid plan retry SHL-13 --hint "Rebase onto origin/main first"
  grid plan retry SHL-13 --hint - < guidance.md`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			receipt, err := runPlanRetry(cmd, args[0], flags, project, hint, cmd.Flags().Changed("hint"))
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			if flags.asJSON {
				return sink.Envelope(receipt, nil)
			}
			printReceipt(sink, receipt.planReceipt)
			if receipt.HintCommentID != "" {
				sink.Notef("posted retry hint (%s)\n", receipt.HintCommentID)
			}
			return nil
		},
	}
	flags.register(cmd)
	cmd.Flags().StringVar(&hint, "hint", "", "Optional retry guidance comment (or '-' for stdin)")
	cmd.Flags().StringVar(&project, "project", "", "Plan's Linear project id or URL (default: the workspace's bound plan)")
	return cmd
}

func runPlanRetry(cmd *cobra.Command, rawKey string, flags planFlags, project, hintRaw string, hintSet bool) (planRetryReceipt, error) {
	ctx := cmd.Context()
	key, err := planIssueKey(rawKey)
	if err != nil {
		return planRetryReceipt{}, err
	}
	var hintText string
	if hintSet {
		hintText, err = readTextOrStdin(cmd, hintRaw)
		if err != nil {
			return planRetryReceipt{}, err
		}
		hintText = strings.TrimSpace(hintText)
		if hintText == "" {
			return planRetryReceipt{}, usageError(errors.New("--hint must not be empty"))
		}
	}

	client, slug, _, err := resolvePlanTargetWithClient(cmd, project, flags.server, flags.workspace, flags.account, true)
	if err != nil {
		return planRetryReceipt{}, err
	}
	resp, err := client.RetryPlanIssue(ctx, slug, key, hintText, flags.account)
	if err != nil {
		return planRetryReceipt{}, err
	}
	return planRetryReceipt{
		planReceipt: planReceipt{
			Issue:      resp.Issue,
			State:      resp.State,
			Woke:       toPlanWokes(resp.Woke),
			Unreadable: resp.Unreadable,
		},
		HintCommentID: resp.HintCommentID,
	}, nil
}
