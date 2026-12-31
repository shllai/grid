package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/linear"
	"grid/internal/planmachine"

	"github.com/spf13/cobra"
)

func newPlanIssueDuplicateCmd() *cobra.Command {
	return newPlanIssueConsolidateCmd("duplicate")
}

func newPlanIssueSupersedeCmd() *cobra.Command {
	return newPlanIssueConsolidateCmd("supersede")
}

func newPlanIssueConsolidateCmd(mode string) *cobra.Command {
	var reasonFlag, accountFlag string
	var noPreserveLinks, dryRun, asJSON bool

	use := "duplicate <source-key> <canonical-key>"
	short := "Mark source issue as duplicate of canonical issue, preserving source links"
	if mode == "supersede" {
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
	mode, rawSource, rawTarget, reasonFlag, accountFlag string,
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
		var (
			res  gridclient.PlanIssueConsolidateResponse
			lerr error
		)
		if mode == "duplicate" {
			res, lerr = client.DuplicatePlanIssue(ctx, "_", sourceKey, req, acct)
		} else {
			res, lerr = client.SupersedePlanIssue(ctx, "_", sourceKey, req, acct)
		}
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
	mode, sourceKey string,
	req gridclient.PlanIssueConsolidateRequest,
) (gridclient.PlanIssueConsolidateResponse, error) {
	accountKey, lClient, err := directClientForIssue(ctx, req.Account, sourceKey)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, err
	}
	sourceIss, err := lClient.GetIssue(ctx, sourceKey)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, err
	}
	targetIss, err := lClient.GetIssue(ctx, req.Target)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, err
	}

	schema, err := lClient.GetTeamSchema(ctx, sourceIss.TeamID)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, err
	}
	desiredState, desiredStateID, err := resolveConsolidateTargetState(schema, sourceIss.TeamKey, mode)
	if err != nil {
		return gridclient.PlanIssueConsolidateResponse{}, err
	}

	var warnings []string
	if len(sourceIss.Blocks) > 0 {
		warnings = append(warnings, fmt.Sprintf("%s currently blocks %s; blocks edges were preserved in comments and NOT rewired automatically",
			sourceIss.Identifier, strings.Join(sourceIss.Blocks, ", ")))
	}

	var preservedLinks []string
	if !req.NoPreserveLinks {
		preservedLinks = linear.PreservedConsolidationURLs(sourceIss, targetIss)
	}

	needTargetComment := !req.NoPreserveLinks && !hasConsolidateComment(targetIss.Comments, linear.ConsolidationTargetHeadingPrefix(mode, sourceIss.Identifier, sourceIss.URL), linear.ConsolidationTargetHeadingPrefix(mode, sourceIss.Identifier, ""))
	existingRelID := findConsolidateRelationID(mode, sourceIss, targetIss)
	needRelation := existingRelID == ""
	needSourceComment := !hasConsolidateComment(sourceIss.Comments, linear.ConsolidationSourceHeadingPrefix(mode, targetIss.Identifier, targetIss.URL), linear.ConsolidationSourceHeadingPrefix(mode, targetIss.Identifier, ""))
	needStateMove := sourceIss.StateID != desiredStateID && sourceIss.CanonicalState != desiredState

	targetCtx := directIssueTargetContext(ctx, lClient, accountKey, sourceIss)
	printTargetContext(sink, asJSON, targetCtx)

	planned := buildConsolidatePlan(mode, sourceIss, targetIss, desiredState, preservedLinks, needTargetComment, needRelation, needSourceComment, needStateMove)
	if req.DryRun {
		return gridclient.PlanIssueConsolidateResponse{
			DryRun:         true,
			Mode:           mode,
			Target:         targetCtx,
			Source:         sourceIss.Identifier,
			Canonical:      targetIss.Identifier,
			State:          desiredState,
			PreservedLinks: preservedLinks,
			Warnings:       warnings,
			Changed:        len(planned) > 0,
			PlannedActions: planned,
		}, nil
	}

	changed := false
	var targetCommentID, sourceCommentID string
	relID := existingRelID
	if relID == "existing" {
		relID = ""
	}

	if needTargetComment {
		cmBody := linear.FormatConsolidationTargetComment(
			mode, sourceIss.Identifier, sourceIss.URL, sourceIss.Title, req.Reason,
			preservedLinks, sourceIss.Blocks, sourceIss.BlockedBy, sourceIss.Related,
		)
		cm, cerr := lClient.CreateComment(ctx, targetIss.ID, cmBody)
		if cerr != nil {
			return gridclient.PlanIssueConsolidateResponse{}, cerr
		}
		targetCommentID = cm.ID
		changed = true
	}
	if needRelation {
		var rerr error
		if mode == "duplicate" {
			relID, rerr = lClient.CreateDuplicateRelation(ctx, sourceIss.ID, targetIss.ID)
		} else {
			relID, rerr = lClient.CreateRelatedRelation(ctx, sourceIss.ID, targetIss.ID)
		}
		if rerr != nil {
			return gridclient.PlanIssueConsolidateResponse{}, rerr
		}
		changed = true
	}
	if needSourceComment {
		cmBody := linear.FormatConsolidationSourceComment(mode, targetIss.Identifier, targetIss.URL, targetIss.Title, req.Reason)
		cm, cerr := lClient.CreateComment(ctx, sourceIss.ID, cmBody)
		if cerr != nil {
			return gridclient.PlanIssueConsolidateResponse{}, cerr
		}
		sourceCommentID = cm.ID
		changed = true
	}
	if needStateMove {
		if _, serr := lClient.UpdateIssueState(ctx, sourceIss.ID, desiredStateID); serr != nil {
			return gridclient.PlanIssueConsolidateResponse{}, serr
		}
		changed = true
	}

	return gridclient.PlanIssueConsolidateResponse{
		DryRun:          false,
		Mode:            mode,
		Target:          targetCtx,
		Source:          sourceIss.Identifier,
		Canonical:       targetIss.Identifier,
		State:           desiredState,
		RelationID:      relID,
		TargetCommentID: targetCommentID,
		SourceCommentID: sourceCommentID,
		PreservedLinks:  preservedLinks,
		Warnings:        warnings,
		Changed:         changed,
	}, nil
}

