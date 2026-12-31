package main

import (
	"context"
	"fmt"

	"grid/internal/gridclient"
	"grid/internal/linear"

	"github.com/spf13/cobra"
)

func newPlanIssueDuplicateCmd() *cobra.Command {
	return newPlanIssueConsolidateCmd(linear.ConsolidationModeDuplicate)
}

func newPlanIssueSupersedeCmd() *cobra.Command {
	return newPlanIssueConsolidateCmd(linear.ConsolidationModeSupersede)
}

func newPlanIssueConsolidateCmd(mode linear.ConsolidationMode) *cobra.Command {
	var reasonFlag, accountFlag string
	var noPreserveLinks, dryRun, asJSON bool

	use := "duplicate <source-key> <canonical-key>"
	short := "Mark source issue as duplicate of canonical issue, preserving source links"
	//exhaustive:enforce
	switch mode {
	case linear.ConsolidationModeDuplicate:
		// Default usage and description above.
	case linear.ConsolidationModeSupersede:
		use = "supersede <old-key> <replacement-key>"
		short = "Supersede old issue with replacement issue, preserving source links"
	}

	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			res, printedTarget, err := runPlanIssueConsolidate(cmd, sink, mode, args[0], args[1], reasonFlag, accountFlag, noPreserveLinks, dryRun, asJSON)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if !printedTarget {
				printTargetContext(sink, asJSON, res.Target)
			}
			renderPlanIssueConsolidate(sink, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&reasonFlag, "reason", "", "Optional consolidation reason (or '-' for stdin)")
	cmd.Flags().BoolVar(&noPreserveLinks, "no-preserve-links", false, "Do not post link-preserving consolidation comment on target issue")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview target and planned actions without mutating Linear")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runPlanIssueConsolidate(
	cmd *cobra.Command,
	sink outputSink,
	mode linear.ConsolidationMode,
	rawSource, rawTarget, reasonFlag, accountFlag string,
	noPreserveLinks, dryRun, asJSON bool,
) (gridclient.PlanIssueConsolidateResponse, bool, error) {
	sourceKey, err := planIssueKey(rawSource)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, false, err
	}
	targetKey, err := planIssueKey(rawTarget)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, false, err
	}
	if sourceKey == targetKey {
		return gridclient.PlanIssueConsolidateResponse{}, false, usageError(fmt.Errorf("cannot mark %s as %s of itself", sourceKey, mode))
	}
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, false, err
	}
	reason, err := readTextOrStdin(cmd, reasonFlag)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, false, err
	}

	req := gridclient.PlanIssueConsolidateRequest{
		Target:          targetKey,
		Reason:          reason,
		NoPreserveLinks: noPreserveLinks,
		Account:         acct,
		DryRun:          dryRun,
	}

	ctx := cmdContext(cmd)
	client, cerr := resolveGridClient(cmd)
	if cerr == nil {
		res, lerr := client.ConsolidatePlanIssue(ctx, "_", sourceKey, mode, req, acct)
		if lerr == nil {
			return res, false, nil
		}
		if !canFallbackPlanLinkDirect(cmd, lerr) {
			return gridclient.PlanIssueConsolidateResponse{}, false, lerr
		}
	} else if !canFallbackPlanLinkDirect(cmd, cerr) {
		return gridclient.PlanIssueConsolidateResponse{}, false, cerr
	}

	res, err := runPlanIssueConsolidateDirect(ctx, sink, asJSON, mode, sourceKey, req)
	return res, true, err
}

func runPlanIssueConsolidateDirect(
	ctx context.Context,
	sink outputSink,
	asJSON bool,
	mode linear.ConsolidationMode,
	sourceKey string,
	req gridclient.PlanIssueConsolidateRequest,
) (gridclient.PlanIssueConsolidateResponse, error) {
	accountKey, lClient, err := directClientForIssue(ctx, req.Account, sourceKey)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, err
	}
	res, err := linear.PlanIssueConsolidate(ctx, lClient, linear.IssueConsolidateWorkflowInput{
		Mode:            mode,
		SourceKey:       sourceKey,
		TargetKey:       req.Target,
		Reason:          req.Reason,
		NoPreserveLinks: req.NoPreserveLinks,
		DryRun:          req.DryRun,
		Account:         directTargetAccountInfo(accountKey),
		OnTarget: func(t linear.TargetContext) {
			printTargetContext(sink, asJSON, t)
		},
	})
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, wrapPlanningDirectErr(err)
	}
	return gridclient.PlanIssueConsolidateResponse{
		DryRun:          res.DryRun,
		Mode:            res.Mode,
		Target:          res.Target,
		Source:          res.Source,
		Canonical:       res.Canonical,
		State:           res.State,
		RelationID:      res.RelationID,
		TargetCommentID: res.TargetCommentID,
		SourceCommentID: res.SourceCommentID,
		PreservedLinks:  res.PreservedLinks,
		Warnings:        res.Warnings,
		Changed:         res.Changed,
		PlannedActions:  res.PlannedActions,
	}, nil
}

