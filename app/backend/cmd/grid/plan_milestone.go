package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"grid/internal/gridclient"
	"grid/internal/linear"

	"github.com/spf13/cobra"
)

func newPlanMilestoneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "milestone",
		Short: "List, create, and assign native Linear Project Milestones",
	}
	cmd.AddCommand(newPlanMilestoneListCmd())
	cmd.AddCommand(newPlanMilestoneCreateCmd())
	cmd.AddCommand(newPlanMilestoneAssignCmd())
	return cmd
}

func resolveMilestoneProjectRef(cmd *cobra.Command, argRef, serverFlag, workspaceFlag, accountFlag string) (*gridclient.Client, string, error) {
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return nil, "", err
	}
	if parsed := linear.ParseProjectRef(argRef); parsed.SlugID != "" {
		client, cerr := resolveGridClient(cmd)
		if cerr != nil {
			return nil, linear.FormatBindingRef(parsed.OrgSlug, parsed.SlugID), cerr
		}
		return client, linear.FormatBindingRef(parsed.OrgSlug, parsed.SlugID), nil
	}
	if strings.TrimSpace(argRef) != "" {
		return nil, "", usageError(errors.New("project id or URL must not be empty"))
	}
	client, slug, _, err := resolvePlanTargetWithClient(cmd, "", serverFlag, workspaceFlag, acct, true)
	return client, slug, err
}

// --- grid plan milestone list ---

func newPlanMilestoneListCmd() *cobra.Command {
	var serverFlag, workspaceFlag, accountFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list [<project-id-or-url>]",
		Short: "List native Linear Project Milestones for a plan",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			res, err := runPlanMilestoneList(cmd, argRef, serverFlag, workspaceFlag, accountFlag)
			if err != nil {
				return finishPlanResult(sink, asJSON, nil, err)
			}
			if asJSON {
				return sink.Envelope(res, nil)
			}
			renderPlanMilestoneList(sink, res)
			return nil
		},
	}
	cmd.Flags().StringVarP(&serverFlag, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&workspaceFlag, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&accountFlag, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runPlanMilestoneList(cmd *cobra.Command, argRef, serverFlag, workspaceFlag, accountFlag string) (gridclient.PlanMilestonesListResponse, error) {
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return gridclient.PlanMilestonesListResponse{}, err
	}
	ctx := cmdContext(cmd)
	client, slug, cerr := resolveMilestoneProjectRef(cmd, argRef, serverFlag, workspaceFlag, acct)
	if cerr == nil {
		res, lerr := client.ListPlanMilestones(ctx, slug, acct)
		if lerr == nil {
			return res, nil
		}
		if argRef == "" || !canFallbackPlanLinkDirect(cmd, lerr) {
			return gridclient.PlanMilestonesListResponse{}, lerr
		}
	} else if argRef == "" || !canFallbackPlanLinkDirect(cmd, cerr) {
		return gridclient.PlanMilestonesListResponse{}, cerr
	}

	accountKey, ref, lClient, err := planClientForProject(ctx, acct, argRef)
	if err != nil {
		return gridclient.PlanMilestonesListResponse{}, wrapPlanningDirectErr(err)
	}
	proj, milestones, err := lClient.ListProjectMilestones(ctx, ref.SlugID)
	if err != nil {
		return gridclient.PlanMilestonesListResponse{}, err
	}
	if milestones == nil {
		milestones = []linear.ProjectMilestone{}
	}
	return gridclient.PlanMilestonesListResponse{
		Target:      directProjectTargetContext(ctx, lClient, accountKey, proj),
		ProjectSlug: proj.SlugID,
		ProjectName: proj.Name,
		Milestones:  milestones,
	}, nil
}

func renderPlanMilestoneList(sink outputSink, res gridclient.PlanMilestonesListResponse) {
	if len(res.Milestones) == 0 {
		sink.Dataf("no milestones on %s (%s)\n", res.ProjectName, res.ProjectSlug)
		return
	}
	tw := tabwriter.NewWriter(sink.data, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tTARGET_DATE\tSORT_ORDER\tDESCRIPTION")
	for _, m := range res.Milestones {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%g\t%s\n",
			m.ID, m.Name, optionalColumn(m.TargetDate), m.SortOrder, optionalColumn(m.Description))
	}
	_ = tw.Flush()
}

// --- grid plan milestone create ---

type planMilestoneCreateFlags struct {
	name       string
	desc       string
	targetDate string
	sortOrder  float64
	server     string
	workspace  string
	account    string
	dryRun     bool
	asJSON     bool
}

