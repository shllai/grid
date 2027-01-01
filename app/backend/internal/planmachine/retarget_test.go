package planmachine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"grid/internal/linear"
)

type fakeRetargetLinear struct {
	graph            *linear.PlanGraph
	schema           linear.TeamSchema
	nextSeq          int
	hasPausedStatus  bool
	permErrOn        string
	createdIssues    []linear.Issue
	comments         map[string][]string
	blockRelations   [][2]string
	relatedRelations [][2]string
	deletedRelations []string
	stateWrites      []string
	projectStates    []linear.ProjectStatusType
	projectContents  []string
	milestoneUpdates map[string]string
}

func newFakeRetargetLinear(proj linear.Project, issues ...linear.Issue) *fakeRetargetLinear {
	return &fakeRetargetLinear{
		graph: &linear.PlanGraph{
			Project: proj,
			Issues:  issues,
		},
		schema: linear.TeamSchema{
			TeamID:  "team-1",
			TeamKey: "SHL",
			States: []linear.WorkflowState{
				{ID: "st-backlog", Name: "Backlog", Type: "backlog"},
				{ID: "st-todo", Name: "Todo", Type: "unstarted"},
				{ID: "st-prog", Name: "In Progress", Type: "started"},
				{ID: "st-done", Name: "Done", Type: "completed"},
				{ID: "st-cancel", Name: "Canceled", Type: "canceled"},
			},
			Labels: []linear.Label{
				{ID: "lbl-exec-fab", Name: "fab", ParentName: "exec"},
				{ID: "lbl-exec-code", Name: "code", ParentName: "exec"},
				{ID: "lbl-repo-grid", Name: "grid", ParentName: "repo"},
				{ID: "lbl-kind-build", Name: "build", ParentName: "kind"},
			},
		},
		nextSeq:          250,
		hasPausedStatus:  true,
		comments:         make(map[string][]string),
		milestoneUpdates: make(map[string]string),
	}
}

func (f *fakeRetargetLinear) GetProjectGraph(_ context.Context, _ string) (*linear.PlanGraph, error) {
	return f.graph, nil
}

func (f *fakeRetargetLinear) GetProject(_ context.Context, _ string) (linear.Project, error) {
	return f.graph.Project, nil
}

func (f *fakeRetargetLinear) GetTeamSchema(_ context.Context, _ string) (linear.TeamSchema, error) {
	return f.schema, nil
}

func (f *fakeRetargetLinear) GetIssue(_ context.Context, keyOrID string) (linear.Issue, error) {
	for _, iss := range f.graph.Issues {
		if iss.ID == keyOrID || iss.Identifier == keyOrID {
			return iss, nil
		}
	}
	return linear.Issue{}, fmt.Errorf("issue %s not found", keyOrID)
}

func (f *fakeRetargetLinear) CreateIssue(_ context.Context, in linear.CreateIssueInput) (linear.Issue, error) {
	if f.permErrOn == "CreateIssue" {
		return linear.Issue{}, &linear.PermissionError{StatusCode: 403, Code: "FORBIDDEN", Message: "denied"}
	}
	key := fmt.Sprintf("SHL-%d", f.nextSeq)
	f.nextSeq++
	stName := "Backlog"
	if in.StateID == "st-todo" {
		stName = "Todo"
	}
	created := linear.Issue{
		ID:             "iss-" + key,
		Identifier:     key,
		Title:          in.Title,
		Description:    in.Description,
		URL:            "https://linear.app/shllai/issue/" + key,
		TeamID:         in.TeamID,
		TeamKey:        "SHL",
		ProjectID:      in.ProjectID,
		StateID:        in.StateID,
		StateName:      stName,
		CanonicalState: linear.CanonicalState(stName, ""),
		ParentID:       in.ParentID,
		LabelIDs:       slices.Clone(in.LabelIDs),
		UpdatedAt:      time.Date(2027, 1, 1, 2, 0, 0, 0, time.UTC),
	}
	f.createdIssues = append(f.createdIssues, created)
	f.graph.Issues = append(f.graph.Issues, created)
	return created, nil
}

