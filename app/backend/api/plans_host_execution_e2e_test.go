package api

import (
	"context"
	"encoding/json"
	"fmt"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"grid/internal/autopilot"
	"grid/internal/gridclient"
	"grid/internal/gridpages"
	"grid/internal/gridv2"
	"grid/internal/hop"
	"grid/internal/hosts"
	"grid/internal/linear"
	"grid/internal/operator"
	"grid/internal/planbindings"
	"grid/internal/planmachine"
	"grid/internal/prstatus"
	"grid/internal/tmux"
)

type realGridHostRig struct {
	name      string
	hostID    string
	store     *gridpages.Store
	muxMgr    *gridpages.MuxManager
	svc       *gridpages.Service
	pb        *planbindings.Service
	srv       *Server
	httpSrv   *httptest.Server
	hostsFile string
	statePath string
	repoDir   string
	dispatches []string
}

func newRealGridHostRig(t *testing.T, hostname string, lin *sharedMultiPlanLinear) *realGridHostRig {
	t.Helper()
	if _, err := exec.LookPath("gmuxd"); err != nil {
		t.Skip("gmuxd not on PATH (run via just test-backend)")
	}
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	store := gridpages.NewIntegratedStore(filepath.Join(tmp, "grid"), gridpages.StoreOptions{
		DefaultName: hostname,
		DefaultCwd:  repoDir,
	})
	t.Cleanup(func() { _ = store.Close() })

	wsDoc, err := store.ReadWorkspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateWorkspace(context.Background(), gridv2.UpdateWorkspaceReq{
		ExpectedRev:  wsDoc.Rev,
		OperatorRoot: &repoDir,
	}); err != nil {
		t.Fatal(err)
	}

	muxDir, err := os.MkdirTemp("", "e2e-gp-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(muxDir) })
	muxMgr := gridpages.NewMuxManager(muxDir, "")
	t.Cleanup(func() { muxMgr.StopForTest() })

	svc := gridpages.NewService(store, muxMgr, gridpages.ServiceOptions{
		AgentStateDir: filepath.Join(tmp, "agent-state"),
	})
	pb := planbindings.NewService(gridpages.NewPlanBindingsCoordinator(store))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router, srv := NewTestRouterWithRiffAndServer(logger, &mockSessionFetcher{}, &mockTmuxOps{}, nil, hostname)
	srv.SetGridService(svc)
	srv.SetPlanBindings(pb)
	hFile := filepath.Join(tmp, "hosts.yaml")
	wakePath := filepath.Join(tmp, "host.wake")
	statePath := filepath.Join(tmp, "operator", "state.yaml")
	srv.hostsPathFn = func() (string, error) { return hFile, nil }
	srv.hostWakePathFn = func() (string, error) { return wakePath, nil }
	srv.operatorStatePathFn = func(context.Context, string) (string, error) { return statePath, nil }
	srv.plans.cronTicker = func() bool { return true }
	srv.plans.prs = prstatus.NewCollector(time.Hour)
	srv.SetPlanLinear(func() (PlanLinear, error) { return lin, nil })

	hs := httptest.NewServer(router)
	t.Cleanup(hs.Close)

	return &realGridHostRig{
		name:      hostname,
		hostID:    wsDoc.HostID,
		store:     store,
		muxMgr:    muxMgr,
		svc:       svc,
		pb:        pb,
		srv:       srv,
		httpSrv:   hs,
		hostsFile: hFile,
		statePath: statePath,
		repoDir:   repoDir,
	}
}

func (r *realGridHostRig) registerPeer(t *testing.T, peer *realGridHostRig) {
	t.Helper()
	remoteOrigin := fmt.Sprintf("https://%s.tail1234.ts.net", strings.ToLower(peer.name))
	parsedLocal, err := url.Parse(peer.httpSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	r.srv.hostsHTTPClient = &http.Client{
		Transport: apiRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			clone := req.Clone(req.Context())
			if strings.EqualFold(clone.URL.Host, strings.ToLower(peer.name)+".tail1234.ts.net") {
				clone.URL.Scheme = parsedLocal.Scheme
				clone.URL.Host = parsedLocal.Host
				clone.Host = parsedLocal.Host
			}
			return http.DefaultTransport.RoundTrip(clone)
		}),
	}
	if err := hosts.Save(r.hostsFile, hosts.File{
		Version: hosts.StoreVersion,
		Hosts: []hosts.Host{
			{URL: remoteOrigin, HostID: peer.hostID},
		},
		Cache: map[string]hosts.CacheEntry{
			peer.hostID: {Name: peer.name},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func (r *realGridHostRig) tickPlan(
	t *testing.T,
	lin *sharedMultiPlanLinear,
	slug string,
	resolveRepo func(ctx context.Context, repoLabel, defaultRepo string) (string, error),
) planmachine.TickResult {
	t.Helper()
	pk := operator.PlanKey{Org: "shllai", Project: slug}
	selfHost, isSelf := r.srv.selfOwnerIdentity()
	env := planmachine.Env{
		Linear:     lin,
		PlanKey:    pk,
		Workspace:  r.hostID,
		GridMode:   true,
		SelfHost:   selfHost,
		IsSelfHost: isSelf,
		ResolveRepo: func(ctx context.Context, repoLabel, defaultRepo string) (string, error) {
			if resolveRepo != nil {
				return resolveRepo(ctx, repoLabel, defaultRepo)
			}
			return r.repoDir, nil
		},
		HasFab: func(string) bool { return false },
		QueueSnapshot: func(context.Context) ([]autopilot.QueueSnapshotItem, error) {
			return autopilot.SnapshotPlanQueue(r.statePath, pk)
		},
		Enqueue: func(ctx context.Context, entries []autopilot.Entry, _ string) error {
			return operator.Mutate(r.statePath, func(st *operator.State) error {
				for _, e := range entries {
					_, key, ok := operator.ParseAttemptID(e.ID)
					if !ok {
						return errors.New("bad attempt id")
					}
					tab, err := r.svc.SpawnOperatorTab(ctx, gridpages.OperatorTabSpec{
						Title:     operator.PlanWorktreeName(pk, key),
						Cwd:       e.Repo,
						Argv:      []string{"/bin/sh", "-c", "sleep 30"},
						PlanKey:   pk.String(),
						PlanIssue: key,
					})
					if err != nil {
						return err
					}
					r.dispatches = append(r.dispatches, r.name+":"+key)
					st.Attempts = append(st.Attempts, operator.Attempt{
						ID:        e.ID,
						Workspace: r.hostID,
						PlanKey:   pk,
						IssueKey:  key,
						Repo:      e.Repo,
						Pane:      tab.TabID,
					})
				}
				return nil
			})
		},
		LivePanes: func(ctx context.Context) (map[string]operator.PaneInfo, error) {
			raw, err := r.svc.SnapshotTerminalPanes(ctx)
			if err != nil {
				return nil, err
			}
			out := make(map[string]operator.PaneInfo, len(raw))
			for tid, wp := range raw {
				if wp.Dead {
					continue
				}
				out[tid] = operator.PaneInfo{PaneID: tid, WindowID: wp.TabID, Cwd: wp.Cwd}
			}
			return out, nil
		},
		PlanTabs: func(context.Context) ([]tmux.PlanIssueWindow, error) { return nil, nil },
	}
	res, err := planmachine.Tick(context.Background(), env, slug, planmachine.TickOptions{})
	if err != nil {
		t.Fatalf("%s tick(%s): %v", r.name, slug, err)
	}
	if res.Changed {
		r.srv.PlanChanged(slug)
	}
	return res
}

func TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect(t *testing.T) {
	t.Setenv("GRID_CONFIG_DIR", t.TempDir())
	lin := newSharedMultiPlanLinear()
	const planThreeSlug = "333333333333"
	lin.addPlan(planThreeSlug, "Plan Gamma", "## Goal\nBuild Gamma.\n\n## Policy\n- **authority:** `build`\n- **merge_mode:** `merge-auto`\n- **review_cap:** `3`\n- **default_repo:** `gamma`\n",
		&linear.Issue{
			ID:             "iss-SHL-30",
			Identifier:     "SHL-30",
			Title:          "Gamma worker one",
			URL:            "https://linear.app/shllai/issue/SHL-30",
			TeamID:         "team-shl",
			TeamKey:        "SHL",
			Kind:           linear.KindBuild,
			Actor:          linear.ActorAI,
			Repo:           "gamma",
			StateName:      linear.StateReady,
			CanonicalState: linear.StateReady,
		},
	)

	hostA := newRealGridHostRig(t, "mac-mini", lin)
	hostB := newRealGridHostRig(t, "aws-01", lin)
	hostA.registerPeer(t, hostB)
	hostB.registerPeer(t, hostA)

	// Remote-only gridclient instances (simulating a desktop client with no local gridd).
	clientA := gridclient.New(gridclient.Options{Target: gridclient.Target{Origin: hostA.httpSrv.URL}})
	clientB := gridclient.New(gridclient.Options{Target: gridclient.Target{Origin: hostB.httpSrv.URL}})

	// 1. Bind TWO independent plans onto Host A's singleton host_<12> and ONE onto Host B.
	if _, err := clientA.BindPlan(t.Context(), twoHostPlanOneSlug, hostA.hostID, false, ""); err != nil {
		t.Fatalf("bind plan1 on hostA: %v", err)
	}
	if _, err := clientA.BindPlan(t.Context(), twoHostPlanTwoSlug, hostA.hostID, false, ""); err != nil {
		t.Fatalf("bind plan2 on hostA: %v", err)
	}
	if _, err := clientB.BindPlan(t.Context(), planThreeSlug, hostB.hostID, false, ""); err != nil {
		t.Fatalf("bind plan3 on hostB: %v", err)
	}

	listA, err := clientA.ListPlans(t.Context(), false, "")
	if err != nil {
		t.Fatalf("list plans on hostA: %v", err)
	}
	if len(listA.Plans) != 2 {
		t.Fatalf("expected 2 plans bound on hostA, got %d: %+v", len(listA.Plans), listA.Plans)
	}
	listB, err := clientB.ListPlans(t.Context(), false, "")
	if err != nil {
		t.Fatalf("list plans on hostB: %v", err)
	}
	if len(listB.Plans) != 1 || listB.Plans[0].SlugID != planThreeSlug {
		t.Fatalf("expected plan3 bound on hostB, got %+v", listB.Plans)
	}

	// Run local-only ticks: Plan 1 + Plan 2 launch on Host A, Plan 3 launches on Host B.
	resA1 := hostA.tickPlan(t, lin, twoHostPlanOneSlug, nil)
	resA2 := hostA.tickPlan(t, lin, twoHostPlanTwoSlug, nil)
	resB3 := hostB.tickPlan(t, lin, planThreeSlug, nil)
	if resA1.Skipped || resA2.Skipped || resB3.Skipped {
		t.Fatalf("unexpected skip: A1=%v A2=%v B3=%v", resA1.Skipped, resA2.Skipped, resB3.Skipped)
	}
	if !slices.Equal(hostA.dispatches, []string{"mac-mini:SHL-10", "mac-mini:SHL-20"}) {
		t.Fatalf("hostA dispatches = %v", hostA.dispatches)
	}
	if !slices.Equal(hostB.dispatches, []string{"aws-01:SHL-30"}) {
		t.Fatalf("hostB dispatches = %v", hostB.dispatches)
	}

	// 2. Owner fencing & deliberate handoff while sibling Plan 2 has an active worker (SHL-20).
	// Finish Plan 1's SHL-10 so Plan 1 is idle while Plan 2 remains active on Host A.
	lin.setState("SHL-10", linear.StateDone)
	doneAt := "2026-12-31T10:00:00Z"
	if err := operator.Mutate(hostA.statePath, func(st *operator.State) error {
		for i := range st.Attempts {
			if st.Attempts[i].IssueKey == "SHL-10" {
				st.Attempts[i].DoneAt = &doneAt
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	lin.addIssue(twoHostPlanOneSlug, &linear.Issue{
		ID:             "iss-SHL-11",
		Identifier:     "SHL-11",
		Title:          "Alpha worker two",
		URL:            "https://linear.app/shllai/issue/SHL-11",
		TeamID:         "team-shl",
		TeamKey:        "SHL",
		Kind:           linear.KindBuild,
		Actor:          linear.ActorAI,
		Repo:           "grid",
		StateName:      linear.StateReady,
		CanonicalState: linear.StateReady,
	})

	// Host B must skip Plan 1 even if a stale binding exists before handoff.
	hostB.srv.plans.opFlights = nil
	if skippedB := hostB.tickPlan(t, lin, twoHostPlanOneSlug, nil); !skippedB.Skipped || skippedB.OwnerHost != "mac-mini" {
		t.Fatalf("expected Host B to fence Plan 1 owned by mac-mini, got %+v", skippedB)
	}

	// Deliberate handoff of Plan 1 to Host B succeeds despite Plan 2's active SHL-20 on Host A!
	handoffOpID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	handoffReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, hostA.httpSrv.URL+"/api/plans/"+twoHostPlanOneSlug+"/execution-host", strings.NewReader(`{"host":"aws-01","op_id":"`+handoffOpID+`"}`))
	handoffReq.Header.Set("Content-Type", "application/json")
	handoffReq.Header.Set(HeaderAPIVersion, "2")
	handoffResp, err := http.DefaultClient.Do(handoffReq)
	if err != nil {
		t.Fatal(err)
	}
	defer handoffResp.Body.Close()
	if handoffResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(handoffResp.Body)
		t.Fatalf("handoff Plan 1 while Plan 2 active failed: %d %s", handoffResp.StatusCode, string(raw))
	}

	// Replaying the same op_id returns idempotent_replay: true.
	handoffReplayReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, hostA.httpSrv.URL+"/api/plans/"+twoHostPlanOneSlug+"/execution-host", strings.NewReader(`{"host":"aws-01","op_id":"`+handoffOpID+`"}`))
	handoffReplayReq.Header.Set("Content-Type", "application/json")
	handoffReplayReq.Header.Set(HeaderAPIVersion, "2")
	handoffReplayResp, err := http.DefaultClient.Do(handoffReplayReq)
	if err != nil {
		t.Fatal(err)
	}
	defer handoffReplayResp.Body.Close()
	var replayMap map[string]any
	_ = json.NewDecoder(handoffReplayResp.Body).Decode(&replayMap)
	if handoffReplayResp.StatusCode != http.StatusOK || replayMap["idempotent_replay"] != true {
		t.Fatalf("expected handoff idempotent replay, got %d %+v", handoffReplayResp.StatusCode, replayMap)
	}

	// Host A best-effort unbound Plan 1 while preserving Plan 2; Host B now has Plan 1 + Plan 3.
	listAAfter, _ := clientA.ListPlans(t.Context(), false, "")
	if len(listAAfter.Plans) != 1 || listAAfter.Plans[0].SlugID != twoHostPlanTwoSlug {
		t.Fatalf("expected only Plan 2 left on Host A after handoff, got %+v", listAAfter.Plans)
	}
	listBAfter, _ := clientB.ListPlans(t.Context(), false, "")
	if len(listBAfter.Plans) != 2 {
		t.Fatalf("expected Plan 1 + Plan 3 on Host B after handoff, got %+v", listBAfter.Plans)
	}

	// Host A now skips Plan 1, and Host B dispatches SHL-11 locally.
	if skippedA := hostA.tickPlan(t, lin, twoHostPlanOneSlug, nil); !skippedA.Skipped || skippedA.OwnerHost != "aws-01" {
		t.Fatalf("expected Host A to fence Plan 1 after handoff, got %+v", skippedA)
	}
	if resB1 := hostB.tickPlan(t, lin, twoHostPlanOneSlug, nil); resB1.Skipped {
		t.Fatalf("expected Host B to dispatch SHL-11, got %+v", resB1)
	}
	if !slices.Contains(hostB.dispatches, "aws-01:SHL-11") {
		t.Fatalf("expected aws-01:SHL-11 in hostB.dispatches, got %v", hostB.dispatches)
	}

	// 3. Missing repo recovery:
	// 3a. Registered uncloned repo auto-clones via hop clone <name> on owner host.
	clonedPath := filepath.Join(t.TempDir(), "payments")
	if err := os.MkdirAll(filepath.Join(clonedPath, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	lin.addIssue(twoHostPlanOneSlug, &linear.Issue{
		ID:             "iss-SHL-40",
		Identifier:     "SHL-40",
		Title:          "Auto-clone payments",
		URL:            "https://linear.app/shllai/issue/SHL-40",
		TeamID:         "team-shl",
		TeamKey:        "SHL",
		Kind:           linear.KindBuild,
		Actor:          linear.ActorAI,
		Repo:           "payments",
		StateName:      linear.StateReady,
		CanonicalState: linear.StateReady,
	})
	autoCloned := false
	hostB.tickPlan(t, lin, twoHostPlanOneSlug, func(ctx context.Context, repoLabel, defaultRepo string) (string, error) {
		return planmachine.ResolveRepoRoot(ctx, planmachine.RepoSources{
			Host:            hostB.name,
			StrictRepoMatch: true,
			ListRepos: func(context.Context) (hop.ListResult, error) {
				return hop.ListResult{
					Status: hop.StatusReady,
					Repos:  []hop.Repo{{Name: "payments", Path: clonedPath, URL: "git@github.com:org/payments.git", Cloned: false}},
				}, nil
			},
			CloneRepo: func(_ context.Context, name string) (hop.CloneResult, error) {
				autoCloned = name == "payments"
				return hop.CloneResult{OK: true, Repo: hop.Repo{Name: name, Path: clonedPath, Cloned: true}}, nil
			},
		}, hostB.hostID, repoLabel, defaultRepo)
	})
	if !autoCloned || !slices.Contains(hostB.dispatches, "aws-01:SHL-40") {
		t.Fatalf("expected auto-clone and local dispatch for SHL-40: autoCloned=%v dispatches=%v", autoCloned, hostB.dispatches)
	}

	// 3b. Missing credentials escalates with structured repo_recovery, and clone-and-retry recovers idempotently.
	lin.addIssue(twoHostPlanOneSlug, &linear.Issue{
		ID:             "iss-SHL-41",
		Identifier:     "SHL-41",
		Title:          "Recover billing repo",
		URL:            "https://linear.app/shllai/issue/SHL-41",
		TeamID:         "team-shl",
		TeamKey:        "SHL",
		Kind:           linear.KindBuild,
		Actor:          linear.ActorAI,
		Repo:           "billing",
		StateName:      linear.StateReady,
		CanonicalState: linear.StateReady,
	})
	hostB.tickPlan(t, lin, twoHostPlanOneSlug, func(ctx context.Context, repoLabel, defaultRepo string) (string, error) {
		return planmachine.ResolveRepoRoot(ctx, planmachine.RepoSources{
			Host:            hostB.name,
			StrictRepoMatch: true,
			ListRepos: func(context.Context) (hop.ListResult, error) {
				return hop.ListResult{
					Status: hop.StatusReady,
					Repos: []hop.Repo{
						{Name: "billing", Path: "/code/billing", URL: "git@github.com:org/billing.git", Cloned: false},
					},
				}, nil
			},
			CloneRepo: func(context.Context, string) (hop.CloneResult, error) {
				return hop.CloneResult{}, errors.New("Permission denied (publickey)")
			},
		}, hostB.hostID, repoLabel, defaultRepo)
	})

	detailB, err := clientB.GetPlan(t.Context(), twoHostPlanOneSlug, "")
	if err != nil {
		t.Fatalf("GetPlan on Host B: %v", err)
	}
	var shl41 *gridclient.PlanIssueView
	for i := range detailB.Issues {
		if detailB.Issues[i].Identifier == "SHL-41" {
			shl41 = &detailB.Issues[i]
			break
		}
	}
	if shl41 == nil || shl41.RepoRecovery == nil || shl41.RepoRecovery.Reason != planmachine.RepoMissingCloneAuthFailed {
		t.Fatalf("expected structured clone_auth_failed repo_recovery on SHL-41, got %+v", shl41)
	}

	// Non-owning Host A refuses clone-and-retry.
	hopMockB := &mockHopOps{
		listRes: hop.ListResult{
			Status: hop.StatusReady,
			Repos:  []hop.Repo{{Name: "billing", Path: hostB.repoDir, URL: "git@github.com:org/billing.git", Cloned: false}},
		},
		cloneRes: hop.CloneResult{OK: true, Repo: hop.Repo{Name: "billing", Path: hostB.repoDir, Cloned: true}},
	}
	hostA.srv.hop = &mockHopOps{}
	hostB.srv.hop = hopMockB
	if _, err := clientA.CloneAndRetryPlanIssue(t.Context(), twoHostPlanOneSlug, "SHL-41", gridclient.PlanCloneAndRetryRequest{Repo: "billing"}, ""); err == nil {
		t.Fatal("expected non-owning Host A to refuse clone-and-retry")
	}

	// Owning Host B clones once, retries, and replays idempotently under the same op_id.
	crOpID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	cr1, err := clientB.CloneAndRetryPlanIssue(t.Context(), twoHostPlanOneSlug, "SHL-41", gridclient.PlanCloneAndRetryRequest{
		Repo: "billing",
		OpID: crOpID,
	}, "")
	if err != nil || cr1.ClonedRepo != "billing" || cr1.State != linear.StateReady {
		t.Fatalf("Host B clone-and-retry failed: %+v err=%v", cr1, err)
	}
	hopMockB.cloneCalled = false
	cr2, err := clientB.CloneAndRetryPlanIssue(t.Context(), twoHostPlanOneSlug, "SHL-41", gridclient.PlanCloneAndRetryRequest{
		Repo: "billing",
		OpID: crOpID,
	}, "")
	if err != nil || !cr2.IdempotentReplay || hopMockB.cloneCalled {
		t.Fatalf("expected idempotent clone-and-retry replay without re-clone: %+v called=%v err=%v", cr2, hopMockB.cloneCalled, err)
	}

	// 4. Dropped launch response & reconnect proving each attempt starts strictly once.
	pk1 := operator.PlanKey{Org: "shllai", Project: twoHostPlanOneSlug}
	attempt50 := operator.AttemptID(pk1, "SHL-50")
	droppedOpID, err := gridv2.NewOpID()
	if err != nil {
		t.Fatal(err)
	}
	tabsBeforeDrop, _ := hostB.store.ReadWorkspace(t.Context())
	spawnCount := 0
	apEnv := autopilot.Env{
		Server:      hostB.hostID,
		PlanKey:     pk1,
		StatePath:   hostB.statePath,
		GridService: hostB.svc,
		Run:         autopilot.ExecRunner{},
		Panes:       serverRuntimePanes{svc: hostB.svc},
		Session:     func(context.Context, string) (string, error) { return "billing", nil },
		Spawn: &scriptedDropSpawner{
			svc:     hostB.svc,
			planKey: pk1.String(),
			repoDir: hostB.repoDir,
			onSpawn: func() { spawnCount++ },
			opIDOut: droppedOpID,
		},
	}
	// Seed attempt into state.yaml as Spawning + DispatchOpID with tab committed in state.db
	// (modeling a dropped response right after SpawnOperatorTab committed).
	if _, err := hostB.svc.SpawnOperatorTab(t.Context(), gridpages.OperatorTabSpec{
		OpID:      droppedOpID,
		Title:     "shl-50-worker",
		Cwd:       hostB.repoDir,
		Argv:      []string{"/bin/sh", "-c", "sleep 30"},
		PlanKey:   pk1.String(),
		PlanIssue: "SHL-50",
	}); err != nil {
		t.Fatal(err)
	}
	if err := operator.Mutate(hostB.statePath, func(st *operator.State) error {
		st.Attempts = append(st.Attempts, operator.Attempt{
			ID:           attempt50,
			Workspace:    hostB.hostID,
			PlanKey:      pk1,
			IssueKey:     "SHL-50",
			Repo:         hostB.repoDir,
			Spawning:     time.Now().UTC().Format(time.RFC3339),
			DispatchOpID: droppedOpID,
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Running Step/Reconcile attaches the single committed Tab without calling Spawn again.
	stepRes, err := autopilot.Step(t.Context(), apEnv)
	if err != nil {
		t.Fatalf("autopilot.Step reconcile: %v", err)
	}
	if spawnCount != 0 || !slices.ContainsFunc(stepRes.Actions, func(a autopilot.Action) bool {
		return a.Kind == autopilot.ActResumed && a.Item == attempt50
	}) {
		t.Fatalf("expected ActResumed with 0 new spawns, spawnCount=%d actions=%+v", spawnCount, stepRes.Actions)
	}
	tabsAfterDrop, _ := hostB.store.ReadWorkspace(t.Context())
	if len(tabsAfterDrop.Tabs) != len(tabsBeforeDrop.Tabs)+1 {
		t.Fatalf("expected strictly 1 new tab created for SHL-50, before=%d after=%d", len(tabsBeforeDrop.Tabs), len(tabsAfterDrop.Tabs))
	}

	// Retrying SHL-50 over HTTP while its reconciled worker is live fails 409 attempt_already_running.
	lin.addIssue(twoHostPlanOneSlug, &linear.Issue{
		ID:             "iss-SHL-50",
		Identifier:     "SHL-50",
		Title:          "Live worker attempt",
		URL:            "https://linear.app/shllai/issue/SHL-50",
		TeamID:         "team-shl",
		TeamKey:        "SHL",
		Kind:           linear.KindBuild,
		Actor:          linear.ActorAI,
		Repo:           "billing",
		StateName:      linear.StateInProgress,
		CanonicalState: linear.StateInProgress,
	})
	_, retryLiveErr := clientB.RetryPlanIssueWithOptions(t.Context(), twoHostPlanOneSlug, "SHL-50", gridclient.PlanRetryRequest{}, "")
	var ce *gridclient.ClientError
	if !errors.As(retryLiveErr, &ce) || ce.StatusCode != http.StatusConflict || ce.ServerCode != "attempt_already_running" {
		t.Fatalf("expected 409 attempt_already_running for live SHL-50, got %v", retryLiveErr)
	}
}

type serverRuntimePanes struct {
	svc *gridpages.Service
}

func (p serverRuntimePanes) Snapshot(ctx context.Context) (map[string]operator.PaneInfo, error) {
	raw, err := p.svc.SnapshotTerminalPanes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]operator.PaneInfo, len(raw))
	for tid, wp := range raw {
		if wp.Dead {
			continue
		}
		out[tid] = operator.PaneInfo{PaneID: tid, WindowID: wp.TabID, Cwd: wp.Cwd, AgentState: wp.AgentState}
	}
	return out, nil
}

func (p serverRuntimePanes) PID(ctx context.Context, paneID string) (int, error) {
	raw, err := p.svc.SnapshotTerminalPanes(ctx)
	if err != nil {
		return 0, err
	}
	wp, ok := raw[paneID]
	if !ok || wp.Dead {
		return 0, errors.New("not live")
	}
	return wp.PID, nil
}

type scriptedDropSpawner struct {
	svc     *gridpages.Service
	planKey string
	repoDir string
	onSpawn func()
	opIDOut string
}

func (s *scriptedDropSpawner) Spawn(context.Context, autopilot.SpawnRequest) (autopilot.SpawnResult, error) {
	if s.onSpawn != nil {
		s.onSpawn()
	}
	return autopilot.SpawnResult{}, context.DeadlineExceeded
}
