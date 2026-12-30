package autopilot

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/gridstore"
	"grid/internal/operator"
)

type reconcileGridHarness struct {
	store     *gridstore.Store
	muxMgr    *gridstore.MuxManager
	svc       *gridstore.Service
	wsID      string
	wsSlug    string
	repo      *testRepo
	statePath string
}

func newReconcileGridHarness(t *testing.T) *reconcileGridHarness {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	tmp := t.TempDir()
	store := gridstore.NewStore(filepath.Join(tmp, "grid"))
	t.Cleanup(func() { _ = store.Close() })

	muxDir, err := os.MkdirTemp("", "ap-rec-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridstore.NewMuxManager(muxDir, "")
	svc := gridstore.NewService(store, muxMgr, gridstore.ServiceOptions{})

	wsID := gridstore.NewWorkspaceID()
	t.Cleanup(func() { muxMgr.StopForTest(wsID) })
	_, _, _, err = store.CreateWorkspace(gridstore.WorkspaceDoc{
		SchemaVersion: gridstore.SchemaVersion1,
		Rev:           1,
		UpdatedAt:     time.Now().UTC(),
		ID:            wsID,
		Slug:          "ws-reconcile",
		Name:          "Reconcile",
		MuxID:         wsID,
		Ephemeral:     true,
		TabOrder:      []string{},
		Tabs:          map[string]gridstore.Tab{},
		Surfaces:      map[string]gridstore.Surface{},
		Resources:     map[string]gridstore.Resource{},
	}, 0, gridstore.OpSpec{})
	if err != nil {
		t.Fatal(err)
	}

	repo := newRepo(t, "proj")
	return &reconcileGridHarness{
		store:     store,
		muxMgr:    muxMgr,
		svc:       svc,
		wsID:      wsID,
		wsSlug:    "ws-reconcile",
		repo:      repo,
		statePath: filepath.Join(tmp, "operator", "state.yaml"),
	}
}

func (rh *reconcileGridHarness) panes(ctx context.Context) map[string]operator.PaneInfo {
	raw, err := rh.svc.SnapshotWorkspacePanes(ctx, rh.wsSlug)
	if err != nil {
		return map[string]operator.PaneInfo{}
	}
	out := make(map[string]operator.PaneInfo, len(raw))
	for sfcID, wp := range raw {
		if wp.Dead {
			continue
		}
		out[sfcID] = operator.PaneInfo{
			PaneID:          sfcID,
			WindowID:        wp.TabID,
			Cwd:             wp.Cwd,
			Command:         wp.Command,
			AgentState:      wp.AgentState,
			AgentStateEpoch: wp.StateAt,
		}
	}
	return out
}

type gridHarnessPanes struct {
	rh *reconcileGridHarness
}

func (p gridHarnessPanes) Snapshot(ctx context.Context) (map[string]operator.PaneInfo, error) {
	return p.rh.panes(ctx), nil
}

func (p gridHarnessPanes) PID(ctx context.Context, paneID string) (int, error) {
	raw, err := p.rh.svc.SnapshotWorkspacePanes(ctx, p.rh.wsSlug)
	if err != nil {
		return 0, err
	}
	wp, ok := raw[paneID]
	if !ok || wp.Dead {
		return 0, errors.New("not live")
	}
	return wp.PID, nil
}

type countingGridSpawner struct {
	inner     GridSpawner
	calls     int
	crashAt   string // "pre_wt" | "post_wt" | "post_commit"
	onSpawned func()
}

func (s *countingGridSpawner) Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	s.calls++
	switch s.crashAt {
	case "pre_wt":
		return SpawnResult{}, errors.New("simulated crash before wt create")
	case "post_wt":
		if req.WorktreeCreated != nil {
			if err := req.WorktreeCreated(s.inner.Run.(fakeGridRunner).worktree, s.inner.Run.(fakeGridRunner).branch); err != nil {
				return SpawnResult{}, err
			}
		}
		return SpawnResult{}, errors.New("simulated crash after wt create before commit")
	case "post_commit":
		// Commit tab to state.db and start gmuxd terminal, then return without
		// calling req.Opened (simulating abrupt SIGKILL after DB commit).
		noOpenedReq := req
		noOpenedReq.Opened = nil
		_, err := s.inner.Spawn(ctx, noOpenedReq)
		if err != nil {
			return SpawnResult{}, err
		}
		if s.onSpawned != nil {
			s.onSpawned()
		}
		// Trigger req.Opened with a simulated attach write error so launchWithPolicy
		// preserves Spawning + DispatchOpID without running clearSpawning.
		if req.Opened != nil {
			_ = req.Opened(SpawnResult{})
		}
		return SpawnResult{}, errors.New("simulated crash after commit before attach")
	default:
		return s.inner.Spawn(ctx, req)
	}
}

