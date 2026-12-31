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

func directAccountMetadata(accountKey string) (orgSlug, orgName string) {
	if accountKey == "" || accountKey == linear.LegacyOAuthAccountSlug || accountKey == linear.LegacyKeyAccountSlug {
		return accountKey, ""
	}
	orgSlug = accountKey
	if store, err := planAccountStore(); err == nil {
		if acc, aerr := store.ResolveAccount(accountKey); aerr == nil {
			orgName = acc.Metadata.OrgName
		}
	}
	return orgSlug, orgName
}

func directTargetContext(ctx context.Context, client linear.RouterClient, accountKey, projectURL, teamKey, teamName, projectSlug, projectName string) linear.TargetContext {
	orgSlug, orgName := directAccountMetadata(accountKey)
	if (orgSlug == "" || orgSlug == linear.LegacyOAuthAccountSlug || orgSlug == linear.LegacyKeyAccountSlug) && client != nil {
		if v, err := client.Viewer(ctx); err == nil && v.Organization != nil {
			if v.Organization.URLKey != "" {
				orgSlug = v.Organization.URLKey
			}
			if v.Organization.Name != "" {
				orgName = v.Organization.Name
			}
		}
	}
	if orgSlug == "" {
		if parsed := linear.ParseProjectRef(projectURL); parsed.OrgSlug != "" {
			orgSlug = parsed.OrgSlug
		}
	}
	return linear.TargetContext{
		Account:     orgSlug,
		OrgName:     orgName,
		TeamKey:     teamKey,
		TeamName:    teamName,
		ProjectSlug: projectSlug,
		ProjectName: projectName,
	}
}

func directProjectTargetContext(ctx context.Context, client linear.RouterClient, accountKey string, proj linear.Project) linear.TargetContext {
	var teamKey, teamName string
	if len(proj.Teams) > 0 {
		teamKey = proj.Teams[0].Key
		teamName = proj.Teams[0].Name
	}
	return directTargetContext(ctx, client, accountKey, proj.URL, teamKey, teamName, proj.SlugID, proj.Name)
}

func directIssueTargetContext(ctx context.Context, client linear.RouterClient, accountKey string, iss linear.Issue) linear.TargetContext {
	return directTargetContext(ctx, client, accountKey, iss.URL, iss.TeamKey, iss.TeamName, iss.ProjectSlug, iss.ProjectName)
}

func wrapPlanningDirectErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, linear.ErrAmbiguousAccount) {
		return usageError(err)
	}
	return err
}

