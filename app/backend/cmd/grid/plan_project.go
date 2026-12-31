package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/linear"

	"github.com/spf13/cobra"
)

func printTargetContext(sink outputSink, asJSON bool, target linear.TargetContext) {
	if asJSON {
		return
	}
	sink.Notef("%s\n", linear.FormatTargetLine(target))
}

func directTargetAccountInfo(accountKey string) linear.TargetAccountInfo {
	if accountKey == "" || accountKey == linear.LegacyOAuthAccountSlug || accountKey == linear.LegacyKeyAccountSlug {
		return linear.TargetAccountInfo{Account: accountKey}
	}
	var orgName string
	if store, err := planAccountStore(); err == nil {
		if acc, aerr := store.ResolveAccount(accountKey); aerr == nil {
			orgName = acc.Metadata.OrgName
		}
	}
	return linear.TargetAccountInfo{Account: accountKey, OrgName: orgName}
}

func wrapPlanningDirectErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, linear.ErrAmbiguousAccount) || errors.Is(err, linear.ErrPlanningInvalidInput) {
		return usageError(err)
	}
	return err
}

func directClientForIssue(ctx context.Context, accountFlag, issueKey string) (string, linear.RouterClient, error) {
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return "", nil, err
	}
	router, err := planAccountRouter()
	if err != nil {
		return "", nil, err
	}
	accountKey, client, err := router.ResolveIssueClient(ctx, acct, issueKey)
	if err != nil {
		return "", nil, wrapPlanningDirectErr(err)
	}
	return accountKey, client, nil
}

func newPlanProjectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Create and manage Linear Projects for Plan Machine",
	}
	cmd.AddCommand(newPlanProjectCreateCmd())
	return cmd
}

type planProjectCreateFlags struct {
	name        string
	team        string
	desc        string
	content     string
	status      string
	authority   string
	mergeMode   string
	reviewCap   int
	defaultRepo string
	baseBranch  string
	noLink      bool
	account     string
	dryRun      bool
	asJSON      bool
}