type mkWorktreeRunner struct {
	t        *testing.T
	repoDir  string
	worktree string
	branch   string
}

func (r mkWorktreeRunner) Run(ctx context.Context, dir string, argv ...string) (string, error) {
	if len(argv) >= 2 && argv[0] == "wt" && argv[1] == "create" {
		runGit(r.t, r.repoDir, "worktree", "add", "-b", r.branch, r.worktree, "main")
		return fakeGridRunner{worktree: r.worktree, branch: r.branch}.Run(ctx, dir, argv...)
	}
	return fakeGridRunner{worktree: r.worktree, branch: r.branch}.Run(ctx, dir, argv...)
}

func TestReconcileSpawningResumesAcrossAllThreeCrashBoundaries(t *testing.T) {
	t.Run("case_A_crash_after_state_db_commit_before_attach_resumes_single_attempt", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", "plan-shl-1")
		runGit(t, rh.repo.Dir, "worktree", "add", "-b", "plan-shl-1", wtDir, "main")

		attemptID := operator.AttemptID(rh.wsSlug, "SHL-1")
		spawner := &countingGridSpawner{
			inner: GridSpawner{
				Service:   rh.svc,
				Workspace: rh.wsSlug,
				Run:       fakeGridRunner{worktree: wtDir, branch: "plan-shl-1"},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-1",
			},
			crashAt: "post_commit",
		}
		env := Env{
			Server:      rh.wsSlug,
			StatePath:   rh.statePath,
			GridService: rh.svc,
			Run:         ExecRunner{},
			Spawn:       spawner,
			Panes:       gridHarnessPanes{rh: rh},
			Session:     func(context.Context, string) (string, error) { return "proj", nil },
		}

		// Case A: simulate server committing tab to state.db under DispatchOpID
		// and crashing before e.attach clears Spawning/DispatchOpID in state.yaml.
		if _, err := Enqueue(context.Background(), env, []Entry{{
			ID:     attemptID,
			Repo:   rh.repo.Dir,
			Base:   "main",
			Task:   "build it",
			Plain:  true,
			Paused: true,
		}}, QueueOptions{}, operator.MergeModeMergeAuto); err != nil {
			t.Fatal(err)
		}
		opID := gridstore.NewOpID()
		if _, err := spawner.inner.Spawn(context.Background(), SpawnRequest{
			OpID:         opID,
			Repo:         rh.repo.Dir,
			Session:      "proj",
			WorktreeName: operator.WorktreeNameFor(operator.Attempt{ID: attemptID}),
			BaseRef:      "origin/main",
		}); err != nil {
			t.Fatal(err)
		}
		if err := newEngine(env).patch(attemptID, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
			a.DispatchOpID = opID
		}); err != nil {
			t.Fatal(err)
		}
		stAfterCrash, err := operator.Load(rh.statePath)
		if err != nil {
			t.Fatal(err)
		}
		a := stAfterCrash.Attempts[0]
		if a.Spawning == "" || a.DispatchOpID == "" || a.Pane != "" {
			t.Fatalf("expected Spawning+DispatchOpID set and Pane empty after crash, got %+v", a)
		}

		// Simulate server restart: run next Step pass.
		prevCalls := spawner.calls
		res, err := Step(context.Background(), env)
		if err != nil {
			t.Fatalf("restart Step: %v", err)
		}
		if spawner.calls != prevCalls {
			t.Fatalf("expected 0 extra Spawn calls on Case A resume, got %d -> %d", prevCalls, spawner.calls)
		}
		if !hasAction(res, ActResumed, attemptID) {
			t.Fatalf("expected ActResumed for %s, got %+v", attemptID, res.Actions)
		}
		if len(res.Escalations) != 0 {
			t.Fatalf("expected 0 escalations, got %+v", res.Escalations)
		}
		stResumed, _ := operator.Load(rh.statePath)
		ra := stResumed.Attempts[0]
		if ra.Pane == "" || ra.Spawning != "" || ra.DispatchOpID != "" || ra.Worktree != wtDir || ra.Branch != "plan-shl-1" {
			t.Fatalf("unexpected resumed Attempt: %+v", ra)
		}
		wsDoc, err := rh.store.ReadWorkspace(rh.wsID)
		if err != nil || len(wsDoc.TabOrder) != 1 {
			t.Fatalf("expected exactly 1 tab in state.db, got %d (err=%v)", len(wsDoc.TabOrder), err)
		}
	})

	t.Run("case_B_crash_after_wt_create_before_commit_reuses_worktree_for_one_tab", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", "plan-shl-2")
		runGit(t, rh.repo.Dir, "worktree", "add", "-b", "plan-shl-2", wtDir, "main")

		attemptID := operator.AttemptID(rh.wsSlug, "SHL-2")
		spawner := &countingGridSpawner{
			inner: GridSpawner{
				Service:   rh.svc,
				Workspace: rh.wsSlug,
				Run:       fakeGridRunner{worktree: wtDir, branch: "plan-shl-2"},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-2",
			},
		}
		env := Env{
			Server:      rh.wsSlug,
			StatePath:   rh.statePath,
			GridService: rh.svc,
			Run:         ExecRunner{},
			Spawn:       spawner,
			Panes:       gridHarnessPanes{rh: rh},
			Session:     func(context.Context, string) (string, error) { return "proj", nil },
		}

		// Seed attempt interrupted right after wt create wrote SpawningWorktree/SpawningBranch.
		if _, err := Enqueue(context.Background(), env, []Entry{{
			ID:     attemptID,
			Repo:   rh.repo.Dir,
			Base:   "main",
			Task:   "build it",
			Plain:  true,
			Paused: true,
		}}, QueueOptions{}, operator.MergeModeMergeAuto); err != nil {
			t.Fatal(err)
		}
		if err := newEngine(env).patch(attemptID, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
			a.DispatchOpID = gridstore.NewOpID()
			a.SpawningWorktree = wtDir
			a.SpawningBranch = "plan-shl-2"
		}); err != nil {
			t.Fatal(err)
		}

		res, err := Step(context.Background(), env)
		if err != nil {
			t.Fatalf("Step after Case B crash: %v", err)
		}
		if spawner.calls != 1 || !hasAction(res, ActSpawned, attemptID) {
			t.Fatalf("expected 1 spawn into existing worktree, calls=%d actions=%+v", spawner.calls, res.Actions)
		}
		stAfter, _ := operator.Load(rh.statePath)
		a := stAfter.Attempts[0]
		if a.Pane == "" || a.Spawning != "" || a.SpawningWorktree != "" || a.Worktree != wtDir || a.Branch != "plan-shl-2" {
			t.Fatalf("unexpected Attempt after Case B resume: %+v", a)
		}
		wsDoc, err := rh.store.ReadWorkspace(rh.wsID)
		if err != nil || len(wsDoc.TabOrder) != 1 {
			t.Fatalf("expected exactly 1 tab in state.db, got %d", len(wsDoc.TabOrder))
		}
	})

	t.Run("case_C_crash_before_wt_create_clears_spawning_and_launches_one_attempt", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", "plan-shl-3")

		attemptID := operator.AttemptID(rh.wsSlug, "SHL-3")
		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Remove wtDir initially so Case C starts with no worktree on disk,
		// and recreate it inside the fake Runner when wt create runs.
		_ = os.RemoveAll(wtDir)
		spawner := &countingGridSpawner{
			inner: GridSpawner{
				Service:   rh.svc,
				Workspace: rh.wsSlug,
				Run: mkWorktreeRunner{
					t:        t,
					repoDir:  rh.repo.Dir,
					worktree: wtDir,
					branch:   "plan-shl-3",
				},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-3",
			},
		}
		env := Env{
			Server:      rh.wsSlug,
			StatePath:   rh.statePath,
			GridService: rh.svc,
			Run:         ExecRunner{},
			Spawn:       spawner,
			Panes:       gridHarnessPanes{rh: rh},
			Session:     func(context.Context, string) (string, error) { return "proj", nil },
		}

		if _, err := Enqueue(context.Background(), env, []Entry{{
			ID:     attemptID,
			Repo:   rh.repo.Dir,
			Base:   "main",
			Task:   "build it",
			Plain:  true,
			Paused: true,
		}}, QueueOptions{}, operator.MergeModeMergeAuto); err != nil {
			t.Fatal(err)
		}
		if err := newEngine(env).patch(attemptID, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
			a.DispatchOpID = gridstore.NewOpID()
		}); err != nil {
			t.Fatal(err)
		}

		res, err := Step(context.Background(), env)
		if err != nil {
			t.Fatalf("Step after Case C crash: %v", err)
		}
		if spawner.calls != 1 || !hasAction(res, ActSpawned, attemptID) {
			t.Fatalf("expected 1 clean spawn, calls=%d actions=%+v", spawner.calls, res.Actions)
		}
		stAfter, _ := operator.Load(rh.statePath)
		a := stAfter.Attempts[0]
		if a.Pane == "" || a.Spawning != "" || a.DispatchOpID != "" {
			t.Fatalf("unexpected Attempt after Case C resume: %+v", a)
		}
	})

	t.Run("case_D_ambiguous_store_state_preserves_spawning_for_fail_closed_Q3", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		attemptID := operator.AttemptID(rh.wsSlug, "SHL-4")

		// Seed two ambiguous operator tabs matching SHL-4 in state.db.
		for i := 0; i < 2; i++ {
			if _, err := rh.svc.SpawnOperatorTab(context.Background(), gridstore.OperatorTabSpec{
				Workspace: rh.wsSlug,
				Title:     "plan-shl-4",
				PlanIssue: "SHL-4",
				Cwd:       rh.repo.Dir,
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
			}); err != nil {
				t.Fatal(err)
			}
		}

		spawner := &countingGridSpawner{}
		env := Env{
			Server:      rh.wsSlug,
			StatePath:   rh.statePath,
			GridService: rh.svc,
			Run:         ExecRunner{},
			Spawn:       spawner,
			Panes:       gridHarnessPanes{rh: rh},
			Session:     func(context.Context, string) (string, error) { return "proj", nil },
		}
		if _, err := Enqueue(context.Background(), env, []Entry{{
			ID:     attemptID,
			Repo:   rh.repo.Dir,
			Base:   "main",
			Task:   "build it",
			Plain:  true,
			Paused: true,
		}}, QueueOptions{}, operator.MergeModeMergeAuto); err != nil {
			t.Fatal(err)
		}
		if err := newEngine(env).patch(attemptID, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
		}); err != nil {
			t.Fatal(err)
		}

		res, err := Step(context.Background(), env)
		if err != nil {
			t.Fatalf("Step Case D: %v", err)
		}
		if spawner.calls != 0 {
			t.Fatalf("ambiguous Case D must never spawn: calls=%d", spawner.calls)
		}
		if !hasEscalation(res, "spawn interrupted: "+attemptID) {
			t.Fatalf("expected Q3 fail-closed escalation, got %+v", res.Escalations)
		}
		stAfter, _ := operator.Load(rh.statePath)
		if stAfter.Attempts[0].Spawning == "" {
			t.Fatal("Case D must preserve Spawning")
		}
	})
}