func (f *fakeRetargetLinear) UpdateIssueState(_ context.Context, issueID, stateID string) (linear.Issue, error) {
	if f.permErrOn == "UpdateIssueState" {
		return linear.Issue{}, &linear.PermissionError{StatusCode: 403, Code: "FORBIDDEN", Message: "denied"}
	}
	for i := range f.graph.Issues {
		if f.graph.Issues[i].ID == issueID {
			var stName string
			for _, st := range f.schema.States {
				if st.ID == stateID {
					stName = st.Name
					break
				}
			}
			f.graph.Issues[i].StateID = stateID
			f.graph.Issues[i].StateName = stName
			f.graph.Issues[i].CanonicalState = linear.CanonicalState(stName, "")
			f.stateWrites = append(f.stateWrites, f.graph.Issues[i].Identifier+"->"+f.graph.Issues[i].CanonicalState)
			return f.graph.Issues[i], nil
		}
	}
	return linear.Issue{}, fmt.Errorf("issue %s not found", issueID)
}

func (f *fakeRetargetLinear) UpdateIssueMilestone(_ context.Context, issueID string, milestoneID *string) (linear.Issue, error) {
	ms := ""
	if milestoneID != nil {
		ms = *milestoneID
	}
	f.milestoneUpdates[issueID] = ms
	for i := range f.graph.Issues {
		if f.graph.Issues[i].ID == issueID {
			f.graph.Issues[i].MilestoneID = ms
			return f.graph.Issues[i], nil
		}
	}
	return linear.Issue{}, nil
}

func (f *fakeRetargetLinear) CreateComment(_ context.Context, issueID, body string) (linear.Comment, error) {
	f.comments[issueID] = append(f.comments[issueID], body)
	cm := linear.Comment{
		ID:        fmt.Sprintf("cm-%d", len(f.comments[issueID])),
		Body:      body,
		CreatedAt: time.Date(2027, 1, 1, 2, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2027, 1, 1, 2, 0, 0, 0, time.UTC),
	}
	for i := range f.graph.Issues {
		if f.graph.Issues[i].ID == issueID {
			f.graph.Issues[i].Comments = append(f.graph.Issues[i].Comments, cm)
			break
		}
	}
	return cm, nil
}

func (f *fakeRetargetLinear) CreateBlockRelation(_ context.Context, issueID, relatedIssueID string) (string, error) {
	f.blockRelations = append(f.blockRelations, [2]string{issueID, relatedIssueID})
	var fromKey, toKey string
	for _, iss := range f.graph.Issues {
		if iss.ID == issueID {
			fromKey = iss.Identifier
		}
		if iss.ID == relatedIssueID {
			toKey = iss.Identifier
		}
	}
	if fromKey != "" && toKey != "" {
		for i := range f.graph.Issues {
			if f.graph.Issues[i].ID == issueID && !slices.Contains(f.graph.Issues[i].Blocks, toKey) {
				f.graph.Issues[i].Blocks = append(f.graph.Issues[i].Blocks, toKey)
			}
			if f.graph.Issues[i].ID == relatedIssueID && !slices.Contains(f.graph.Issues[i].BlockedBy, fromKey) {
				f.graph.Issues[i].BlockedBy = append(f.graph.Issues[i].BlockedBy, fromKey)
			}
		}
	}
	return fmt.Sprintf("rel-blk-%d", len(f.blockRelations)), nil
}

func (f *fakeRetargetLinear) CreateRelatedRelation(_ context.Context, issueID, relatedIssueID string) (string, error) {
	f.relatedRelations = append(f.relatedRelations, [2]string{issueID, relatedIssueID})
	return fmt.Sprintf("rel-rel-%d", len(f.relatedRelations)), nil
}

func (f *fakeRetargetLinear) DeleteRelation(_ context.Context, relationID string) error {
	f.deletedRelations = append(f.deletedRelations, relationID)
	for i := range f.graph.Issues {
		for _, rel := range f.graph.Issues[i].BlockRelationIDs {
			if rel.ID == relationID {
				fromKey := f.graph.Issues[i].Identifier
				toKey := rel.TargetKey
				f.graph.Issues[i].Blocks = slices.DeleteFunc(f.graph.Issues[i].Blocks, func(k string) bool { return k == toKey })
				for j := range f.graph.Issues {
					if f.graph.Issues[j].Identifier == toKey {
						f.graph.Issues[j].BlockedBy = slices.DeleteFunc(f.graph.Issues[j].BlockedBy, func(k string) bool { return k == fromKey })
					}
				}
			}
		}
	}
	return nil
}