func newPlanMilestoneCreateCmd() *cobra.Command {
	var f planMilestoneCreateFlags
	cmd := &cobra.Command{
		Use:   "create [<project-id-or-url>]",
		Short: "Create a native Linear Project Milestone (idempotent by name)",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			argRef := ""
			if len(args) == 1 {
				argRef = args[0]
			}
			res, printedTarget, err := runPlanMilestoneCreate(cmd, sink, argRef, &f)
			if err != nil {
				return finishPlanResult(sink, f.asJSON, nil, err)
			}
			if f.asJSON {
				return sink.Envelope(res, nil)
			}
			if !printedTarget {
				printTargetContext(sink, f.asJSON, res.Target)
			}
			renderPlanMilestoneCreate(sink, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&f.name, "name", "", "Milestone name (required)")
	cmd.Flags().StringVar(&f.desc, "desc", "", "Milestone description (or '-' for stdin)")
	cmd.Flags().StringVar(&f.targetDate, "target-date", "", "Target date (YYYY-MM-DD)")
	cmd.Flags().Float64Var(&f.sortOrder, "sort-order", 0, "Sort order float")
	cmd.Flags().StringVarP(&f.server, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&f.workspace, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&f.account, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "Preview target and planned actions without mutating Linear")
	cmd.Flags().BoolVar(&f.asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func runPlanMilestoneCreate(cmd *cobra.Command, sink outputSink, argRef string, f *planMilestoneCreateFlags) (gridclient.PlanMilestoneCreateResponse, bool, error) {
	name := strings.TrimSpace(f.name)
	if name == "" {
		return gridclient.PlanMilestoneCreateResponse{}, false, usageError(errors.New("--name is required"))
	}
	td := strings.TrimSpace(f.targetDate)
	if td != "" {
		if _, err := time.Parse("2006-01-02", td); err != nil {
			return gridclient.PlanMilestoneCreateResponse{}, false, usageError(fmt.Errorf("invalid --target-date %q (expected YYYY-MM-DD)", td))
		}
	}
	acct, err := validateAccountFlag(f.account)
	if err != nil {
		return gridclient.PlanMilestoneCreateResponse{}, false, err
	}
	descText, err := readTextOrStdin(cmd, f.desc)
	if err != nil {
		return gridclient.PlanMilestoneCreateResponse{}, false, err
	}

	var sortOrderPtr *float64
	if cmd.Flags().Changed("sort-order") {
		so := f.sortOrder
		sortOrderPtr = &so
	}

	req := gridclient.PlanMilestoneCreateRequest{
		Name:        name,
		Description: descText,
		TargetDate:  td,
		SortOrder:   sortOrderPtr,
		Account:     acct,
		DryRun:      f.dryRun,
	}

	ctx := cmdContext(cmd)
	client, slug, cerr := resolveMilestoneProjectRef(cmd, argRef, f.server, f.workspace, acct)
	if cerr == nil {
		res, lerr := client.CreatePlanMilestone(ctx, slug, req, acct)
		if lerr == nil {
			return res, false, nil
		}
		if argRef == "" || !canFallbackPlanLinkDirect(cmd, lerr) {
			return gridclient.PlanMilestoneCreateResponse{}, false, lerr
		}
	} else if argRef == "" || !canFallbackPlanLinkDirect(cmd, cerr) {
		return gridclient.PlanMilestoneCreateResponse{}, false, cerr
	}

	res, err := runPlanMilestoneCreateDirect(ctx, sink, f.asJSON, argRef, req)
	return res, true, err
}

func runPlanMilestoneCreateDirect(ctx context.Context, sink outputSink, asJSON bool, argRef string, req gridclient.PlanMilestoneCreateRequest) (gridclient.PlanMilestoneCreateResponse, error) {
	accountKey, ref, lClient, err := planClientForProject(ctx, req.Account, argRef)
	if err != nil {
		return gridclient.PlanMilestoneCreateResponse{}, wrapPlanningDirectErr(err)
	}
	proj, existing, err := lClient.ListProjectMilestones(ctx, ref.SlugID)
	if err != nil {
		return gridclient.PlanMilestoneCreateResponse{}, err
	}
	target := directProjectTargetContext(ctx, lClient, accountKey, proj)
	printTargetContext(sink, asJSON, target)

	for _, m := range existing {
		if strings.EqualFold(strings.TrimSpace(m.Name), req.Name) {
			return gridclient.PlanMilestoneCreateResponse{
				DryRun:    req.DryRun,
				Target:    target,
				Created:   false,
				Milestone: m,
			}, nil
		}
	}

	if req.DryRun {
		preview := linear.ProjectMilestone{
			Name:        req.Name,
			Description: strings.TrimSpace(req.Description),
			TargetDate:  req.TargetDate,
		}
		if req.SortOrder != nil {
			preview.SortOrder = *req.SortOrder
		}
		return gridclient.PlanMilestoneCreateResponse{
			DryRun:         true,
			Target:         target,
			Created:        true,
			Milestone:      preview,
			PlannedActions: []string{fmt.Sprintf("create milestone %q on project %s (%s)", req.Name, proj.Name, proj.SlugID)},
		}, nil
	}

	ms, err := lClient.CreateProjectMilestone(ctx, linear.CreateProjectMilestoneInput{
		ProjectID:   proj.ID,
		Name:        req.Name,
		Description: req.Description,
		TargetDate:  req.TargetDate,
		SortOrder:   req.SortOrder,
	})
	if err != nil {
		return gridclient.PlanMilestoneCreateResponse{}, err
	}
	return gridclient.PlanMilestoneCreateResponse{
		DryRun:    false,
		Target:    target,
		Created:   true,
		Milestone: ms,
	}, nil
}

func renderPlanMilestoneCreate(sink outputSink, res gridclient.PlanMilestoneCreateResponse) {
	if res.DryRun {
		if !res.Created {
			sink.Dataf("dry-run: milestone %q (%s) already exists\n", res.Milestone.Name, res.Milestone.ID)
			return
		}
		sink.Dataf("dry-run: no Linear changes made\n")
		for _, a := range res.PlannedActions {
			sink.Dataf("  - %s\n", a)
		}
		return
	}
	if res.Created {
		sink.Dataf("created milestone %q (%s) on %s\n", res.Milestone.Name, res.Milestone.ID, res.Target.ProjectSlug)
		return
	}
	sink.Dataf("milestone %q (%s) already exists on %s\n", res.Milestone.Name, res.Milestone.ID, res.Target.ProjectSlug)
}

// --- grid plan milestone assign ---

type planMilestoneAssignFlags struct {
	milestone string
	clear     bool
	project   string
	server    string
	workspace string
	account   string
	dryRun    bool
	asJSON    bool
}

func newPlanMilestoneAssignCmd() *cobra.Command {
	var f planMilestoneAssignFlags
	cmd := &cobra.Command{
		Use:   "assign <issue-key>...",
		Short: "Assign or clear a native Linear Project Milestone on one or more issues",
		Args:  usageArgs(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			sink := newSink(cmd)
			res, printedTarget, err := runPlanMilestoneAssign(cmd, sink, args, &f)
			if err != nil {
				return finishPlanResult(sink, f.asJSON, nil, err)
			}
			if f.asJSON {
				return sink.Envelope(res, nil)
			}
			if !printedTarget {
				printTargetContext(sink, f.asJSON, res.Target)
			}
			renderPlanMilestoneAssign(sink, res)
			return nil
		},
	}
	cmd.Flags().StringVar(&f.milestone, "milestone", "", "Milestone name or ID (mutually exclusive with --clear)")
	cmd.Flags().BoolVar(&f.clear, "clear", false, "Clear milestone assignment from the given issues")
	cmd.Flags().StringVar(&f.project, "project", "", "Project ID, slug, or URL (default: inferred from issues)")
	cmd.Flags().StringVarP(&f.server, "server", "L", "", "Target tmux workspace server or Grid workspace for default bound plan")
	cmd.Flags().StringVar(&f.workspace, "workspace", "", "Target Grid workspace (slug or ws_id)")
	cmd.Flags().StringVar(&f.account, "account", "", "Target connected Linear org slug")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "Preview target and planned actions without mutating Linear")
	cmd.Flags().BoolVar(&f.asJSON, "json", false, "Emit JSON envelope")
	return cmd
}

func validateAssignArgsAndFlags(args []string, f *planMilestoneAssignFlags) (keys []string, msQuery, account string, err error) {
	seen := map[string]bool{}
	for _, raw := range args {
		k, kerr := planIssueKey(raw)
		if kerr != nil {
			return nil, "", "", kerr
		}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	msQuery = strings.TrimSpace(f.milestone)
	if (msQuery == "" && !f.clear) || (msQuery != "" && f.clear) {
		return nil, "", "", usageError(errors.New("specify exactly one of --milestone or --clear"))
	}
	acct, err := validateAccountFlag(f.account)
	if err != nil {
		return nil, "", "", err
	}
	if strings.TrimSpace(f.project) != "" {
		if parsed := linear.ParseProjectRef(f.project); parsed.SlugID == "" {
			return nil, "", "", usageError(errors.New("invalid --project reference"))
		}
	}
	return keys, msQuery, acct, nil
}

func runPlanMilestoneAssign(cmd *cobra.Command, sink outputSink, args []string, f *planMilestoneAssignFlags) (gridclient.PlanMilestoneAssignResponse, bool, error) {
	keys, msQuery, acct, err := validateAssignArgsAndFlags(args, f)
	if err != nil {
		return gridclient.PlanMilestoneAssignResponse{}, false, err
	}

	req := gridclient.PlanMilestoneAssignRequest{
		Issues:    keys,
		Milestone: msQuery,
		Clear:     f.clear,
		Account:   acct,
		DryRun:    f.dryRun,
	}

	hasWorkspaceFlag := strings.TrimSpace(f.server) != "" || strings.TrimSpace(f.workspace) != ""
	ctx := cmdContext(cmd)

	var (
		client  *gridclient.Client
		slug    string
		initErr error
	)
	if strings.TrimSpace(f.project) != "" {
		parsed := linear.ParseProjectRef(f.project)
		slug = linear.FormatBindingRef(parsed.OrgSlug, parsed.SlugID)
		client, initErr = resolveGridClient(cmd)
	} else if hasWorkspaceFlag {
		client, slug, _, initErr = resolvePlanTargetWithClient(cmd, "", f.server, f.workspace, acct, true)
	} else {
		slug = "_"
		client, initErr = resolveGridClient(cmd)
	}

	if initErr == nil {
		res, lerr := client.AssignPlanMilestone(ctx, slug, req, acct)
		if lerr == nil {
			return res, false, nil
		}
		if hasWorkspaceFlag || !canFallbackPlanLinkDirect(cmd, lerr) {
			return gridclient.PlanMilestoneAssignResponse{}, false, lerr
		}
	} else if hasWorkspaceFlag || !canFallbackPlanLinkDirect(cmd, initErr) {
		return gridclient.PlanMilestoneAssignResponse{}, false, initErr
	}

	res, err := runPlanMilestoneAssignDirect(ctx, sink, f.asJSON, f.project, req)
	return res, true, err
}

func runPlanMilestoneAssignDirect(ctx context.Context, sink outputSink, asJSON bool, projectArg string, req gridclient.PlanMilestoneAssignRequest) (gridclient.PlanMilestoneAssignResponse, error) {
	var (
		accountKey string
		lClient    linear.RouterClient
		err        error
	)
	if strings.TrimSpace(projectArg) != "" {
		accountKey, _, lClient, err = planClientForProject(ctx, req.Account, projectArg)
	} else {
		accountKey, lClient, err = directClientForIssue(ctx, req.Account, req.Issues[0])
	}
	if err != nil {
		return gridclient.PlanMilestoneAssignResponse{}, wrapPlanningDirectErr(err)
	}

	issues := make([]linear.Issue, 0, len(req.Issues))
	for _, k := range req.Issues {
		iss, gerr := lClient.GetIssue(ctx, k)
		if gerr != nil {
			return gridclient.PlanMilestoneAssignResponse{}, gerr
		}
		issues = append(issues, iss)
	}

	projectRef := strings.TrimSpace(projectArg)
	if projectRef == "" {
		inferred, ierr := inferSharedProjectRef(issues)
		if ierr != nil {
			return gridclient.PlanMilestoneAssignResponse{}, ierr
		}
		projectRef = inferred
	}

	proj, milestones, err := lClient.ListProjectMilestones(ctx, projectRef)
	if err != nil {
		return gridclient.PlanMilestoneAssignResponse{}, err
	}
	if strings.TrimSpace(projectArg) != "" {
		for _, iss := range issues {
			if (iss.ProjectID == "" && iss.ProjectSlug == "") || (iss.ProjectID != proj.ID && iss.ProjectSlug != proj.SlugID) {
				return gridclient.PlanMilestoneAssignResponse{}, fmt.Errorf("issue %s is not in project %s", iss.Identifier, proj.SlugID)
			}
		}
	}

	var resolvedMS *linear.ProjectMilestone
	if !req.Clear {
		for i := range milestones {
			if milestones[i].ID == req.Milestone || strings.EqualFold(milestones[i].Name, req.Milestone) {
				cp := milestones[i]
				resolvedMS = &cp
				break
			}
		}
		if resolvedMS == nil {
			return gridclient.PlanMilestoneAssignResponse{}, fmt.Errorf("milestone %q not found on project %s", req.Milestone, proj.SlugID)
		}
	}

	target := directProjectTargetContext(ctx, lClient, accountKey, proj)
	if target.TeamKey == "" && len(issues) > 0 {
		target.TeamKey = issues[0].TeamKey
		target.TeamName = issues[0].TeamName
	}
	printTargetContext(sink, asJSON, target)

	updated := []string{}
	skipped := []string{}
	var toMutate []linear.Issue
	var planned []string
	for _, iss := range issues {
		if req.Clear {
			if iss.MilestoneID == "" {
				skipped = append(skipped, iss.Identifier)
				continue
			}
			toMutate = append(toMutate, iss)
			updated = append(updated, iss.Identifier)
			planned = append(planned, fmt.Sprintf("clear milestone from %s", iss.Identifier))
			continue
		}
		if iss.MilestoneID == resolvedMS.ID {
			skipped = append(skipped, iss.Identifier)
			continue
		}
		toMutate = append(toMutate, iss)
		updated = append(updated, iss.Identifier)
		planned = append(planned, fmt.Sprintf("assign %s -> milestone %s (%s)", iss.Identifier, resolvedMS.Name, resolvedMS.ID))
	}

	if req.DryRun {
		return gridclient.PlanMilestoneAssignResponse{
			DryRun:         true,
			Target:         target,
			Milestone:      resolvedMS,
			Cleared:        req.Clear,
			Updated:        updated,
			Skipped:        skipped,
			Changed:        len(toMutate) > 0,
			PlannedActions: planned,
		}, nil
	}

	var msIDPtr *string
	if resolvedMS != nil {
		msIDPtr = &resolvedMS.ID
	}
	for _, iss := range toMutate {
		if _, uerr := lClient.UpdateIssueMilestone(ctx, iss.ID, msIDPtr); uerr != nil {
			return gridclient.PlanMilestoneAssignResponse{}, uerr
		}
	}

	return gridclient.PlanMilestoneAssignResponse{
		DryRun:    false,
		Target:    target,
		Milestone: resolvedMS,
		Cleared:   req.Clear,
		Updated:   updated,
		Skipped:   skipped,
		Changed:   len(toMutate) > 0,
	}, nil
}

func inferSharedProjectRef(issues []linear.Issue) (string, error) {
	var inferredRef, inferredLabel string
	for _, iss := range issues {
		ref := cmp.Or(iss.ProjectSlug, iss.ProjectID)
		if ref == "" {
			return "", fmt.Errorf("issue %s has no Linear project; pass --project", iss.Identifier)
		}
		if inferredRef == "" {
			inferredRef = ref
			inferredLabel = cmp.Or(iss.ProjectSlug, iss.ProjectName, iss.ProjectID)
		} else if iss.ProjectSlug != inferredRef && iss.ProjectID != inferredRef && ref != inferredRef {
			return "", fmt.Errorf("issues span multiple Linear projects (%s and %s); pass --project", inferredLabel, cmp.Or(iss.ProjectSlug, iss.ProjectName, iss.ProjectID))
		}
	}
	return inferredRef, nil
}

func renderPlanMilestoneAssign(sink outputSink, res gridclient.PlanMilestoneAssignResponse) {
	if res.DryRun {
		sink.Dataf("dry-run: no Linear changes made\n")
		for _, a := range res.PlannedActions {
			sink.Dataf("  - %s\n", a)
		}
		if len(res.Skipped) > 0 {
			sink.Dataf("  skipped (unchanged): %s\n", strings.Join(res.Skipped, ", "))
		}
		return
	}
	if res.Cleared {
		sink.Dataf("cleared milestone on %d issue(s): [%s]", len(res.Updated), strings.Join(res.Updated, ", "))
	} else if res.Milestone != nil {
		sink.Dataf("assigned milestone %q (%s) to %d issue(s): [%s]", res.Milestone.Name, res.Milestone.ID, len(res.Updated), strings.Join(res.Updated, ", "))
	}
	if len(res.Skipped) > 0 {
		sink.Dataf(" (skipped unchanged: [%s])", strings.Join(res.Skipped, ", "))
	}
	sink.Dataf("\n")
}
