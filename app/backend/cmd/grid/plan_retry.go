package main

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"grid/internal/gridclient"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/planmachine"
)

type planRetryReceipt struct {
	planReceipt
	WorktreeMode     string `json:"worktree_mode,omitempty"`
	HintCommentID    string `json:"hint_comment_id,omitempty"`
	ClonedRepo       string `json:"cloned_repo,omitempty"`
	ClonedPath       string `json:"cloned_path,omitempty"`
	OpID             string `json:"op_id,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay,omitempty"`
}

func newPlanRetryCmd() *cobra.Command {
	var flags planFlags
	var hint, project, cloneURL, group, opID, worktreeMode string
	var clone bool

	cmd := &cobra.Command{
		Use:   "retry <issue-key>",
		Short: "Retry an escalated, drifted, or stuck AI issue by moving it back to Ready",
		Example: `  grid plan retry SHL-13
  grid plan retry SHL-13 --worktree-mode resume
  grid plan retry SHL-13 --worktree-mode fresh
  grid plan retry SHL-13 --hint "Rebase onto origin/main first"
  grid plan retry SHL-13 --clone
  grid plan retry SHL-13 --clone-url git@github.com:org/repo.git --group org
  grid plan retry SHL-13 --hint - < guidance.md`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			receipt, err := runPlanRetry(cmd, args[0], flags, planRetryOptions{
				project:      project,
				hintRaw:      hint,
				hintSet:      cmd.Flags().Changed("hint"),
				worktreeMode: worktreeMode,
				clone:        clone,
				cloneURL:     cloneURL,
				group:        group,
				opID:         opID,
			})
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			if flags.asJSON {
				return sink.Envelope(receipt, nil)
			}
			printReceipt(sink, receipt.planReceipt)
			if receipt.ClonedRepo != "" {
				if receipt.ClonedPath != "" {
					sink.Notef("cloned %s -> %s\n", receipt.ClonedRepo, receipt.ClonedPath)
				} else {
					sink.Notef("cloned %s\n", receipt.ClonedRepo)
				}
			}
			if receipt.HintCommentID != "" {
				sink.Notef("posted retry hint (%s)\n", receipt.HintCommentID)
			}
			return nil
		},
	}
	flags.register(cmd)
	cmd.Flags().StringVar(&hint, "hint", "", "Optional retry guidance comment (or '-' for stdin)")
	cmd.Flags().StringVar(&project, "project", "", "Plan's Linear project id or URL (default: the workspace's bound plan)")
	cmd.Flags().BoolVar(&clone, "clone", false, "Clone the issue's registered hop repository on the owner host before retrying")
	cmd.Flags().StringVar(&cloneURL, "clone-url", "", "Clone and register a git repository URL via hop on the owner host before retrying")
	cmd.Flags().StringVar(&group, "group", "", "Optional hop group when using --clone-url")
	cmd.Flags().StringVar(&worktreeMode, "worktree-mode", "resume", "Retained worktree handling on retry (resume|fresh)")
	cmd.Flags().StringVar(&opID, "op-id", "", "Optional idempotency operation ID (op_...) for safe retry replay")
	return cmd
}

type planRetryOptions struct {
	project      string
	hintRaw      string
	hintSet      bool
	worktreeMode string
	clone        bool
	cloneURL     string
	group        string
	opID         string
}

func runPlanRetry(cmd *cobra.Command, rawKey string, flags planFlags, opts planRetryOptions) (planRetryReceipt, error) {
	ctx := cmd.Context()
	key, err := planIssueKey(rawKey)
	if err != nil {
		return planRetryReceipt{}, err
	}
	wtMode, modeErr := planmachine.ParseRetryWorktreeMode(opts.worktreeMode)
	if modeErr != nil {
		return planRetryReceipt{}, usageError(modeErr)
	}
	var hintText string
	if opts.hintSet {
		hintText, err = readTextOrStdin(cmd, opts.hintRaw)
		if err != nil {
			return planRetryReceipt{}, err
		}
		hintText = strings.TrimSpace(hintText)
		if hintText == "" {
			return planRetryReceipt{}, usageError(errors.New("--hint must not be empty"))
		}
	}
	cloneURL := strings.TrimSpace(opts.cloneURL)
	group := strings.TrimSpace(opts.group)
	opID := strings.TrimSpace(opts.opID)
	if opID != "" {
		if err := gridv2.ValidateOpID(opID); err != nil {
			return planRetryReceipt{}, usageError(err)
		}
	}
	if cloneURL != "" {
		if err := hop.ValidateCloneURL(cloneURL); err != nil {
			return planRetryReceipt{}, usageError(err)
		}
	}
	if group != "" {
		if cloneURL == "" {
			return planRetryReceipt{}, usageError(errors.New("--group requires --clone-url"))
		}
		if err := hop.ValidateGroupName(group); err != nil {
			return planRetryReceipt{}, usageError(err)
		}
	}

	client, slug, _, err := resolvePlanTargetWithClient(cmd, opts.project, flags.server, flags.workspace, flags.account, true)
	if err != nil {
		return planRetryReceipt{}, err
	}
	if opts.clone || cloneURL != "" {
		resp, err := client.CloneAndRetryPlanIssue(ctx, slug, key, gridclient.PlanCloneAndRetryRequest{
			URL:   cloneURL,
			Group: group,
			Hint:  hintText,
			OpID:  opID,
		}, flags.account)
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
			HintCommentID:    resp.HintCommentID,
			ClonedRepo:       resp.ClonedRepo,
			ClonedPath:       resp.ClonedPath,
			OpID:             resp.OpID,
			IdempotentReplay: resp.IdempotentReplay,
		}, nil
	}
	resp, err := client.RetryPlanIssueWithOptions(ctx, slug, key, gridclient.PlanRetryRequest{
		Hint:         hintText,
		WorktreeMode: string(wtMode),
		OpID:         opID,
	}, flags.account)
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
		WorktreeMode:     resp.WorktreeMode,
		HintCommentID:    resp.HintCommentID,
		OpID:             resp.OpID,
		IdempotentReplay: resp.IdempotentReplay,
	}, nil
}