func (f *fakeRetargetLinear) UpdateProjectStatus(_ context.Context, _ string, statusType linear.ProjectStatusType) error {
	if f.permErrOn == "UpdateProjectStatus" {
		return &linear.PermissionError{StatusCode: 403, Code: "FORBIDDEN", Message: "denied"}
	}
	if !f.hasPausedStatus && statusType == linear.ProjectStatusPaused {
		return fmt.Errorf("linear workspace has no project status of type %q", statusType)
	}
	f.graph.Project.State = string(statusType)
	f.projectStates = append(f.projectStates, statusType)
	return nil
}

func (f *fakeRetargetLinear) UpdateProjectContent(_ context.Context, _ string, content string) error {
	f.graph.Project.Content = content
	f.graph.Project.Policy = linear.ParseProjectPolicy(content)
	f.projectContents = append(f.projectContents, content)
	return nil
}

func TestParseRetargetStrategy(t *testing.T) {
	if got, err := ParseRetargetStrategy(" KEEP_ISSUE "); err != nil || got != RetargetKeepIssue {
		t.Fatalf("ParseRetargetStrategy(KEEP_ISSUE) = (%q, %v)", got, err)
	}
	if got, err := ParseRetargetStrategy("replace_issue"); err != nil || got != RetargetReplaceIssue {
		t.Fatalf("ParseRetargetStrategy(replace_issue) = (%q, %v)", got, err)
	}
	if _, err := ParseRetargetStrategy("delete"); err == nil {
		t.Fatal("expected error for invalid strategy")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
}

func TestDefaultInspectWorktree_RealGitAndMissingPath(t *testing.T) {
	ctx := context.Background()

	// Missing directory degrades gracefully.
	missing := DefaultInspectWorktree(ctx, filepath.Join(t.TempDir(), "does-not-exist"))
	if missing.Exists || missing.Dirty || missing.Error != "" {
		t.Fatalf("missing worktree = %+v", missing)
	}

	// Set up bare remote + clone + worktree with dirty/untracked/unpushed state.
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	if out, err := exec.Command("git", "init", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, string(out))
	}
	clone := filepath.Join(root, "clone")
	if out, err := exec.Command("git", "clone", remote, clone).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v\n%s", err, string(out))
	}
	runGit(t, clone, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(clone, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, clone, "add", "README.md")
	runGit(t, clone, "commit", "-m", "initial")
	runGit(t, clone, "push", "-u", "origin", "main")

	// Clean checkout matches upstream with 0 unpushed.
	clean := DefaultInspectWorktree(ctx, clone)
	if !clean.Exists || clean.Dirty || clean.UnpushedCommits != 0 || !clean.HasUpstream || clean.Branch != "main" {
		t.Fatalf("clean worktree = %+v", clean)
	}

	// Feature branch without upstream, 2 local commits, 1 modified, 1 untracked.
	runGit(t, clone, "checkout", "-b", "feat/shl-191")
	for i := range 2 {
		if err := os.WriteFile(filepath.Join(clone, "README.md"), []byte(fmt.Sprintf("v%d\n", i)), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, clone, "add", "README.md")
		runGit(t, clone, "commit", "-m", fmt.Sprintf("commit %d", i))
	}
	if err := os.WriteFile(filepath.Join(clone, "README.md"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "scratch.txt"), []byte("untracked\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dirty := DefaultInspectWorktree(ctx, clone)
	if !dirty.Exists || !dirty.Dirty || dirty.ModifiedCount != 1 || dirty.UntrackedCount != 1 || dirty.UnpushedCommits != 2 || dirty.HasUpstream || dirty.Branch != "feat/shl-191" {
		t.Fatalf("dirty unpushed worktree = %+v", dirty)
	}
}

func TestPausePlan_NativeAndPolicyFallback(t *testing.T) {
	ctx := context.Background()
	proj := linear.Project{
		ID: "proj-1", SlugID: "abc", Name: "Plan", State: "started",
		Policy: linear.DefaultPolicy(),
	}
	g := &linear.PlanGraph{
		Project: proj,
		Issues:  []linear.Issue{{ID: "i1", Identifier: "SHL-1", CanonicalState: linear.StateInProgress}},
	}

	// Native ProjectStatusPaused works directly.
	fl := newFakeRetargetLinear(proj, g.Issues...)
	st, paused, err := PausePlan(ctx, fl, g, true)
	if err != nil || !paused || st != "paused" {
		t.Fatalf("PausePlan(true) = (%q, %v, %v)", st, paused, err)
	}
	st, paused, err = PausePlan(ctx, fl, fl.graph, false)
	if err != nil || paused || st != "started" {
		t.Fatalf("PausePlan(false) = (%q, %v, %v)", st, paused, err)
	}

	// Missing paused status falls back to ## Policy paused.
	fl2 := newFakeRetargetLinear(proj, g.Issues...)
	fl2.hasPausedStatus = false
	_, paused, err = PausePlan(ctx, fl2, fl2.graph, true)
	if err != nil || !paused || !fl2.graph.Project.Policy.Paused {
		t.Fatalf("PausePlan fallback(true) = (%v, %v, policy=%+v)", paused, err, fl2.graph.Project.Policy)
	}
	_, paused, err = PausePlan(ctx, fl2, fl2.graph, false)
	if err != nil || paused || fl2.graph.Project.Policy.Paused {
		t.Fatalf("PausePlan fallback(false) = (%v, %v, policy=%+v)", paused, err, fl2.graph.Project.Policy)
	}

	// PermissionError propagates immediately instead of falling back.
	fl3 := newFakeRetargetLinear(proj, g.Issues...)
	fl3.permErrOn = "UpdateProjectStatus"
	_, _, err = PausePlan(ctx, fl3, fl3.graph, true)
	var permErr *linear.PermissionError
	if !errors.As(err, &permErr) {
		t.Fatalf("expected *PermissionError, got %v", err)
	}
}

func TestPreviewAndApplyRetarget(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2027, 1, 1, 1, 26, 0, 0, time.UTC)

	makeGraph := func() *linear.PlanGraph {
		return &linear.PlanGraph{
			Project: linear.Project{
				ID: "proj-1", SlugID: "960a9fcf1722", Name: "Grid Pages", State: "started",
				Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild, MergeMode: linear.MergeModeCherryPickLadder, ReviewCap: 3, DefaultRepo: "grid"},
			},
			Issues: []linear.Issue{
				{
					ID: "i1", Identifier: "SHL-190", Title: "Prep", TeamID: "team-1", TeamKey: "SHL",
					CanonicalState: linear.StateDone, StateName: "Done",
					Blocks:    []string{"SHL-191"},
					UpdatedAt: t0,
				},
				{
					ID: "i2", Identifier: "SHL-191", Title: "3-layer DAG", TeamID: "team-1", TeamKey: "SHL",
					URL:            "https://linear.app/shllai/issue/SHL-191",
					Description:    "Implement 3-layer DAG. Spec: https://example.com/spec",
					CanonicalState: linear.StateInProgress, StateName: "In Progress",
					ExecutionMode: linear.ExecutionModeFab, Repo: "grid",
					MilestoneID: "ms-1", MilestoneName: "M1", ParentID: "parent-1",
					Blocks:           []string{"SHL-195"},
					BlockedBy:        []string{"SHL-190"},
					BlockRelationIDs: []linear.RelationRef{{ID: "rel-191-195", Type: "blocks", TargetID: "i3", TargetKey: "SHL-195"}},
					Result:           &linear.ResultRecord{Body: "## Result\nInitial prototype complete."},
					Comments:         []linear.Comment{{ID: "c1", Body: "Artifact: https://example.com/artifact"}},
					UpdatedAt:        t0,
				},
				{
					ID: "i3", Identifier: "SHL-195", Title: "Downstream Ready", TeamID: "team-1", TeamKey: "SHL",
					CanonicalState: linear.StateReady, StateName: "Todo",
					ExecutionMode: linear.ExecutionModeCode, Repo: "grid",
					BlockedBy: []string{"SHL-191"},
					Blocks:    []string{"SHL-196"},
					UpdatedAt: t0,
				},
				{
					ID: "i4", Identifier: "SHL-196", Title: "Even later wave", TeamID: "team-1", TeamKey: "SHL",
					CanonicalState: linear.StateReady, StateName: "Todo",
					ExecutionMode: linear.ExecutionModeAgent, Repo: "grid",
					BlockedBy: []string{"SHL-195"},
					UpdatedAt: t0,
				},
			},
		}
	}

	env := RetargetEnv{
		Overlays: map[string]RetargetIssueOverlay{
			"SHL-191": {
				LiveTabs:     []RetargetLiveTab{{TabID: "tab_01", Name: "shl-191", AgentState: "active"}},
				Branch:       "feat/shl-191",
				WorktreePath: "/tmp/wt-191",
				PR:           &RetargetPRInfo{Number: 99, URL: "https://github.com/shllai/grid/pull/99", State: "open"},
			},
		},
		InspectWorktree: func(_ context.Context, path string) RetargetWorktreeStatus {
			return RetargetWorktreeStatus{
				Path:            path,
				Exists:          true,
				Branch:          "feat/shl-191",
				Dirty:           true,
				ModifiedCount:   1,
				UntrackedCount:  1,
				UnpushedCommits: 2,
			}
		},
	}

	t.Run("preview reports worktree, PR, live tabs, downstream blockers and recommends replace when PR open", func(t *testing.T) {
		g := makeGraph()
		prev, err := PreviewRetarget(ctx, g, env, RetargetPreviewInput{
			IssueKeys:             []string{"SHL-191"},
			KeepLaterWavesBacklog: true,
		})
		if err != nil {
			t.Fatalf("PreviewRetarget: %v", err)
		}
		if len(prev.AffectedIssues) != 1 {
			t.Fatalf("affected = %d, want 1", len(prev.AffectedIssues))
		}
		a := prev.AffectedIssues[0]
		if !a.Worktree.Dirty || a.Worktree.ModifiedCount != 1 || a.Worktree.UntrackedCount != 1 || a.Worktree.UnpushedCommits != 2 {
			t.Errorf("unexpected worktree status: %+v", a.Worktree)
		}
		if a.PR == nil || a.PR.Number != 99 || a.RecommendedStrategy != RetargetReplaceIssue {
			t.Errorf("unexpected PR / recommendation: pr=%+v rec=%q", a.PR, a.RecommendedStrategy)
		}
		if len(prev.DownstreamBlockers) != 2 || prev.DownstreamBlockers[0].Identifier != "SHL-195" || !prev.DownstreamBlockers[0].WouldMoveToBacklog {
			t.Errorf("unexpected downstream blockers: %+v", prev.DownstreamBlockers)
		}
		if prev.Summary.LiveWorkerCount != 1 || prev.Summary.OpenPRCount != 1 || prev.Summary.DirtyWorktreeCount != 1 || prev.Summary.UnpushedWorktreeCount != 1 || prev.Summary.LaterWaveBacklogCount != 2 {
			t.Errorf("unexpected summary: %+v", prev.Summary)
		}
	})

	t.Run("apply keep_issue transitions to Backlog without killing worker and defers later waves", func(t *testing.T) {
		g := makeGraph()
		fl := newFakeRetargetLinear(g.Project, g.Issues...)
		res, err := ApplyRetarget(ctx, fl, g, env, RetargetApplyInput{
			PauseDispatch:         true,
			KeepLaterWavesBacklog: true,
			Targets: []RetargetTargetInput{
				{
					IssueKey:          "SHL-191",
					Strategy:          RetargetKeepIssue,
					ExpectedUpdatedAt: t0.Format(time.RFC3339Nano),
					Reason:            "Re-scope contract before next attempt",
				},
			},
		})
		if err != nil {
			t.Fatalf("ApplyRetarget(keep_issue): %v", err)
		}
		if !res.Paused || res.ProjectState != "paused" {
			t.Errorf("expected paused=true state=paused, got %+v", res)
		}
		if len(res.Outcomes) != 1 || res.Outcomes[0].State != linear.StateBacklog {
			t.Errorf("unexpected outcomes: %+v", res.Outcomes)
		}
		if !slices.Equal(res.DeferredToBacklog, []string{"SHL-195", "SHL-196"}) {
			t.Errorf("DeferredToBacklog = %v, want [SHL-195 SHL-196]", res.DeferredToBacklog)
		}
		if len(fl.comments["i2"]) != 1 || !strings.Contains(fl.comments["i2"][0], "Re-scope contract") {
			t.Errorf("expected retarget comment on SHL-191, got %v", fl.comments["i2"])
		}
	})

	t.Run("apply replace_issue creates replacement, preserves links, rewires blocks cleanly, marks superseded, and avoids canceled_edge", func(t *testing.T) {
		g := makeGraph()
		fl := newFakeRetargetLinear(g.Project, g.Issues...)
		res, err := ApplyRetarget(ctx, fl, g, env, RetargetApplyInput{
			PauseDispatch:         true,
			KeepLaterWavesBacklog: true,
			Targets: []RetargetTargetInput{
				{
					IssueKey:          "SHL-191",
					Strategy:          RetargetReplaceIssue,
					ExpectedUpdatedAt: t0.Format(time.RFC3339Nano),
					ReplacementTitle:  "New scoped 3-layer DAG",
					ReplacementMode:   "code",
					Reason:            "Deliverable identity changed",
				},
			},
		})
		if err != nil {
			t.Fatalf("ApplyRetarget(replace_issue): %v", err)
		}
		if len(res.Outcomes) != 1 {
			t.Fatalf("outcomes = %+v", res.Outcomes)
		}
		o := res.Outcomes[0]
		if o.ReplacementKey != "SHL-250" || o.State != linear.StateCanceled || o.ReplacementState != linear.StateBacklog {
			t.Errorf("unexpected outcome: %+v", o)
		}
		if !slices.Equal(o.RewiredIncoming, []string{"SHL-190"}) || !slices.Equal(o.RewiredOutgoing, []string{"SHL-195"}) {
			t.Errorf("rewired in=%v out=%v", o.RewiredIncoming, o.RewiredOutgoing)
		}
		if !slices.Equal(fl.deletedRelations, []string{"rel-191-195"}) {
			t.Errorf("deletedRelations = %v, want [rel-191-195]", fl.deletedRelations)
		}
		if fl.milestoneUpdates["iss-SHL-250"] != "ms-1" {
			t.Errorf("milestone not inherited: %v", fl.milestoneUpdates)
		}
		replComments := strings.Join(fl.comments["iss-SHL-250"], "\n")
		if !strings.Contains(fl.createdIssues[0].Description, "https://example.com/spec") {
			t.Errorf("replacement description missing inherited spec link: %s", fl.createdIssues[0].Description)
		}
		for _, want := range []string{
			"https://example.com/artifact",
			"https://github.com/shllai/grid/pull/99",
			"feat/shl-191",
			"Initial prototype complete",
		} {
			if !strings.Contains(replComments, want) {
				t.Errorf("replacement comment missing %q:\n%s", want, replComments)
			}
		}

		// Superseded issue is marked and ExtractSupersededBy resolves SHL-250.
		oldIss, _ := fl.GetIssue(ctx, "SHL-191")
		if got := linear.ExtractSupersededBy(oldIss); got != "SHL-250" {
			t.Errorf("ExtractSupersededBy(SHL-191) = %q, want SHL-250", got)
		}

		// Re-computing frontier on updated graph produces zero canceled_edge alerts
		// on SHL-195 because old blocks SHL-195 was removed.
		f := linear.ComputeFrontier(fl.graph)
		for _, ci := range f.HumanFrontier {
			if len(ci.CanceledBlockers) > 0 {
				t.Errorf("unexpected canceled_edge on %s: %v", ci.Issue.Identifier, ci.CanceledBlockers)
			}
		}
	})

	t.Run("stale expected_updated_at aborts with *StaleIssueError before writing", func(t *testing.T) {
		g := makeGraph()
		fl := newFakeRetargetLinear(g.Project, g.Issues...)
		_, err := ApplyRetarget(ctx, fl, g, env, RetargetApplyInput{
			PauseDispatch: true,
			Targets: []RetargetTargetInput{
				{
					IssueKey:          "SHL-191",
					Strategy:          RetargetKeepIssue,
					ExpectedUpdatedAt: t0.Add(-time.Minute).Format(time.RFC3339Nano),
				},
			},
		})
		var staleErr *StaleIssueError
		if !errors.As(err, &staleErr) || staleErr.Issue != "SHL-191" {
			t.Fatalf("expected *StaleIssueError for SHL-191, got %v", err)
		}
		if len(fl.stateWrites) != 0 || len(fl.projectStates) != 0 || len(fl.createdIssues) != 0 {
			t.Errorf("stale error must write nothing: states=%v proj=%v created=%v", fl.stateWrites, fl.projectStates, fl.createdIssues)
		}
	})

	t.Run("cyclic blocks rewrite is rejected fail-closed before creating or mutating Linear", func(t *testing.T) {
		g := makeGraph()
		// Create cycle: SHL-195 blocks SHL-190, while SHL-190 blocks SHL-191 and SHL-191 blocks SHL-195.
		g.Issues[2].Blocks = append(g.Issues[2].Blocks, "SHL-190")
		fl := newFakeRetargetLinear(g.Project, g.Issues...)
		_, err := ApplyRetarget(ctx, fl, g, env, RetargetApplyInput{
			PauseDispatch: true,
			Targets: []RetargetTargetInput{
				{
					IssueKey: "SHL-191",
					Strategy: RetargetReplaceIssue,
				},
			},
		})
		var valErr *RetargetValidationError
		if !errors.As(err, &valErr) || valErr.Code != "retarget_cycle" {
			t.Fatalf("expected retarget_cycle error, got %v", err)
		}
		if len(fl.createdIssues) != 0 || len(fl.stateWrites) != 0 || len(fl.projectStates) != 0 {
			t.Errorf("cycle error must write nothing: created=%v states=%v proj=%v", fl.createdIssues, fl.stateWrites, fl.projectStates)
		}
	})

	t.Run("two-pass multi-target replace_issue in reverse order [B, A] chains A' -> B' -> C with zero canceled_edge alerts", func(t *testing.T) {
		g := &linear.PlanGraph{
			Project: linear.Project{
				ID: "proj-1", SlugID: "960a9fcf1722", Name: "Grid Pages", State: "started",
				Policy: linear.ProjectPolicy{Authority: linear.AuthorityBuild, MergeMode: linear.MergeModeCherryPickLadder, ReviewCap: 3, DefaultRepo: "grid"},
			},
			Issues: []linear.Issue{
				{
					ID: "i1", Identifier: "SHL-191", Title: "Upstream A", TeamID: "team-1", TeamKey: "SHL",
					CanonicalState: linear.StateInProgress, StateName: "In Progress",
					ExecutionMode: linear.ExecutionModeFab, Repo: "grid",
					Blocks:           []string{"SHL-192"},
					BlockRelationIDs: []linear.RelationRef{{ID: "rel-191-192", Type: "blocks", TargetID: "i2", TargetKey: "SHL-192"}},
					UpdatedAt:        t0,
				},
				{
					ID: "i2", Identifier: "SHL-192", Title: "Middle B", TeamID: "team-1", TeamKey: "SHL",
					CanonicalState: linear.StateReady, StateName: "Todo",
					ExecutionMode: linear.ExecutionModeCode, Repo: "grid",
					BlockedBy:        []string{"SHL-191"},
					Blocks:           []string{"SHL-195"},
					BlockRelationIDs: []linear.RelationRef{{ID: "rel-192-195", Type: "blocks", TargetID: "i3", TargetKey: "SHL-195"}},
					UpdatedAt:        t0,
				},
				{
					ID: "i3", Identifier: "SHL-195", Title: "Downstream C", TeamID: "team-1", TeamKey: "SHL",
					CanonicalState: linear.StateReady, StateName: "Todo",
					ExecutionMode: linear.ExecutionModeCode, Repo: "grid",
					BlockedBy: []string{"SHL-192"},
					UpdatedAt: t0,
				},
			},
		}
		fl := newFakeRetargetLinear(g.Project, g.Issues...)
		res, err := ApplyRetarget(ctx, fl, g, RetargetEnv{}, RetargetApplyInput{
			PauseDispatch:         true,
			KeepLaterWavesBacklog: true,
			Targets: []RetargetTargetInput{
				{IssueKey: "SHL-192", Strategy: RetargetReplaceIssue, ReplacementTitle: "B'"},
				{IssueKey: "SHL-191", Strategy: RetargetReplaceIssue, ReplacementTitle: "A'"},
			},
		})
		if err != nil {
			t.Fatalf("ApplyRetarget(reverse [B, A]): %v", err)
		}
		if len(res.Outcomes) != 2 {
			t.Fatalf("outcomes = %+v", res.Outcomes)
		}
		// B (SHL-192) -> SHL-250, A (SHL-191) -> SHL-251
		if res.Outcomes[0].IssueKey != "SHL-192" || res.Outcomes[0].ReplacementKey != "SHL-250" {
			t.Errorf("outcome[0] = %+v, want SHL-192 -> SHL-250", res.Outcomes[0])
		}
		if res.Outcomes[1].IssueKey != "SHL-191" || res.Outcomes[1].ReplacementKey != "SHL-251" {
			t.Errorf("outcome[1] = %+v, want SHL-191 -> SHL-251", res.Outcomes[1])
		}
		if !slices.Equal(res.Outcomes[0].RewiredIncoming, []string{"SHL-251"}) || !slices.Equal(res.Outcomes[0].RewiredOutgoing, []string{"SHL-195"}) {
			t.Errorf("outcome[0] rewired in=%v out=%v", res.Outcomes[0].RewiredIncoming, res.Outcomes[0].RewiredOutgoing)
		}
		if !slices.Equal(res.Outcomes[1].RewiredOutgoing, []string{"SHL-250"}) {
			t.Errorf("outcome[1] rewired out=%v, want [SHL-250]", res.Outcomes[1].RewiredOutgoing)
		}

		// Both original block edges deleted and replaced cleanly without duplicates.
		for _, delID := range []string{"rel-191-192", "rel-192-195"} {
			if !slices.Contains(fl.deletedRelations, delID) {
				t.Errorf("expected deleted relation %s in %v", delID, fl.deletedRelations)
			}
		}
		wantEdges := [][2]string{
			{"iss-SHL-251", "iss-SHL-250"},
			{"iss-SHL-250", "i3"},
		}
		if len(fl.blockRelations) != 2 {
			t.Fatalf("expected exactly 2 created block relations (deduplicated), got %v", fl.blockRelations)
		}
		for _, we := range wantEdges {
			if !slices.Contains(fl.blockRelations, we) {
				t.Errorf("missing expected block edge %v in %v", we, fl.blockRelations)
			}
		}

		// Frontier has zero canceled_edge alerts.
		f := linear.ComputeFrontier(fl.graph)
		for _, ci := range f.HumanFrontier {
			if len(ci.CanceledBlockers) > 0 {
				t.Errorf("unexpected canceled_edge on %s: %v", ci.Issue.Identifier, ci.CanceledBlockers)
			}
		}
	})
}

func TestDefaultInspectWorktree_RedactsCredentialsInGitStderr(t *testing.T) {
	binDir := t.TempDir()
	fakeGit := filepath.Join(binDir, "git")
	script := "#!/bin/sh\necho 'fatal: unable to access https://alice:supersecret@github.com/org/repo.git/: 403' >&2\nexit 128\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	wtDir := t.TempDir()
	st := DefaultInspectWorktree(context.Background(), wtDir)
	if !st.Exists || st.Error == "" {
		t.Fatalf("expected Exists=true and Error populated, got %+v", st)
	}
	if strings.Contains(st.Error, "supersecret") || strings.Contains(st.Error, "alice:") {
		t.Errorf("credentials leaked in worktree Error: %q", st.Error)
	}
	if !strings.Contains(st.Error, "redacted@github.com") {
		t.Errorf("expected redacted credential URL in Error: %q", st.Error)
	}
}
