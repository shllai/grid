package main

import (
	"errors"
	"strings"

	"grid/internal/linear"
	"grid/internal/planmachine"

	"github.com/spf13/cobra"
)

type planPolicyCLIReceipt struct {
	ProjectSlug string               `json:"project_slug"`
	ProjectName string               `json:"project_name,omitempty"`
	Policy      linear.ProjectPolicy `json:"policy"`
	Woke        []planWoke           `json:"woke,omitempty"`
	Unreadable  []string             `json:"unreadable,omitempty"`
}

func newPlanPolicyCmd() *cobra.Command {
	var flags planFlags
	var authority, mergeMode, defaultRepo, ownerHost, baseBranch, defaultMode string
	var reviewCap int
	var preview, dryRun bool

	cmd := &cobra.Command{
		Use:   "policy [<project-id-or-url>]",
		Short: "Inspect, preview, or update a Linear Project's ## Policy",
		Example: `  grid plan policy
  grid plan policy --authority deliver --preview
  grid plan policy --authority deliver --merge-mode merge-auto --review-cap 5
  grid plan policy --base-branch release/v0.2 --dry-run
  grid plan policy 573761b6c268 --default-repo "" --owner-host "" --base-branch ""`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			var patch linear.PolicyPatch
			mutating := false
			if cmd.Flags().Changed("authority") {
				patch.Authority = &authority
				mutating = true
			}
			if cmd.Flags().Changed("merge-mode") {
				patch.MergeMode = &mergeMode
				mutating = true
			}
			if cmd.Flags().Changed("review-cap") {
				patch.ReviewCap = &reviewCap
				mutating = true
			}
			if cmd.Flags().Changed("default-repo") {
				patch.DefaultRepo = &defaultRepo
				mutating = true
			}
			if cmd.Flags().Changed("owner-host") {
				patch.OwnerHost = &ownerHost
				mutating = true
			}
			if cmd.Flags().Changed("base-branch") {
				patch.BaseBranch = &baseBranch
				mutating = true
			}
			if cmd.Flags().Changed("default-mode") {
				patch.DefaultMode = &defaultMode
				mutating = true
			}

			isPreview := preview || dryRun
			if isPreview && !mutating {
				return finishPlanResult(sink, flags.asJSON, nil, usageError(errors.New("--preview/--dry-run requires at least one policy flag")))
			}
			if mutating {
				if err := patch.Validate(); err != nil {
					return finishPlanResult(sink, flags.asJSON, nil, usageError(err))
				}
			}

			client, slug, _, err := resolvePlanTargetWithClient(cmd, argRef, flags.server, flags.workspace, flags.account, true)
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}

			if isPreview {
				prev, err := client.PreviewPlanPolicy(cmd.Context(), slug, patch, flags.account)
				if err != nil {
					return finishPlanResult(sink, flags.asJSON, nil, err)
				}
				if flags.asJSON {
					return sink.Envelope(prev, nil)
				}
				renderPlanPolicyPreview(sink, prev)
				return nil
			}

			if !mutating {
				detail, err := client.GetPlan(cmd.Context(), slug, flags.account)
				if err != nil {
					return finishPlanResult(sink, flags.asJSON, nil, err)
				}
				rec := planPolicyCLIReceipt{
					ProjectSlug: detail.Project.SlugID,
					ProjectName: detail.Project.Name,
					Policy:      detail.Project.Policy,
				}
				if flags.asJSON {
					return sink.Envelope(rec, nil)
				}
				renderPlanPolicyRead(sink, rec)
				return nil
			}

			resp, err := client.UpdatePlanPolicy(cmd.Context(), slug, patch, flags.account)
			if err != nil {
				return finishPlanResult(sink, flags.asJSON, nil, err)
			}
			rec := planPolicyCLIReceipt{
				ProjectSlug: resp.ProjectSlug,
				Policy:      resp.Policy,
				Woke:        toPlanWokes(resp.Woke),
				Unreadable:  resp.Unreadable,
			}
			if flags.asJSON {
				return sink.Envelope(rec, nil)
			}
			renderPlanPolicyWrite(sink, rec)
			return nil
		},
	}
	flags.register(cmd)
	cmd.Flags().StringVar(&authority, "authority", "", "Set authority preset (explore|build|deliver)")
	cmd.Flags().StringVar(&mergeMode, "merge-mode", "", "Set merge_mode preset (cherry-pick-ladder|stacked-prs|merge-auto|integration-branch|plain)")
	cmd.Flags().IntVar(&reviewCap, "review-cap", 0, "Set review_cap (maximum open unreviewed PRs; >= 0)")
	cmd.Flags().StringVar(&defaultRepo, "default-repo", "", "Set default_repo label (empty string clears it)")
	cmd.Flags().StringVar(&ownerHost, "owner-host", "", "Set owner_host for single-owner tick fencing (empty string clears it)")
	cmd.Flags().StringVar(&baseBranch, "base-branch", "", "Set base_branch target for build worktrees and PRs (empty string clears it)")
	cmd.Flags().StringVar(&defaultMode, "default-mode", "", "Set default_mode for unlabeled issues (fab|code|agent|operator|human; empty string clears it)")
	cmd.Flags().BoolVar(&preview, "preview", false, "Preview policy impact (eligible deliver merges and forward-only base_branch PRs) without mutating Linear")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Alias for --preview")
	return cmd
}