func resolveConsolidateTargetState(schema linear.TeamSchema, teamKey, mode string) (string, string, error) {
	if mode == "duplicate" {
		if id, ok := schema.FindStateID(linear.StateDuplicate); ok {
			return linear.StateDuplicate, id, nil
		}
	}
	if id, ok := schema.FindStateID(linear.StateCanceled); ok {
		return linear.StateCanceled, id, nil
	}
	return "", "", &planmachine.MissingStateError{TeamKey: cmp.Or(schema.TeamKey, teamKey), State: linear.StateCanceled}
}

func hasConsolidateComment(comments []linear.Comment, prefixURL, prefixBare string) bool {
	if _, ok := linear.HasCommentPrefix(comments, prefixURL); ok {
		return true
	}
	_, ok := linear.HasCommentPrefix(comments, prefixBare)
	return ok
}

func findConsolidateRelationID(mode string, src, dst linear.Issue) string {
	if mode == "duplicate" {
		for _, rel := range src.DuplicateRelationIDs {
			if rel.TargetID == dst.ID || strings.EqualFold(rel.TargetKey, dst.Identifier) {
				return rel.ID
			}
		}
		return ""
	}
	for _, rel := range src.RelatedRelationIDs {
		if rel.TargetID == dst.ID || strings.EqualFold(rel.TargetKey, dst.Identifier) {
			return rel.ID
		}
	}
	if slices.Contains(src.Related, dst.Identifier) {
		return "existing"
	}
	return ""
}