func newPlanProjectCreateCmd() *cobra.Command {
	var f planProjectCreateFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new Linear Project (strictly separate from workspace binding and dispatch)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			sink := newSink(cmd)
			res, printedTarget, err := runPlanProjectCreate(cmd, sink, &f)
			if err != nil {
				return finishPlanResult(sink, f.asJSON, nil, err)
			}
			if f.asJSON {
				return sink.Envelope(res, nil)
			}
			if !printedTarget {
				printTargetContext(sink, f.asJSON, res.Target)
			}
			renderPlanProjectCreate(sink, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&f.name, "name", "", "Project name (required)")
	cmd.Flags().StringVar(&f.team, "team", "", "Linear team key or ID (auto-selected when only one team exists)")
	cmd.Flags().StringVar(&f.desc, "desc", "", "Short project description (or '-' for stdin)")
	cmd.Flags().StringVar(&f.content, "content", "", "Project Overview Markdown content (or '-' for stdin)")
	cmd.Flags().StringVar(&f.status, "status", "", "Initial project status (backlog|planned|started|paused|completed|canceled)")
	cmd.Flags().StringVar(&f.authority, "authority", "", "Set ## Policy authority (explore|build|deliver)")
	cmd.Flags().StringVar(&f.mergeMode, "merge-mode", "", "Set ## Policy merge_mode (cherry-pick-ladder|stacked-prs|merge-auto|integration-branch|plain)")
	cmd.Flags().IntVar(&f.reviewCap, "review-cap", 0, "Set ## Policy review_cap (>= 0)")
	cmd.Flags().StringVar(&f.defaultRepo, "default-repo", "", "Set ## Policy default_repo")
	cmd.Flags().StringVar(&f.baseBranch, "base-branch", "", "Set ## Policy base_branch")
	cmd.Flags().BoolVar(&f.noLink, "no-link", false, "Do not attach the workspace `plan` project label")
	cmd.Flags().StringVar(&f.account, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "Preview target and planned actions without mutating Linear")
	cmd.Flags().BoolVar(&f.asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func validateAndBuildProjectCreateReq(cmd *cobra.Command, f *planProjectCreateFlags) (gridclient.PlanProjectCreateRequest, error) {
	name := strings.TrimSpace(f.name)
	if name == "" {
		return gridclient.PlanProjectCreateRequest{}, usageError(errors.New("--name is required"))
	}
	if f.desc == "-" && f.content == "-" {
		return gridclient.PlanProjectCreateRequest{}, usageError(errors.New("cannot read both --desc - and --content - from stdin"))
	}
	acct, err := validateAccountFlag(f.account)
	if err != nil {
		return gridclient.PlanProjectCreateRequest{}, err
	}
	if st := strings.TrimSpace(f.status); st != "" {
		if _, err := linear.ParseProjectStatusType(st); err != nil {
			return gridclient.PlanProjectCreateRequest{}, usageError(err)
		}
	}

	var reviewCapPtr *int
	if cmd.Flags().Changed("review-cap") {
		rc := f.reviewCap
		reviewCapPtr = &rc
	}
	descText, err := readTextOrStdin(cmd, f.desc)
	if err != nil {
		return gridclient.PlanProjectCreateRequest{}, err
	}
	contentText, err := readTextOrStdin(cmd, f.content)
	if err != nil {
		return gridclient.PlanProjectCreateRequest{}, err
	}

	req := gridclient.PlanProjectCreateRequest{
		Name:        name,
		Team:        strings.TrimSpace(f.team),
		Description: descText,
		Content:     contentText,
		Status:      strings.TrimSpace(f.status),
		Authority:   strings.TrimSpace(f.authority),
		MergeMode:   strings.TrimSpace(f.mergeMode),
		ReviewCap:   reviewCapPtr,
		DefaultRepo: strings.TrimSpace(f.defaultRepo),
		BaseBranch:  strings.TrimSpace(f.baseBranch),
		NoLink:      f.noLink,
		Account:     acct,
		DryRun:      f.dryRun,
	}
	if err := validateProjectCreatePolicyFlags(cmd, f); err != nil {
		return gridclient.PlanProjectCreateRequest{}, err
	}
	return req, nil
}

func validateProjectCreatePolicyFlags(cmd *cobra.Command, f *planProjectCreateFlags) error {
	var patch linear.PolicyPatch
	hasPolicy := false
	if cmd.Flags().Changed("authority") {
		patch.Authority = &f.authority
		hasPolicy = true
	}
	if cmd.Flags().Changed("merge-mode") {
		patch.MergeMode = &f.mergeMode
		hasPolicy = true
	}
	if cmd.Flags().Changed("review-cap") {
		rc := f.reviewCap
		patch.ReviewCap = &rc
		hasPolicy = true
	}
	if cmd.Flags().Changed("default-repo") {
		patch.DefaultRepo = &f.defaultRepo
		hasPolicy = true
	}
	if cmd.Flags().Changed("base-branch") {
		patch.BaseBranch = &f.baseBranch
		hasPolicy = true
	}
	if hasPolicy {
		if err := patch.Validate(); err != nil {
			return usageError(err)
		}
	}
	return nil
}

func runPlanProjectCreate(cmd *cobra.Command, sink outputSink, f *planProjectCreateFlags) (gridclient.PlanProjectCreateResponse, bool, error) {
	req, err := validateAndBuildProjectCreateReq(cmd, f)
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, false, err
	}
	ctx := cmdContext(cmd)
	client, cerr := resolveGridClient(cmd)
	if cerr == nil {
		res, lerr := client.CreatePlanProject(ctx, req, req.Account)
		if lerr == nil {
			return res, false, nil
		}
		if !canFallbackPlanLinkDirect(cmd, lerr) {
			return gridclient.PlanProjectCreateResponse{}, false, lerr
		}
	} else if !canFallbackPlanLinkDirect(cmd, cerr) {
		return gridclient.PlanProjectCreateResponse{}, false, cerr
	}
	res, err := runPlanProjectCreateDirect(ctx, sink, f.asJSON, req)
	return res, true, err
}

func runPlanProjectCreateDirect(ctx context.Context, sink outputSink, asJSON bool, req gridclient.PlanProjectCreateRequest) (gridclient.PlanProjectCreateResponse, error) {
	accountKey, lClient, err := resolveSinglePlanAccountClient(req.Account)
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, wrapPlanningDirectErr(err)
	}
	res, err := linear.PlanProjectCreate(ctx, lClient, linear.ProjectCreateWorkflowInput{
		Name:        req.Name,
		Team:        req.Team,
		Description: req.Description,
		Content:     req.Content,
		Status:      req.Status,
		Authority:   req.Authority,
		MergeMode:   req.MergeMode,
		ReviewCap:   req.ReviewCap,
		DefaultRepo: req.DefaultRepo,
		BaseBranch:  req.BaseBranch,
		NoLink:      req.NoLink,
		DryRun:      req.DryRun,
		Account:     directTargetAccountInfo(accountKey),
		OnTarget: func(t linear.TargetContext) {
			printTargetContext(sink, asJSON, t)
		},
	})
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, wrapPlanningDirectErr(err)
	}
	return gridclient.PlanProjectCreateResponse{
		DryRun:         res.DryRun,
		Target:         res.Target,
		Project:        res.Project,
		Linked:         res.Linked,
		PlannedActions: res.PlannedActions,
		Warnings:       res.Warnings,
	}, nil
}

func renderPlanProjectCreate(sink outputSink, res gridclient.PlanProjectCreateResponse) {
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
	if res.Project == nil {
		return
	}
	linkNote := "unlinked"
	if res.Linked {
		linkNote = fmt.Sprintf("label=%s", linear.PlanProjectLabel)
	}
	sink.Dataf("created project %s (%s) [%s] — %s\n", res.Project.SlugID, res.Project.Name, linkNote, cmp.Or(res.Project.URL, res.Project.ID))
}
