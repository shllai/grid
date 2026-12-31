package autopilot

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/operator"
)

type reconcileGridHarness struct {
	store     *gridpages.Store
	muxMgr    *gridpages.MuxManager
	svc       *gridpages.Service
	hostID    string
	repo      *testRepo
	statePath string
}

func newReconcileGridHarness(t *testing.T) *reconcileGridHarness {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	tmp := t.TempDir()
	store := gridpages.NewIntegratedStore(filepath.Join(tmp, "grid"), gridpages.StoreOptions{DefaultName: "reconcile"})
	t.Cleanup(func() { _ = store.Close() })

	muxDir, err := os.MkdirTemp("", "ap-rec-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })
	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{})

	hostID, err := store.HostID(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	repo := newRepo(t, "proj")
	return &reconcileGridHarness{
		store:     store,
		muxMgr:    muxMgr,
		svc:       svc,
		hostID:    hostID,
		repo:      repo,
		statePath: filepath.Join(tmp, "operator", "state.yaml"),
	}
}

func (rh *reconcileGridHarness) panes(ctx context.Context) map[string]operator.PaneInfo {
	raw, err := rh.svc.SnapshotTerminalPanes(ctx)
	if err != nil {
		return map[string]operator.PaneInfo{}
	}
	out := make(map[string]operator.PaneInfo, len(raw))
	for tabID, wp := range raw {
		if wp.Dead {
			continue
		}
		out[tabID] = operator.PaneInfo{
			PaneID:          tabID,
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
	raw, err := p.rh.svc.SnapshotTerminalPanes(ctx)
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
		pk := operator.PlanKey{Org: "shllai", Project: "proj-a"}
		wtName := operator.PlanWorktreeName(pk, "SHL-1")
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", wtName)
		runGit(t, rh.repo.Dir, "worktree", "add", "-b", wtName, wtDir, "main")

		attemptID := operator.AttemptID(pk, "SHL-1")
		spawner := &countingGridSpawner{
			inner: GridSpawner{
				Service:   rh.svc,
				PlanKey:   pk.String(),
				Run:       fakeGridRunner{worktree: wtDir, branch: wtName},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-1",
			},
			crashAt: "post_commit",
		}
		env := Env{
			Server:      rh.hostID,
			PlanKey:     pk,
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
		opID, err := gridv2.NewOpID()
		if err != nil {
			t.Fatal(err)
		}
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
		if ra.Pane == "" || ra.Spawning != "" || ra.DispatchOpID != "" || ra.Worktree != wtDir || ra.Branch != wtName {
			t.Fatalf("unexpected resumed Attempt: %+v", ra)
		}
		wsDoc, err := rh.store.ReadWorkspace(context.Background())
		if err != nil || len(wsDoc.Tabs) != 1 {
			t.Fatalf("expected exactly 1 tab in state.db, got %d (err=%v)", len(wsDoc.Tabs), err)
		}
	})

	t.Run("case_B_crash_after_wt_create_before_commit_reuses_worktree_for_one_tab", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		pk := operator.PlanKey{Org: "shllai", Project: "proj-b"}
		wtName := operator.PlanWorktreeName(pk, "SHL-2")
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", wtName)
		runGit(t, rh.repo.Dir, "worktree", "add", "-b", wtName, wtDir, "main")

		attemptID := operator.AttemptID(pk, "SHL-2")
		spawner := &countingGridSpawner{
			inner: GridSpawner{
				Service:   rh.svc,
				PlanKey:   pk.String(),
				Run:       fakeGridRunner{worktree: wtDir, branch: wtName},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-2",
			},
		}
		env := Env{
			Server:      rh.hostID,
			PlanKey:     pk,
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
		opIDB, err := gridv2.NewOpID()
		if err != nil {
			t.Fatal(err)
		}
		if err := newEngine(env).patch(attemptID, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
			a.DispatchOpID = opIDB
			a.SpawningWorktree = wtDir
			a.SpawningBranch = wtName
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
		if a.Pane == "" || a.Spawning != "" || a.SpawningWorktree != "" || a.Worktree != wtDir || a.Branch != wtName {
			t.Fatalf("unexpected Attempt after Case B resume: %+v", a)
		}
		wsDoc, err := rh.store.ReadWorkspace(context.Background())
		if err != nil || len(wsDoc.Tabs) != 1 {
			t.Fatalf("expected exactly 1 tab in state.db, got %d", len(wsDoc.Tabs))
		}
	})

	t.Run("case_C_crash_before_wt_create_clears_spawning_and_launches_one_attempt", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		pk := operator.PlanKey{Org: "shllai", Project: "proj-c"}
		wtName := operator.PlanWorktreeName(pk, "SHL-3")
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", wtName)

		attemptID := operator.AttemptID(pk, "SHL-3")
		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(wtDir)
		spawner := &countingGridSpawner{
			inner: GridSpawner{
				Service: rh.svc,
				PlanKey: pk.String(),
				Run: mkWorktreeRunner{
					t:        t,
					repoDir:  rh.repo.Dir,
					worktree: wtDir,
					branch:   wtName,
				},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-3",
			},
		}
		env := Env{
			Server:      rh.hostID,
			PlanKey:     pk,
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
		opIDC, err := gridv2.NewOpID()
		if err != nil {
			t.Fatal(err)
		}
		if err := newEngine(env).patch(attemptID, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
			a.DispatchOpID = opIDC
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
		pk := operator.PlanKey{Org: "shllai", Project: "proj-d"}
		wtName := operator.PlanWorktreeName(pk, "SHL-4")
		attemptID := operator.AttemptID(pk, "SHL-4")

		// Seed two ambiguous operator tabs matching this plan's SHL-4 in state.db.
		for i := 0; i < 2; i++ {
			if _, err := rh.svc.SpawnOperatorTab(context.Background(), gridpages.OperatorTabSpec{
				Title:     wtName,
				PlanKey:   pk.String(),
				PlanIssue: "SHL-4",
				Cwd:       rh.repo.Dir,
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
			}); err != nil {
				t.Fatal(err)
			}
		}

		spawner := &countingGridSpawner{}
		env := Env{
			Server:      rh.hostID,
			PlanKey:     pk,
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

	t.Run("case_E_restart_reconcile_isolates_identical_issue_keys_across_plans_on_same_workspace", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		planA := operator.PlanKey{Org: "org-a", Project: "aaaa1111aaaa"}
		planB := operator.PlanKey{Org: "org-b", Project: "bbbb2222bbbb"}
		wtNameA := operator.PlanWorktreeName(planA, "SHL-1")
		wtNameB := operator.PlanWorktreeName(planB, "SHL-1")
		wtDirA := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", wtNameA)
		wtDirB := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", wtNameB)
		runGit(t, rh.repo.Dir, "worktree", "add", "-b", wtNameA, wtDirA, "main")

		// Plan A already has a live committed operator tab for SHL-1 on the workspace.
		tabA, err := rh.svc.SpawnOperatorTab(context.Background(), gridpages.OperatorTabSpec{
			Title:     wtNameA,
			PlanKey:   planA.String(),
			PlanIssue: "SHL-1",
			Note:      operator.AttemptID(planA, "SHL-1") + " · spawned",
			Cwd:       wtDirA,
			Argv:      []string{"/bin/sh", "-c", "sleep 30"},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Plan B on the SAME host Workspace crashed before wt create for its own SHL-1.
		attemptB := operator.AttemptID(planB, "SHL-1")
		spawnerB := &countingGridSpawner{
			inner: GridSpawner{
				Service: rh.svc,
				PlanKey: planB.String(),
				Run: mkWorktreeRunner{
					t:        t,
					repoDir:  rh.repo.Dir,
					worktree: wtDirB,
					branch:   wtNameB,
				},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-1",
			},
		}
		envB := Env{
			Server:      rh.hostID,
			PlanKey:     planB,
			StatePath:   rh.statePath,
			GridService: rh.svc,
			Run:         ExecRunner{},
			Spawn:       spawnerB,
			Panes:       gridHarnessPanes{rh: rh},
			Session:     func(context.Context, string) (string, error) { return "proj", nil },
		}
		if _, err := Enqueue(context.Background(), envB, []Entry{{
			ID:     attemptB,
			Repo:   rh.repo.Dir,
			Base:   "main",
			Task:   "org-b SHL-1",
			Plain:  true,
			Paused: true,
		}}, QueueOptions{}, operator.MergeModeMergeAuto); err != nil {
			t.Fatal(err)
		}
		opIDE, err := gridv2.NewOpID()
		if err != nil {
			t.Fatal(err)
		}
		if err := newEngine(envB).patch(attemptB, func(a *operator.Attempt) {
			a.Paused = false
			a.Spawning = time.Now().UTC().Format(time.RFC3339)
			a.DispatchOpID = opIDE
		}); err != nil {
			t.Fatal(err)
		}

		// Restart Step for Plan B MUST NOT hijack Plan A's tab; it must spawn its own tab!
		res, err := Step(context.Background(), envB)
		if err != nil {
			t.Fatalf("Plan B restart Step: %v", err)
		}
		if spawnerB.calls != 1 || !hasAction(res, ActSpawned, attemptB) {
			t.Fatalf("expected Plan B to spawn its own tab, calls=%d actions=%+v", spawnerB.calls, res.Actions)
		}
		stAfter, err := operator.Load(rh.statePath)
		if err != nil {
			t.Fatal(err)
		}
		aB := stAfter.Attempts[operator.IndexOfAttempt(stAfter.Attempts, attemptB)]
		if aB.Pane == "" || aB.Pane == tabA.TabID || aB.Branch != wtNameB {
			t.Fatalf("Plan B hijacked Plan A or misbound: aB=%+v tabA=%+v", aB, tabA)
		}
		wsDoc, err := rh.store.ReadWorkspace(context.Background())
		if err != nil || len(wsDoc.Tabs) != 2 {
			t.Fatalf("expected 2 isolated tabs in state.db, got %d (err=%v)", len(wsDoc.Tabs), err)
		}
	})

	t.Run("case_F_ambiguous_launch_error_preserves_DispatchOpID_and_reconciles_before_retry", func(t *testing.T) {
		rh := newReconcileGridHarness(t)
		pk := operator.PlanKey{Org: "shllai", Project: "proj-f"}
		wtName := operator.PlanWorktreeName(pk, "SHL-6")
		wtDir := filepath.Join(filepath.Dir(rh.repo.Dir), "proj.worktrees", wtName)
		runGit(t, rh.repo.Dir, "worktree", "add", "-b", wtName, wtDir, "main")

		attemptID := operator.AttemptID(pk, "SHL-6")
		// Simulate SpawnOperatorTab committing in state.db while the outer Spawn
		// returns context.DeadlineExceeded without calling req.Opened (dropped response).
		droppedSpawner := &droppedAfterCommitSpawner{
			inner: GridSpawner{
				Service:   rh.svc,
				PlanKey:   pk.String(),
				Run:       fakeGridRunner{worktree: wtDir, branch: wtName},
				Argv:      []string{"/bin/sh", "-c", "sleep 30"},
				PlanIssue: "SHL-6",
			},
			err: context.DeadlineExceeded,
		}
		env := Env{
			Server:      rh.hostID,
			PlanKey:     pk,
			StatePath:   rh.statePath,
			GridService: rh.svc,
			Run:         ExecRunner{},
			Spawn:       droppedSpawner,
			Panes:       gridHarnessPanes{rh: rh},
			Session:     func(context.Context, string) (string, error) { return "proj", nil },
		}

		if _, err := Enqueue(context.Background(), env, []Entry{{
			ID:    attemptID,
			Repo:  rh.repo.Dir,
			Base:  "main",
			Task:  "build it",
			Plain: true,
		}}, QueueOptions{}, operator.MergeModeMergeAuto); err != nil {
			t.Fatal(err)
		}

		// Launch runs inside Enqueue or Step; ensure Spawning + DispatchOpID stayed intact.
		stAfterDrop, err := operator.Load(rh.statePath)
		if err != nil {
			t.Fatal(err)
		}
		a := stAfterDrop.Attempts[0]
		if a.Spawning == "" || a.DispatchOpID == "" || a.Pane != "" {
			t.Fatalf("expected ambiguous error to preserve Spawning+DispatchOpID, got %+v", a)
		}
		savedOpID := a.DispatchOpID

		// Before any retry: CheckDead must reconcile the committed op and refuse
		// to drop a live worker instead of returning StuckError or spawning twice.
		if chkErr := CheckDead(context.Background(), env, attemptID); chkErr == nil {
			t.Fatal("expected CheckDead to refuse live reconciled worker")
		} else {
			var stuck *StuckError
			if errors.As(chkErr, &stuck) {
				t.Fatalf("expected CheckDead to reconcile live Tab rather than StuckError, got %v", chkErr)
			}
		}

		stReconciled, _ := operator.Load(rh.statePath)
		ra := stReconciled.Attempts[0]
		if ra.Pane == "" || ra.Spawning != "" || ra.DispatchOpID != "" || len(ra.Escalated) != 0 {
			t.Fatalf("expected reconciled live attempt without escalation, got %+v (savedOpID=%s)", ra, savedOpID)
		}
		if droppedSpawner.calls != 1 {
			t.Fatalf("expected strictly 1 spawn call, got %d", droppedSpawner.calls)
		}
		wsDoc, err := rh.store.ReadWorkspace(context.Background())
		if err != nil || len(wsDoc.Tabs) != 1 {
			t.Fatalf("expected exactly 1 tab in state.db, got %d (err=%v)", len(wsDoc.Tabs), err)
		}
	})
}

type droppedAfterCommitSpawner struct {
	inner GridSpawner
	calls int
	err   error
}

func (s *droppedAfterCommitSpawner) Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	s.calls++
	noOpened := req
	noOpened.Opened = nil
	if _, err := s.inner.Spawn(ctx, noOpened); err != nil {
		return SpawnResult{}, err
	}
	return SpawnResult{}, s.err
}