func buildConsolidatePlan(
	mode string,
	src, dst linear.Issue,
	desiredState string,
	preservedLinks []string,
	needTargetComment, needRelation, needSourceComment, needStateMove bool,
) []string {
	var planned []string
	if needTargetComment {
		planned = append(planned, fmt.Sprintf("post link-preserving consolidation comment on %s (%d preserved link(s))", dst.Identifier, len(preservedLinks)))
	}
	if needRelation {
		relName := "duplicate"
		if mode == "supersede" {
			relName = "related"
		}
		planned = append(planned, fmt.Sprintf("create %s relation %s -> %s", relName, src.Identifier, dst.Identifier))
	}
	if needSourceComment {
		planned = append(planned, fmt.Sprintf("post audit comment on %s", src.Identifier))
	}
	if needStateMove {
		planned = append(planned, fmt.Sprintf("transition %s from %s to %s", src.Identifier, cmp.Or(src.StateName, src.CanonicalState), desiredState))
	}
	return planned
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
	if res.Mode == "supersede" {
		sink.Dataf("superseded %s with %s (state=%s, preserved_links=%d)\n", res.Source, res.Canonical, res.State, len(res.PreservedLinks))
		return
	}
	sink.Dataf("marked %s as duplicate of %s (state=%s, preserved_links=%d)\n", res.Source, res.Canonical, res.State, len(res.PreservedLinks))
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
	issA, err := lClient.GetIssue(ctx, keyA)
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, err
	}
	issB, err := lClient.GetIssue(ctx, req.Target)
	if err != nil {
		return gridclient.PlanIssueRelateResponse{}, err
	}

	targetCtx := directIssueTargetContext(ctx, lClient, accountKey, issA)
	printTargetContext(sink, asJSON, targetCtx)

	if add {
		var existingID string
		for _, rel := range issA.RelatedRelationIDs {
			if rel.TargetID == issB.ID || strings.EqualFold(rel.TargetKey, issB.Identifier) {
				existingID = rel.ID
				break
			}
		}
		if existingID != "" || slices.Contains(issA.Related, issB.Identifier) || slices.Contains(issB.Related, issA.Identifier) {
			return gridclient.PlanIssueRelateResponse{
				DryRun:       req.DryRun,
				Target:       targetCtx,
				Issue:        issA.Identifier,
				RelatedIssue: issB.Identifier,
				RelationID:   existingID,
				Changed:      false,
			}, nil
		}
		if req.DryRun {
			return gridclient.PlanIssueRelateResponse{
				DryRun:         true,
				Target:         targetCtx,
				Issue:          issA.Identifier,
				RelatedIssue:   issB.Identifier,
				Changed:        true,
				PlannedActions: []string{fmt.Sprintf("create related link %s <-> %s", issA.Identifier, issB.Identifier)},
			}, nil
		}
		relID, rerr := lClient.CreateRelatedRelation(ctx, issA.ID, issB.ID)
		if rerr != nil {
			return gridclient.PlanIssueRelateResponse{}, rerr
		}
		return gridclient.PlanIssueRelateResponse{
			DryRun:       false,
			Target:       targetCtx,
			Issue:        issA.Identifier,
			RelatedIssue: issB.Identifier,
			RelationID:   relID,
			Changed:      true,
		}, nil
	}

	seen := map[string]bool{}
	var relIDs []string
	collect := func(refs []linear.RelationRef, other linear.Issue) {
		for _, rel := range refs {
			if rel.ID == "" || seen[rel.ID] {
				continue
			}
			if rel.TargetID == other.ID || strings.EqualFold(rel.TargetKey, other.Identifier) {
				seen[rel.ID] = true
				relIDs = append(relIDs, rel.ID)
			}
		}
	}
	collect(issA.RelatedRelationIDs, issB)
	collect(issB.RelatedRelationIDs, issA)

	if len(relIDs) == 0 {
		return gridclient.PlanIssueRelateResponse{
			DryRun:       req.DryRun,
			Target:       targetCtx,
			Issue:        issA.Identifier,
			RelatedIssue: issB.Identifier,
			Removed:      false,
			Changed:      false,
		}, nil
	}
	if req.DryRun {
		return gridclient.PlanIssueRelateResponse{
			DryRun:         true,
			Target:         targetCtx,
			Issue:          issA.Identifier,
			RelatedIssue:   issB.Identifier,
			RemovedIDs:     relIDs,
			Removed:        true,
			Changed:        true,
			PlannedActions: []string{fmt.Sprintf("delete related link(s) %s <-> %s (%s)", issA.Identifier, issB.Identifier, strings.Join(relIDs, ", "))},
		}, nil
	}
	for _, id := range relIDs {
		if derr := lClient.DeleteRelation(ctx, id); derr != nil {
			return gridclient.PlanIssueRelateResponse{}, derr
		}
	}
	return gridclient.PlanIssueRelateResponse{
		DryRun:       false,
		Target:       targetCtx,
		Issue:        issA.Identifier,
		RelatedIssue: issB.Identifier,
		RemovedIDs:   relIDs,
		Removed:      true,
		Changed:      true,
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