func renderPlanIssueConsolidate(sink outputSink, res gridclient.PlanIssueConsolidateResponse) {
	for _, w := range res.Warnings {
		sink.Notef("warning: %s\n", w)
	}
	if res.DryRun {
		sink.Dataf("dry-run: no Linear changes made\n")
		for _, a := range res.PlannedActions {
			sink.Dataf("  - %s\n", a)
		}
		return
	}
	//exhaustive:enforce
	switch res.Mode {
	case linear.ConsolidationModeDuplicate:
		sink.Dataf("marked %s as duplicate of %s (state=%s, preserved_links=%d)\n", res.Source, res.Canonical, res.State, len(res.PreservedLinks))
	case linear.ConsolidationModeSupersede:
		sink.Dataf("superseded %s with %s (state=%s, preserved_links=%d)\n", res.Source, res.Canonical, res.State, len(res.PreservedLinks))
	}
}

// --- grid plan issue relate / unrelate ---

func newPlanIssueRelateCmd() *cobra.Command {
	return newPlanIssueRelateEdgeCmd(true)
}

func newPlanIssueUnrelateCmd() *cobra.Command {
	return newPlanIssueRelateEdgeCmd(false)
}

func newPlanIssueRelateEdgeCmd(add bool) *cobra.Command {
	var accountFlag string
	var dryRun, asJSON bool

	use := "relate <issue-a> <issue-b>"
	short := "Create a symmetric non-blocking `related` link between two issues"
	if !add {
		use = "unrelate <issue-a> <issue-b>"
		short = "Remove a symmetric `related` link between two issues"
	}

	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			res, printedTarget, err := runPlanIssueRelate(cmd, sink, add, args[0], args[1], accountFlag, dryRun, asJSON)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			if !printedTarget {
				printTargetContext(sink, asJSON, res.Target)
			}
			renderPlanIssueRelate(sink, add, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview target and planned actions without mutating Linear")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runPlanIssueRelate(
	cmd *cobra.Command,
	sink outputSink,
	add bool,
	rawA, rawB, accountFlag string,
	dryRun, asJSON bool,
) (gridclient.PlanIssueRelateResponse, bool, error) {
	keyA, err := planIssueKey(rawA)
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, false, err
	}
	keyB, err := planIssueKey(rawB)
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, false, err
	}
	if keyA == keyB {
		return gridclient.PlanIssueRelateResponse{}, false, usageError(fmt.Errorf("cannot relate %s to itself", keyA))
	}
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, false, err
	}

	req := gridclient.PlanIssueRelateRequest{
		Target:  keyB,
		Account: acct,
		DryRun:  dryRun,
	}
	ctx := cmdContext(cmd)
	client, cerr := resolveGridClient(cmd)
	if cerr == nil {
		var (
			res  gridclient.PlanIssueRelateResponse
			lerr error
		)
		if add {
			res, lerr = client.RelatePlanIssues(ctx, "_", keyA, req, acct)
		} else {
			res, lerr = client.UnrelatePlanIssues(ctx, "_", keyA, req, acct)
		}
		if lerr == nil {
			return res, false, nil
		}
		if !canFallbackPlanLinkDirect(cmd, lerr) {
			return gridclient.PlanIssueRelateResponse{}, false, lerr
		}
	} else if !canFallbackPlanLinkDirect(cmd, cerr) {
		return gridclient.PlanIssueRelateResponse{}, false, cerr
	}

	res, err := runPlanIssueRelateDirect(ctx, sink, asJSON, add, keyA, req)
	return res, true, err
}

func runPlanIssueRelateDirect(
	ctx context.Context,
	sink outputSink,
	asJSON bool,
	add bool,
	keyA string,
	req gridclient.PlanIssueRelateRequest,
) (gridclient.PlanIssueRelateResponse, error) {
	accountKey, lClient, err := directClientForIssue(ctx, req.Account, keyA)
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, err
	}
	res, err := linear.PlanIssueRelateEdge(ctx, lClient, linear.IssueRelateWorkflowInput{
		Add:       add,
		IssueKey:  keyA,
		TargetKey: req.Target,
		DryRun:    req.DryRun,
		Account:   directTargetAccountInfo(accountKey),
		OnTarget: func(t linear.TargetContext) {
			printTargetContext(sink, asJSON, t)
		},
	})
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, wrapPlanningDirectErr(err)
	}
	return gridclient.PlanIssueRelateResponse{
		DryRun:         res.DryRun,
		Target:         res.Target,
		Issue:          res.Issue,
		RelatedIssue:   res.RelatedIssue,
		RelationID:     res.RelationID,
		RemovedIDs:     res.RemovedIDs,
		Removed:        res.Removed,
		Changed:        res.Changed,
		PlannedActions: res.PlannedActions,
	}, nil
}

func renderPlanIssueRelate(sink outputSink, add bool, res gridclient.PlanIssueRelateResponse) {
	if res.DryRun {
		sink.Dataf("dry-run: no Linear changes made\n")
		for _, a := range res.PlannedActions {
			sink.Dataf("  - %s\n", a)
		}
		return
	}
	if add {
		if res.Changed {
			sink.Dataf("related %s <-> %s\n", res.Issue, res.RelatedIssue)
			return
		}
		sink.Dataf("%s and %s are already related\n", res.Issue, res.RelatedIssue)
		return
	}
	if res.Changed {
		sink.Dataf("removed related link %s <-> %s\n", res.Issue, res.RelatedIssue)
		return
	}
	sink.Dataf("no related link between %s and %s\n", res.Issue, res.RelatedIssue)
}
