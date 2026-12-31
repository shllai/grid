package planmachine

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"grid/internal/autopilot"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/tmux"
)

// sharedRepoPRProbe simulates GitHub PR discovery in a single repository shared
// by multiple Linear organizations/plans using production selectMatchingPR.
type sharedRepoPRProbe struct {
	mu      sync.Mutex
	prs     []ghPRPayload
	merged  []int
	readied []int
}

func (p *sharedRepoPRProbe) addPR(pr ghPRPayload) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prs = append(p.prs, pr)
}

func (p *sharedRepoPRProbe) FindIssuePR(_ context.Context, _ string, plan operator.PlanKey, branch, issueKey string) (PRInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Step 1: exact recorded branch match.
	if b := strings.TrimSpace(branch); b != "" {
		for _, pr := range p.prs {
			if pr.HeadRefName == b {
				return pr.toPRInfo(), nil
			}
		}
	}
	// Step 2: canonical plan worktree branch match.
	if expected := operator.PlanWorktreeName(plan, issueKey); expected != "" && expected != branch {
		for _, pr := range p.prs {
			if pr.HeadRefName == expected {
				return pr.toPRInfo(), nil
			}
		}
	}
	// Step 3: production plan-isolated search matching.
	return selectMatchingPR(p.prs, plan, issueKey), nil
}

func (p *sharedRepoPRProbe) ReadyPR(_ context.Context, _ string, num int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.readied = append(p.readied, num)
	for i := range p.prs {
		if p.prs[i].Number == num {
			p.prs[i].IsDraft = false
		}
	}
	return nil
}

func (p *sharedRepoPRProbe) MergePR(_ context.Context, _ string, num int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.merged = append(p.merged, num)
	for i := range p.prs {
		if p.prs[i].Number == num {
			p.prs[i].State = "MERGED"
		}
	}
	return nil
}

type isolatedPlanSpawner struct {
	mu    sync.Mutex
	seq   int
	panes map[string]operator.PaneInfo
	tabs  []tmux.PlanIssueWindow
}

func (s *isolatedPlanSpawner) Spawn(_ context.Context, req autopilot.SpawnRequest) (autopilot.SpawnResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	paneID := fmt.Sprintf("%%%d", s.seq)
	winID := fmt.Sprintf("@%d", s.seq)
	wtPath := filepath.Join(filepath.Dir(req.Repo), "worktrees", req.WorktreeName)
	s.panes[paneID] = operator.PaneInfo{PaneID: paneID, WindowID: winID, Cwd: wtPath, Command: "claude", AgentState: "active"}
	s.tabs = append(s.tabs, tmux.PlanIssueWindow{
		WindowID: winID,
		Session:  req.Session,
		Name:     req.WorktreeName,
		IssueKey: "SHL-1",
	})
	return autopilot.SpawnResult{
		PaneID:       paneID,
		Session:      req.Session,
		WindowID:     winID,
		WorktreePath: wtPath,
		Branch:       req.WorktreeName,
		BaseSHA:      "0000000000000000000000000000000000000000",
	}, nil
}

type isolatedPlanPanes struct {
	s *isolatedPlanSpawner
}

func (p isolatedPlanPanes) Snapshot(_ context.Context) (map[string]operator.PaneInfo, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	out := make(map[string]operator.PaneInfo, len(p.s.panes))
	for k, v := range p.s.panes {
		out[k] = v
	}
	return out, nil
}

func (p isolatedPlanPanes) PID(_ context.Context, _ string) (int, error) { return 4242, nil }

func initBareGitRepo(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "grid")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	bare := filepath.Join(t.TempDir(), "origin.git")
	run(filepath.Dir(bare), "init", "--bare", bare)
	run(filepath.Dir(root), "init", "-b", "main", root)
	run(root, "config", "user.email", "test@example.com")
	run(root, "config", "user.name", "Test")
	run(root, "commit", "--allow-empty", "-m", "init")
	run(root, "remote", "add", "origin", bare)
	run(root, "push", "-u", "origin", "main")
	return root
}