func renderPlanPolicyPreview(sink outputSink, prev planmachine.PolicyPreviewResult) {
	sink.Dataf("Policy preview for %s (%s -> %s):\n",
		prev.ProjectSlug, prev.CurrentPolicy.Authority, prev.ProposedPolicy.Authority)
	if prev.AuthorityPreview.EnablingDeliver {
		sink.Dataf("  Eligible immediate merges (%d):\n", len(prev.AuthorityPreview.EligibleImmediateMerges))
		for _, m := range prev.AuthorityPreview.EligibleImmediateMerges {
			draftTag := ""
			if m.WouldReadyDraft {
				draftTag = " [would ready draft]"
			}
			sink.Dataf("    - %s PR #%d (%s) base=%s checks=%s%s\n",
				m.IssueKey, m.PRNumber, m.PRURL, m.BaseRefName, m.Checks, draftTag)
		}
		if len(prev.AuthorityPreview.IneligibleOpenPRs) > 0 {
			sink.Dataf("  Ineligible open PRs (%d):\n", len(prev.AuthorityPreview.IneligibleOpenPRs))
			for _, in := range prev.AuthorityPreview.IneligibleOpenPRs {
				sink.Dataf("    - %s PR #%d: %s\n", in.IssueKey, in.PRNumber, in.Reason)
			}
		}
		sink.Dataf("  Backlog unchanged: %d\n", prev.AuthorityPreview.BacklogUnchangedCount)
		sink.Dataf("  Note: %s\n", prev.AuthorityPreview.ReleaseAuthorizationNote)
	}
	if prev.BaseBranchPreview.Changing {
		sink.Dataf("  Base branch change: %q -> %q\n", prev.BaseBranchPreview.PreviousBase, prev.BaseBranchPreview.ProposedBase)
		sink.Dataf("  Note: %s\n", prev.BaseBranchPreview.ForwardOnlyNote)
		if len(prev.BaseBranchPreview.InFlightWorkersUnchanged) > 0 {
			sink.Dataf("  In-flight workers keeping snapshotted base (%d):\n", len(prev.BaseBranchPreview.InFlightWorkersUnchanged))
			for _, w := range prev.BaseBranchPreview.InFlightWorkersUnchanged {
				sink.Dataf("    - %s (dispatched_base=%s)\n", w.IssueKey, w.DispatchedBase)
			}
		}
		if len(prev.BaseBranchPreview.OldBaseOpenPRs) > 0 {
			sink.Dataf("  Open PRs on old base to flag (%d):\n", len(prev.BaseBranchPreview.OldBaseOpenPRs))
			for _, pr := range prev.BaseBranchPreview.OldBaseOpenPRs {
				sink.Dataf("    - %s PR #%d targets %s (proposed %s)\n", pr.IssueKey, pr.PRNumber, pr.PRBase, pr.ProposedBase)
			}
		}
	}
}

func renderPlanPolicyRead(sink outputSink, rec planPolicyCLIReceipt) {
	sink.Dataf("%s (%s)\n", rec.ProjectName, rec.ProjectSlug)
	sink.Dataf("  authority:    %s\n", rec.Policy.Authority)
	sink.Dataf("  merge_mode:   %s\n", rec.Policy.MergeMode)
	sink.Dataf("  review_cap:   %d\n", rec.Policy.ReviewCap)
	repo := rec.Policy.DefaultRepo
	if repo == "" {
		repo = "-"
	}
	sink.Dataf("  default_repo: %s\n", repo)
	owner := rec.Policy.OwnerHost
	if owner == "" {
		owner = "-"
	}
	sink.Dataf("  owner_host:   %s\n", owner)
	base := rec.Policy.BaseBranch
	if base == "" {
		base = "-"
	}
	sink.Dataf("  base_branch:  %s\n", base)
	defMode := string(rec.Policy.DefaultMode)
	if defMode == "" {
		defMode = "-"
	}
	sink.Dataf("  default_mode: %s\n", defMode)
}

func renderPlanPolicyWrite(sink outputSink, rec planPolicyCLIReceipt) {
	noun := "workspaces"
	if len(rec.Woke) == 1 {
		noun = "workspace"
	}
	sink.Dataf("✓ %s policy updated (authority=%s · merge_mode=%s · review_cap=%d",
		rec.ProjectSlug, rec.Policy.Authority, rec.Policy.MergeMode, rec.Policy.ReviewCap)
	if rec.Policy.DefaultMode != "" {
		sink.Dataf(" · default_mode=%s", rec.Policy.DefaultMode)
	}
	if rec.Policy.DefaultRepo != "" {
		sink.Dataf(" · default_repo=%s", rec.Policy.DefaultRepo)
	}
	if rec.Policy.OwnerHost != "" {
		sink.Dataf(" · owner_host=%s", rec.Policy.OwnerHost)
	}
	if rec.Policy.BaseBranch != "" {
		sink.Dataf(" · base_branch=%s", rec.Policy.BaseBranch)
	}
	sink.Dataf("; woke %d %s)\n", len(rec.Woke), noun)
	if len(rec.Unreadable) > 0 {
		sink.Notef("unreadable workspaces: %s\n", strings.Join(rec.Unreadable, ", "))
	}
}

var _ = errors.New