func directClientForSingleAccount(accountFlag string) (string, linear.RouterClient, error) {
	acct, err := validateAccountFlag(accountFlag)
	if err != nil {
		return "", nil, err
	}
	store, err := planAccountStore()
	if err != nil {
		return "", nil, err
	}
	accounts, err := store.ResolveAccounts()
	if err != nil {
		return "", nil, err
	}
	router, err := planAccountRouter()
	if err != nil {
		return "", nil, err
	}
	if acct != "" {
		c, cerr := router.ClientForAccount(acct)
		return acct, c, cerr
	}
	switch len(accounts) {
	case 0:
		return "", nil, linear.ErrNoAPIKey
	case 1:
		key := accounts[0].Metadata.OrgSlug
		c, cerr := router.ClientForAccount(key)
		return key, c, cerr
	default:
		orgs := make([]string, 0, len(accounts))
		for _, a := range accounts {
			orgs = append(orgs, a.Metadata.OrgSlug)
		}
		return "", nil, usageError(&linear.AmbiguousAccountError{Target: "account", Orgs: orgs})
	}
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
	var reviewCapPtr *int
	if cmd.Flags().Changed("review-cap") {
		rc := f.reviewCap
		reviewCapPtr = &rc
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
			return gridclient.PlanProjectCreateRequest{}, usageError(err)
		}
	}

	descText, err := readTextOrStdin(cmd, f.desc)
	if err != nil {
		return gridclient.PlanProjectCreateRequest{}, err
	}
	contentText, err := readTextOrStdin(cmd, f.content)
	if err != nil {
		return gridclient.PlanProjectCreateRequest{}, err
	}

	return gridclient.PlanProjectCreateRequest{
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
	}, nil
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
	accountKey, lClient, err := directClientForSingleAccount(req.Account)
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, wrapPlanningDirectErr(err)
	}
	teams, err := lClient.ListTeams(ctx)
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, err
	}
	team, err := selectTeamForProjectCreate(teams, req.Team)
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, err
	}

	var statusID string
	if req.Status != "" {
		st, _ := linear.ParseProjectStatusType(req.Status)
		statusID, err = lClient.ResolveProjectStatusID(ctx, st)
		if err != nil {
			return gridclient.PlanProjectCreateResponse{}, err
		}
	}

	content := mergePolicyIntoProjectContent(req)
	target := directTargetContext(ctx, lClient, accountKey, "", team.Key, team.Name, "new", req.Name)
	printTargetContext(sink, asJSON, target)

	if req.DryRun {
		actions := []string{fmt.Sprintf("create Linear project %q in team %s (%s)", req.Name, team.Key, team.Name)}
		if req.Status != "" {
			actions = append(actions, fmt.Sprintf("set project status=%s", req.Status))
		}
		if content != "" {
			actions = append(actions, "set project content / ## Policy")
		}
		if !req.NoLink {
			actions = append(actions, fmt.Sprintf("attach workspace project label %q", linear.PlanProjectLabel))
		}
		return gridclient.PlanProjectCreateResponse{
			DryRun:         true,
			Target:         target,
			Linked:         !req.NoLink,
			PlannedActions: actions,
		}, nil
	}

	var labelIDs []string
	var warnings []string
	linked := false
	if !req.NoLink {
		lbl, _, lerr := lClient.EnsureProjectLabel(ctx, linear.PlanProjectLabel, linear.PlanProjectLabelColor)
		if lerr != nil {
			warnings = append(warnings, fmt.Sprintf("could not attach project label %q: %v", linear.PlanProjectLabel, lerr))
		} else if lbl.ID != "" {
			labelIDs = append(labelIDs, lbl.ID)
			linked = true
		}
	}

	proj, err := lClient.CreateProject(ctx, linear.CreateProjectInput{
		Name:        req.Name,
		TeamIDs:     []string{team.ID},
		Description: req.Description,
		Content:     content,
		StatusID:    statusID,
		LabelIDs:    labelIDs,
	})
	if err != nil {
		return gridclient.PlanProjectCreateResponse{}, err
	}

	target.ProjectSlug = proj.SlugID
	target.ProjectName = proj.Name
	return gridclient.PlanProjectCreateResponse{
		DryRun:   false,
		Target:   target,
		Project:  &proj,
		Linked:   linked,
		Warnings: warnings,
	}, nil
}

func selectTeamForProjectCreate(teams []linear.TeamRef, teamFlag string) (linear.TeamRef, error) {
	if len(teams) == 0 {
		return linear.TeamRef{}, errors.New("no accessible Linear teams found")
	}
	if teamFlag == "" {
		if len(teams) > 1 {
			keys := make([]string, 0, len(teams))
			for _, t := range teams {
				keys = append(keys, t.Key)
			}
			return linear.TeamRef{}, usageError(fmt.Errorf("multiple Linear teams available (%s); pass --team <KEY>", strings.Join(keys, ", ")))
		}
		return teams[0], nil
	}
	for _, t := range teams {
		if strings.EqualFold(t.Key, teamFlag) || t.ID == teamFlag {
			return t, nil
		}
	}
	return linear.TeamRef{}, fmt.Errorf("Linear team %q not found", teamFlag)
}

func mergePolicyIntoProjectContent(req gridclient.PlanProjectCreateRequest) string {
	var patch linear.PolicyPatch
	hasPolicy := false
	if req.Authority != "" {
		v := req.Authority
		patch.Authority = &v
		hasPolicy = true
	}
	if req.MergeMode != "" {
		v := req.MergeMode
		patch.MergeMode = &v
		hasPolicy = true
	}
	if req.ReviewCap != nil {
		patch.ReviewCap = req.ReviewCap
		hasPolicy = true
	}
	if req.DefaultRepo != "" {
		v := req.DefaultRepo
		patch.DefaultRepo = &v
		hasPolicy = true
	}
	if req.BaseBranch != "" {
		v := req.BaseBranch
		patch.BaseBranch = &v
		hasPolicy = true
	}
	if !hasPolicy {
		return req.Content
	}
	return linear.UpdateProjectPolicy(req.Content, patch)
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