func TestConcurrentPlansOneHostIdenticalIssueKeysAndPRReconciliation_RaceSafe(t *testing.T) {
	ctx := context.Background()
	const hostWS = "aws-01"
	repoDir := initBareGitRepo(t)
	statePath := filepath.Join(t.TempDir(), "operator", operator.HostStateFileName)

	planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
	planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}
	planC := operator.PlanKey{Org: "org-c", Project: "cccc3333cccc"}

	newOrgLinear := func(pk operator.PlanKey, ownerHost string) *fakeLinear {
		fl := newFakeLinear(
			linear.ProjectPolicy{
				Authority:   linear.AuthorityDeliver,
				MergeMode:   linear.MergeModeMergeAuto,
				BaseBranch:  "main",
				DefaultRepo: "grid",
				OwnerHost:   ownerHost,
			},
			linear.Issue{
				ID:             "iss-" + pk.Org + "-1",
				Identifier:     "SHL-1",
				Title:          "Feature for " + pk.Org,
				URL:            fmt.Sprintf("https://linear.app/%s/issue/SHL-1", pk.Org),
				Kind:           linear.KindBuild,
				Actor:          linear.ActorAI,
				Repo:           "grid",
				CanonicalState: linear.StateReady,
			},
		)
		fl.graph.Project.ID = "proj-" + pk.Org
		fl.graph.Project.SlugID = pk.Project
		fl.graph.Project.Name = "Plan " + pk.Org
		fl.graph.Project.URL = fmt.Sprintf("https://linear.app/%s/project/plan-%s", pk.Org, pk.Project)
		return fl
	}

	flA := newOrgLinear(planA, "aws-01")
	flB := newOrgLinear(planB, "aws-01")
	flC := newOrgLinear(planC, "other-host") // host ownership fencing check

	spawner := &isolatedPlanSpawner{panes: map[string]operator.PaneInfo{}}
	prProbe := &sharedRepoPRProbe{}
	dedupe := NewNotifyDedupe()

	var notifyMu sync.Mutex
	var notifications []string

	makeEnv := func(pk operator.PlanKey, fl *fakeLinear) Env {
		apEnv := autopilot.Env{
			Server:    hostWS,
			PlanKey:   pk,
			StatePath: statePath,
			Run:       autopilot.ExecRunner{},
			Spawn:     spawner,
			Panes:     isolatedPlanPanes{s: spawner},
			Session:   func(context.Context, string) (string, error) { return "grid", nil },
		}
		return Env{
			Linear:      fl,
			PlanKey:     pk,
			Workspace:   hostWS,
			SelfHost:    "aws-01",
			ResolveRepo: func(context.Context, string, string) (string, error) { return repoDir, nil },
			HasFab:      func(string) bool { return false },
			QueueSnapshot: func(context.Context) ([]autopilot.QueueSnapshotItem, error) {
				return autopilot.SnapshotPlanQueue(statePath, pk)
			},
			Enqueue: func(eCtx context.Context, entries []autopilot.Entry, mode string) error {
				_, err := autopilot.Enqueue(eCtx, apEnv, entries, autopilot.QueueOptions{Mode: mode, ModeSet: mode != ""}, "")
				return err
			},
			LivePanes: func(pCtx context.Context) (map[string]operator.PaneInfo, error) {
				return isolatedPlanPanes{s: spawner}.Snapshot(pCtx)
			},
			PlanTabs: func(context.Context) ([]tmux.PlanIssueWindow, error) {
				spawner.mu.Lock()
				defer spawner.mu.Unlock()
				return append([]tmux.PlanIssueWindow(nil), spawner.tabs...), nil
			},
			PR:     prProbe,
			Dedupe: dedupe,
			Notify: func(_ context.Context, title, _, _ string) {
				notifyMu.Lock()
				notifications = append(notifications, title)
				notifyMu.Unlock()
			},
		}
	}

	envA := makeEnv(planA, flA)
	envB := makeEnv(planB, flB)
	envC := makeEnv(planC, flC)

	// Phase 1: Concurrent dispatch of identical issue key SHL-1 across org-a and org-b on one host.
	var wg sync.WaitGroup
	var resA, resB, resC TickResult
	var errA, errB, errC error
	wg.Add(3)
	go func() { defer wg.Done(); resA, errA = Tick(ctx, envA, planA.Project, TickOptions{}) }()
	go func() { defer wg.Done(); resB, errB = Tick(ctx, envB, planB.Project, TickOptions{}) }()
	go func() { defer wg.Done(); resC, errC = Tick(ctx, envC, planC.Project, TickOptions{}) }()
	wg.Wait()

	if errA != nil || errB != nil || errC != nil {
		t.Fatalf("Phase 1 errors: A=%v B=%v C=%v", errA, errB, errC)
	}
	if !resC.Skipped || flC.graph.Issues[0].CanonicalState != linear.StateReady {
		t.Fatalf("host ownership fencing broken for planC: resC=%+v state=%s", resC, flC.graph.Issues[0].CanonicalState)
	}
	if resA.PlanKey != planA || resB.PlanKey != planB {
		t.Fatalf("TickResult PlanKeys = (%+v, %+v)", resA.PlanKey, resB.PlanKey)
	}
	if flA.graph.Issues[0].CanonicalState != linear.StateInProgress || flB.graph.Issues[0].CanonicalState != linear.StateInProgress {
		t.Fatalf("states after dispatch: A=%s B=%s", flA.graph.Issues[0].CanonicalState, flB.graph.Issues[0].CanonicalState)
	}

	st, err := operator.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(st.Attempts))
	}
	aA := st.Attempts[operator.IndexOfAttempt(st.Attempts, operator.AttemptID(planA, "SHL-1"))]
	aB := st.Attempts[operator.IndexOfAttempt(st.Attempts, operator.AttemptID(planB, "SHL-1"))]
	if aA.Branch == aB.Branch || aA.Pane == aB.Pane || aA.Worktree == aB.Worktree {
		t.Fatalf("workers collided across plans: A=%+v B=%+v", aA, aB)
	}

	// Phase 2: Plan A's PR #101 merges AND an unrelated unqualified PR #999 (also titled SHL-1) exists.
	// Plan B has NOT opened a PR yet.
	prProbe.addPR(ghPRPayload{
		Number:            101,
		URL:               "https://github.com/shllai/grid/pull/101",
		Title:             "feat: org-a work (SHL-1)",
		State:             "MERGED",
		HeadRefName:       aA.Branch,
		BaseRefName:       "main",
		StatusCheckRollup: []ghCheckContext{{State: "SUCCESS"}},
	})
	prProbe.addPR(ghPRPayload{
		Number:            999,
		URL:               "https://github.com/shllai/grid/pull/999",
		Title:             "chore: stray unqualified (SHL-1)",
		Body:              "Closes SHL-1",
		State:             "MERGED",
		HeadRefName:       "feat/stray",
		BaseRefName:       "main",
		StatusCheckRollup: []ghCheckContext{{State: "SUCCESS"}},
	})

	wg.Add(2)
	go func() { defer wg.Done(); resA, errA = Tick(ctx, envA, planA.Project, TickOptions{}) }()
	go func() { defer wg.Done(); resB, errB = Tick(ctx, envB, planB.Project, TickOptions{}) }()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("Phase 2 errors: A=%v B=%v", errA, errB)
	}
	if flA.graph.Issues[0].CanonicalState != linear.StateDone || !resA.PlanComplete {
		t.Fatalf("Plan A did not complete on its merged PR #101: state=%s complete=%v", flA.graph.Issues[0].CanonicalState, resA.PlanComplete)
	}
	if flB.graph.Issues[0].CanonicalState != linear.StateInProgress || resB.PlanComplete {
		t.Fatalf("Plan B stole Plan A's or unqualified PR! state=%s complete=%v actions=%+v", flB.graph.Issues[0].CanonicalState, resB.PlanComplete, resB.Actions)
	}

	// Phase 3: Plan B opens a green PR #202 on a Fab branch qualified by `Plan: org-b:bbbb2222bbbb`.
	prProbe.addPR(ghPRPayload{
		Number:            202,
		URL:               "https://github.com/shllai/grid/pull/202",
		Title:             "feat: org-b work (SHL-1)",
		Body:              "Closes SHL-1\nPlan: org-b:bbbb2222bbbb\n",
		State:             "OPEN",
		HeadRefName:       "261231-ab12-org-b",
		BaseRefName:       "main",
		StatusCheckRollup: []ghCheckContext{{State: "SUCCESS"}},
	})

	resB, errB = Tick(ctx, envB, planB.Project, TickOptions{})
	if errB != nil {
		t.Fatalf("Phase 3 error: %v", errB)
	}
	if flB.graph.Issues[0].CanonicalState != linear.StateDone || !resB.PlanComplete {
		t.Fatalf("Plan B did not auto-merge its own PR #202: state=%s complete=%v actions=%+v", flB.graph.Issues[0].CanonicalState, resB.PlanComplete, resB.Actions)
	}
	prProbe.mu.Lock()
	merged := append([]int(nil), prProbe.merged...)
	prProbe.mu.Unlock()
	if len(merged) != 1 || merged[0] != 202 {
		t.Fatalf("auto-merged PRs = %v, want [202]", merged)
	}
	notifyMu.Lock()
	gotNotifs := append([]string(nil), notifications...)
	notifyMu.Unlock()
	if len(gotNotifs) != 2 {
		t.Fatalf("expected 2 independent Plan Complete notifications (one per org), got %v", gotNotifs)
	}
}
